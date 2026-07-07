package linkcard

import "testing"

func TestFindMatcher(t *testing.T) {
	cases := []struct {
		host    string
		wantOK  bool
		wantEnd string
	}{
		{"youtube.com", true, "https://www.youtube.com/oembed?url={url}&format=json"},
		{"www.youtube.com", true, "https://www.youtube.com/oembed?url={url}&format=json"},
		{"youtu.be", true, "https://www.youtube.com/oembed?url={url}&format=json"},
		{"m.youtube.com", true, "https://www.youtube.com/oembed?url={url}&format=json"},
		{"twitter.com", true, "https://publish.twitter.com/oembed?url={url}"},
		{"x.com", true, "https://publish.twitter.com/oembed?url={url}"},
		{"WWW.X.COM", true, "https://publish.twitter.com/oembed?url={url}"},
		{"example.com", false, ""},
	}
	for _, c := range cases {
		m, ok := findMatcher(c.host)
		if ok != c.wantOK {
			t.Errorf("findMatcher(%q) ok = %v, want %v", c.host, ok, c.wantOK)
			continue
		}
		if ok && m.metadataEndpoint != c.wantEnd {
			t.Errorf("findMatcher(%q) endpoint = %q, want %q", c.host, m.metadataEndpoint, c.wantEnd)
		}
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"WWW.Example.com": "example.com",
		"example.com":     "example.com",
		"www.x.com":       "x.com",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Errorf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDescriptionFromOEmbed(t *testing.T) {
	// Prefers the explicit description field when present.
	got := descriptionFromOEmbed(oEmbedResponse{Description: "explicit"})
	if got != "explicit" {
		t.Errorf("descriptionFromOEmbed = %q, want %q", got, "explicit")
	}

	// Falls back to the first <p> of html, converting <br> to newlines and
	// stripping other tags to spaces (not dropping them outright).
	got = descriptionFromOEmbed(oEmbedResponse{
		HTML: `<blockquote><p>Hello <a href="x">@Mining_Dutch</a>,<br>the sky is blue.</p></blockquote>`,
	})
	want := "Hello @Mining_Dutch,\nthe sky is blue."
	if got != want {
		t.Errorf("descriptionFromOEmbed = %q, want %q", got, want)
	}

	// No description and no html paragraph -> empty, not an error.
	got = descriptionFromOEmbed(oEmbedResponse{})
	if got != "" {
		t.Errorf("descriptionFromOEmbed = %q, want empty", got)
	}
}

func TestIsTwitterNonMediaImage(t *testing.T) {
	cases := map[string]bool{
		"https://abs.twimg.com/rweb/ssr/default/foo.png":      true,
		"https://pbs.twimg.com/profile_images/123/avatar.jpg": true,
		"https://pbs.twimg.com/media/abc123.jpg":              false,
		"":                                                    false,
	}
	for in, want := range cases {
		if got := isTwitterNonMediaImage(in); got != want {
			t.Errorf("isTwitterNonMediaImage(%q) = %v, want %v", in, got, want)
		}
	}
}

// fakeFetcher serves canned responses keyed by exact URL, and records the
// headers each call was made with (keyed by URL) so tests can assert on
// e.g. the Twitter-crawler User-Agent trick.
type fakeFetcher struct {
	responses map[string]fakeResponse
	headers   map[string]map[string]string
}

type fakeResponse struct {
	body        []byte
	contentType string
}

func (f *fakeFetcher) Fetch(rawURL string, headers map[string]string) ([]byte, string, bool) {
	if f.headers == nil {
		f.headers = map[string]map[string]string{}
	}
	f.headers[rawURL] = headers
	resp, ok := f.responses[rawURL]
	if !ok {
		return nil, "", false
	}
	return resp.body, resp.contentType, true
}

func TestFetchLinkCardInvalidURL(t *testing.T) {
	f := &fakeFetcher{responses: map[string]fakeResponse{}}
	if _, ok := FetchLinkCard(f, "not a url"); ok {
		t.Error("FetchLinkCard(invalid) ok = true, want false")
	}
	if _, ok := FetchLinkCard(f, "ftp://example.com/x"); ok {
		t.Error("FetchLinkCard(ftp scheme) ok = true, want false")
	}
}

func TestFetchLinkCardUnknownDomain(t *testing.T) {
	f := &fakeFetcher{responses: map[string]fakeResponse{}}
	if _, ok := FetchLinkCard(f, "https://example.com/thing"); ok {
		t.Error("FetchLinkCard(unmatched domain) ok = true, want false")
	}
}

func TestFetchLinkCardOEmbedFetchFails(t *testing.T) {
	f := &fakeFetcher{responses: map[string]fakeResponse{}}
	if _, ok := FetchLinkCard(f, "https://youtube.com/watch?v=abc"); ok {
		t.Error("FetchLinkCard(fetch fails) ok = true, want false")
	}
}

func TestFetchLinkCardYouTubeHappyPath(t *testing.T) {
	rawURL := "https://youtube.com/watch?v=abc"
	endpoint := "https://www.youtube.com/oembed?url=" + `https%3A%2F%2Fyoutube.com%2Fwatch%3Fv%3Dabc` + "&format=json"
	f := &fakeFetcher{responses: map[string]fakeResponse{
		endpoint:                            {body: []byte(`{"title":"A Video","author_name":"Someone","thumbnail_url":"https://i.ytimg.com/vi/abc/hq.jpg"}`)},
		"https://i.ytimg.com/vi/abc/hq.jpg": {body: []byte("fake-image-bytes"), contentType: "image/jpeg"},
	}}

	metadata, ok := FetchLinkCard(f, rawURL)
	if !ok {
		t.Fatal("FetchLinkCard ok = false, want true")
	}
	if metadata.Title != "A Video" || metadata.Author != "Someone" {
		t.Errorf("metadata = %+v", metadata)
	}
	if metadata.ThumbnailB64 == "" {
		t.Error("expected a thumbnail to be fetched and encoded")
	}
}

func TestFetchLinkCardTwitterUsesCrawlerUserAgentForOGFallback(t *testing.T) {
	rawURL := "https://x.com/someuser/status/123"
	endpoint := "https://publish.twitter.com/oembed?url=" + `https%3A%2F%2Fx.com%2Fsomeuser%2Fstatus%2F123`
	f := &fakeFetcher{responses: map[string]fakeResponse{
		// No thumbnail_url in the oEmbed response -> triggers the og:image
		// scrape fallback against rawURL itself.
		endpoint: {body: []byte(`{"title":"A Post","author_name":"Someone"}`)},
		rawURL: {body: []byte(`<html><head>
			<meta property="og:image" content="https://pbs.twimg.com/media/real-photo.jpg">
			<meta property="og:description" content="the actual tweet text">
			</head></html>`)},
	}}

	metadata, ok := FetchLinkCard(f, rawURL)
	if !ok {
		t.Fatal("FetchLinkCard ok = false, want true")
	}
	if metadata.Description != "the actual tweet text" {
		t.Errorf("metadata.Description = %q", metadata.Description)
	}

	gotUA := f.headers[rawURL]["User-Agent"]
	wantUA := "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)"
	if gotUA != wantUA {
		t.Errorf("og:image fetch User-Agent = %q, want %q", gotUA, wantUA)
	}
}

func TestFetchLinkCardFiltersTwitterPlaceholderImage(t *testing.T) {
	rawURL := "https://x.com/someuser/status/123"
	endpoint := "https://publish.twitter.com/oembed?url=" + `https%3A%2F%2Fx.com%2Fsomeuser%2Fstatus%2F123`
	f := &fakeFetcher{responses: map[string]fakeResponse{
		endpoint: {body: []byte(`{"title":"A Post"}`)},
		rawURL: {body: []byte(`<html><head>
			<meta property="og:image" content="https://abs.twimg.com/rweb/ssr/default/placeholder.png">
			</head></html>`)},
	}}

	metadata, ok := FetchLinkCard(f, rawURL)
	if !ok {
		t.Fatal("FetchLinkCard ok = false, want true")
	}
	if metadata.ThumbnailB64 != "" {
		t.Error("expected the X placeholder image to be filtered out, got a thumbnail")
	}
}

func TestFetchLinkCardBadThumbnailContentTypeDegradesGracefully(t *testing.T) {
	rawURL := "https://youtube.com/watch?v=abc"
	endpoint := "https://www.youtube.com/oembed?url=" + `https%3A%2F%2Fyoutube.com%2Fwatch%3Fv%3Dabc` + "&format=json"
	f := &fakeFetcher{responses: map[string]fakeResponse{
		endpoint:                            {body: []byte(`{"title":"A Video","thumbnail_url":"https://i.ytimg.com/vi/abc/hq.jpg"}`)},
		"https://i.ytimg.com/vi/abc/hq.jpg": {body: []byte("<html>not an image</html>"), contentType: "text/html"},
	}}

	metadata, ok := FetchLinkCard(f, rawURL)
	if !ok {
		t.Fatal("FetchLinkCard ok = false, want true")
	}
	if metadata.Title != "A Video" {
		t.Errorf("metadata.Title = %q", metadata.Title)
	}
	if metadata.ThumbnailB64 != "" {
		t.Error("expected no thumbnail for a disallowed content type")
	}
}
