# bisonrelay-prettylinks-plugin

A link-preview plugin for [Bison Relay](https://bisonrelay.org), built against its
dynamic-wasm plugin system (`client/pluginmgr` + `client/pluginmgr/wasmhost` in the main
repo). Renders YouTube and X/Twitter links pasted into chat/posts/comments as native cards
(title, author, description, thumbnail) instead of a plain URL.

This is a **headless** plugin: it contributes no nav item or screens, just the `link-card`
capability. For a URL whose host matches one of `manifest.json`'s `domains`, Bison Relay
calls this plugin's `fetch_link_card` export; for anything else it falls back to a plain
link without ever invoking the plugin. It fetches oEmbed metadata (YouTube's/Twitter's own
oEmbed endpoints), falling back to scraping Open Graph meta tags from the page itself when
the oEmbed response has no image (e.g. a tweet with an attached photo), then the thumbnail
image bytes -- all through the host's Tor-proxied `fetch_url_ex` import, since this plugin
has no network access of its own.

## Building

Requires Go 1.24+ (for `go:wasmexport`/`go:wasmimport`) -- no TinyGo, no cgo.

```sh
./build.sh      # -> plugin.wasm
```

## Packaging for import

```sh
./package.sh    # -> prettylinks-plugin-vX.Y.Z.zip (manifest.json + plugin.wasm)
```

## Installing in Bison Relay

Grab `prettylinks-plugin-vX.Y.Z.zip` from the [Releases](../../releases) page (or build it
yourself with `./package.sh`) -- import it as-is, no need to unzip it first.

In Bison Relay: Settings > Plugins > Import Plugin, then select the zip. This plugin ships
with `enabledByDefault: false`, so flip its switch on in the same list after importing.
Disable/remove it from there too.

## Layout

- `main.go` -- the plugin's WebAssembly ABI shim: `alloc` and `fetch_link_card` (the wasm
  exports), plus the `fetch_url_ex`/`fetch_last_content_type` host imports it wires up as a
  `linkcard.Fetcher`. Kept intentionally thin and untested natively (it can't be -- see
  below); all real logic lives in `linkcard`.
- `linkcard/` -- the actual scraping logic (oEmbed fetch, Open Graph fallback, X
  placeholder-image filtering, thumbnail content-type allowlisting), decoupled from the wasm
  ABI behind a small `Fetcher` interface so it builds and tests with the plain `go test`
  toolchain (`go test ./linkcard/...`) instead of only under `GOOS=wasip1 GOARCH=wasm`.
