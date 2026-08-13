// Package linkcard implements the actual link-preview logic for the
// bisonrelay-prettylinks-plugin: given a URL, it fetches oEmbed metadata
// (falling back to Open Graph tag scraping, then a thumbnail image) via a
// host-supplied Fetcher. It has no go:wasmimport/go:wasmexport directives
// of its own, so it builds and tests with the plain `go test` toolchain;
// main.go is a thin wasm ABI shim around FetchLinkCard.
package linkcard

import (
	"encoding/base64"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
)

// Fetcher performs a GET through the host's proxied client, returning the
// response body and Content-Type header. ok is false if the fetch failed or
// returned a non-2xx status -- never a hard error, since a missing/failed
// fetch should always degrade gracefully rather than abort the whole
// preview. headers may be nil.
type Fetcher interface {
	Fetch(rawURL string, headers map[string]string) (body []byte, contentType string, ok bool)
}

// Metadata mirrors capabilities.LinkMetadata's JSON schema exactly.
type Metadata struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	Author       string `json:"author"`
	ThumbnailB64 string `json:"thumbnailB64"`

	// Player asks the host to offer a client-side player for this link
	// instead of a still thumbnail. It is this plugin's decision, not the
	// host's: the host keeps no list of which sites are playable, so a
	// site only becomes playable by a matcher here saying so.
	//
	// A host that doesn't ship the named player just renders the ordinary
	// card, so naming one is always safe.
	Player string `json:"player,omitempty"`
}

// matcher maps a set of hostnames to the oEmbed endpoint template used to
// fetch their preview metadata ("{url}" is replaced with the query-escaped
// link). This mirrors the old pluginmgr.Manager's builtin manifest matchers
// verbatim -- only the domains covered by Manifest.Domains in manifest.json
// are ever routed to this plugin by the host, but this plugin keeps its own
// copy so it can pick the right endpoint per domain.
type matcher struct {
	domains          map[string]bool
	metadataEndpoint string

	// player, if set, is the host-side player these domains' links should
	// be offered with -- see Metadata.Player.
	player string
}

var matchers = []matcher{
	{
		domains:          toSet("youtube.com", "www.youtube.com", "youtu.be", "m.youtube.com"),
		metadataEndpoint: "https://www.youtube.com/oembed?url={url}&format=json",
		player:           "youtube",
	},
	{
		domains:          toSet("twitter.com", "www.twitter.com", "x.com", "www.x.com"),
		metadataEndpoint: "https://publish.twitter.com/oembed?url={url}",
	},
}

func toSet(domains ...string) map[string]bool {
	set := make(map[string]bool, len(domains))
	for _, d := range domains {
		set[d] = true
	}
	return set
}

func findMatcher(host string) (matcher, bool) {
	host = normalizeHost(host)
	for _, m := range matchers {
		if m.domains[host] {
			return m, true
		}
	}
	return matcher{}, false
}

// normalizeHost lowercases host and strips a leading "www." -- lowercase
// first, since TrimPrefix is case-sensitive and would otherwise pass an
// uppercase "WWW." prefix through unstripped.
func normalizeHost(host string) string {
	return strings.TrimPrefix(strings.ToLower(host), "www.")
}

// oEmbedResponse covers the subset of the standard oEmbed JSON response
// fields this plugin uses. description is not part of the oEmbed spec, but
// a few providers include it anyway; it's mapped here on a best-effort
// basis and left empty (never a hard error) for providers that don't. html
// is used as a fallback description source for rich/video oEmbed responses
// (e.g. Twitter/X embeds the tweet text as the first <p> of html) that
// carry no separate description field.
type oEmbedResponse struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	AuthorName   string `json:"author_name"`
	ThumbnailURL string `json:"thumbnail_url"`
	HTML         string `json:"html"`
}

var (
	htmlFirstParaRegexp    = regexp.MustCompile(`(?s)<p[^>]*>(.*?)</p>`)
	htmlBreakRegexp        = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlTagRegexp          = regexp.MustCompile(`(?s)<[^>]*>`)
	spaceRunRegexp         = regexp.MustCompile(`[ \t]+`)
	spaceBeforePunctRegexp = regexp.MustCompile(`[ \t]+([,.:;!?])`)
	excessBlankLinesRegexp = regexp.MustCompile(`\n{3,}`)
)

// descriptionFromOEmbed picks the best available short-description text for
// an oEmbed response: the (non-standard) description field if present,
// otherwise a plain-text extraction of html's first paragraph.
func descriptionFromOEmbed(oembed oEmbedResponse) string {
	if oembed.Description != "" {
		return oembed.Description
	}
	match := htmlFirstParaRegexp.FindStringSubmatch(oembed.HTML)
	if match == nil {
		return ""
	}
	// <br> is a line break, not a word separator -- turn it into one before
	// the generic tag strip below so paragraph structure survives. Other
	// tags (e.g. the <a>...</a> wrapping a @mention) are replaced with a
	// space rather than dropped outright -- providers like Twitter/X often
	// have no literal whitespace around them in the source HTML, so
	// removing them outright runs adjacent words together (e.g.
	// "@Mining_Dutch,The"). The extra spacing this introduces is tidied up
	// below without touching the line breaks themselves.
	text := htmlBreakRegexp.ReplaceAllString(match[1], "\n")
	text = htmlTagRegexp.ReplaceAllString(text, " ")
	text = html.UnescapeString(text)
	text = spaceRunRegexp.ReplaceAllString(text, " ")
	text = spaceBeforePunctRegexp.ReplaceAllString(text, "$1")
	text = excessBlankLinesRegexp.ReplaceAllString(text, "\n\n")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// twitterNonMediaImagePrefixes are og:image URL prefixes X uses for anything
// that isn't the post's own attached photo/video, so none of them should be
// shown as the link card's thumbnail:
//   - abs.twimg.com/rweb/ssr/default/... is a fixed placeholder graphic X
//     serves on every post it declines to render real preview data for
//     (e.g. to an unrecognized user agent); it is never post-specific.
//   - pbs.twimg.com/profile_images/... is the post author's avatar, which X
//     serves as og:image on any text-only post that has no attached media
//     of its own.
//
// Real attached photos/videos are served from pbs.twimg.com/media/... (or
// pbs.twimg.com/ext_tw_video_thumb/... for video posters), which are left
// alone.
var twitterNonMediaImagePrefixes = []string{
	"https://abs.twimg.com/rweb/ssr/default/",
	"https://pbs.twimg.com/profile_images/",
}

func isTwitterNonMediaImage(imgURL string) bool {
	for _, prefix := range twitterNonMediaImagePrefixes {
		if strings.HasPrefix(imgURL, prefix) {
			return true
		}
	}
	return false
}

// openGraphTags covers the small subset of Open Graph (and Twitter Card,
// which mirrors it) meta tags used as a fallback source of preview data for
// pages whose oEmbed response carries no image of its own.
type openGraphTags struct {
	Description string
	Image       string
}

var (
	metaTagRegexp      = regexp.MustCompile(`(?i)<meta\s+[^>]*>`)
	metaPropertyRegexp = regexp.MustCompile(`(?i)(?:property|name)\s*=\s*"([^"]*)"`)
	metaContentRegexp  = regexp.MustCompile(`(?i)content\s*=\s*"([^"]*)"`)
)

// twitterCardCrawlerHosts are the hosts for which X only server-renders the
// real per-post og:image (actual attached media, or the author's avatar as
// a fallback) to a small allowlist of recognized embed-crawler user agents.
// Any other user agent, including a descriptive custom one, gets served a
// fixed generic placeholder graphic as og:image regardless of the post's
// content -- see isTwitterNonMediaImage.
var twitterCardCrawlerHosts = toSet("twitter.com", "x.com")

// fetchOpenGraphTags fetches pageURL's raw HTML and extracts the handful of
// og:*/twitter:* meta tags used as fallback preview data. A fetch failure
// yields a zero-value result -- an incomplete result (e.g. no image) is
// still useful to the caller, so this never treats that as fatal.
func fetchOpenGraphTags(f Fetcher, pageURL string) openGraphTags {
	// Some sites only server-render meta tags (skipping the JS-driven app
	// shell) for what looks like a link-preview crawler.
	userAgent := "Mozilla/5.0 (compatible; BisonRelayLinkPreview/1.0; +https://bisonrelay.org)"
	if parsed, err := url.Parse(pageURL); err == nil && twitterCardCrawlerHosts[normalizeHost(parsed.Hostname())] {
		// X's server-rendered og:image is only the real post media (or the
		// author's avatar for a text-only post) for a small allowlist of
		// known embed-crawler user agents; every other request, including
		// our own descriptive one above, gets a fixed generic placeholder
		// image instead.
		userAgent = "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)"
	}

	body, _, ok := f.Fetch(pageURL, map[string]string{"User-Agent": userAgent})
	if !ok {
		return openGraphTags{}
	}

	var tags openGraphTags
	for _, tag := range metaTagRegexp.FindAllString(string(body), -1) {
		prop := metaPropertyRegexp.FindStringSubmatch(tag)
		content := metaContentRegexp.FindStringSubmatch(tag)
		if prop == nil || content == nil {
			continue
		}
		value := html.UnescapeString(content[1])
		switch strings.ToLower(prop[1]) {
		case "og:image", "og:image:secure_url", "twitter:image":
			if tags.Image == "" {
				tags.Image = value
			}
		case "og:description", "twitter:description":
			if tags.Description == "" {
				tags.Description = value
			}
		}
	}
	return tags
}

var allowedImageContentTypes = toSet("image/jpeg", "image/png", "image/webp", "image/gif")

// fetchImageB64 fetches imgURL and returns its bytes base64-encoded, or ""
// if the fetch failed or its Content-Type isn't a known image type -- a
// missing/failed thumbnail degrades to a text-only card, never a hard error.
func fetchImageB64(f Fetcher, imgURL string) string {
	body, ct, ok := f.Fetch(imgURL, nil)
	if !ok {
		return ""
	}
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		// Some servers include a charset/etc suffix; only compare the base
		// type.
		ct = ct[:idx]
	}
	ct = strings.TrimSpace(ct)
	if !allowedImageContentTypes[ct] {
		return ""
	}
	return base64.StdEncoding.EncodeToString(body)
}

// FetchLinkCard resolves rawURL against the known matchers and fetches its
// oEmbed metadata (and, if present, the thumbnail image bytes) through f.
// ok is false if rawURL is invalid, matches no known domain, or its oEmbed
// fetch fails -- callers should fall back to plain-link rendering in all
// those cases. Only a missing/failed thumbnail degrades to a text-only card
// instead of failing outright, matching the old pluginmgr behavior this
// replaces.
func FetchLinkCard(f Fetcher, rawURL string) (Metadata, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return Metadata{}, false
	}

	m, ok := findMatcher(parsed.Hostname())
	if !ok {
		return Metadata{}, false
	}

	endpoint := strings.Replace(m.metadataEndpoint, "{url}", url.QueryEscape(rawURL), 1)
	body, _, ok := f.Fetch(endpoint, nil)
	if !ok {
		return Metadata{}, false
	}

	var oembed oEmbedResponse
	if err := json.Unmarshal(body, &oembed); err != nil {
		return Metadata{}, false
	}

	metadata := Metadata{
		Title:       oembed.Title,
		Description: descriptionFromOEmbed(oembed),
		Author:      oembed.AuthorName,
		Player:      m.player,
	}

	thumbnailURL := oembed.ThumbnailURL
	if thumbnailURL == "" {
		// The oEmbed spec has no image field for a plain link/photo
		// response (as opposed to a video's thumbnail_url), which is
		// exactly the case for e.g. a tweet with an attached photo. Fall
		// back to scraping the og:image (and, if we still have no
		// description, og:description) meta tags from the linked page
		// itself -- the same technique other chat apps' unfurlers use, and
		// one most sites (including X) serve in the page's raw HTML
		// without needing JS.
		og := fetchOpenGraphTags(f, rawURL)
		thumbnailURL = og.Image
		if metadata.Description == "" {
			metadata.Description = og.Description
		}
	}

	if isTwitterNonMediaImage(thumbnailURL) {
		// Neither X's generic placeholder graphic nor the post author's
		// avatar is the post's actual attached media -- showing either is
		// worse than showing no image at all, so degrade to a text-only
		// card instead.
		thumbnailURL = ""
	}

	if thumbnailURL != "" {
		metadata.ThumbnailB64 = fetchImageB64(f, thumbnailURL)
	}

	return metadata, true
}
