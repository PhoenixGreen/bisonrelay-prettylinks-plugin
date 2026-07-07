// Command bisonrelay-prettylinks-plugin is a Bison Relay dynamic-wasm
// plugin: it renders YouTube and X/Twitter links pasted into chat/posts/
// comments as native cards (title, author, description, thumbnail) instead
// of a plain URL. It's a headless plugin -- no nav item, no screens, just
// the CapabilityLinkCard capability -- so it only implements the required
// `alloc` export plus the single optional `fetch_link_card` export. Build
// with build.sh (GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared); see
// wasmhost's package doc in the bisonrelay repo for the ABI this
// implements. The actual scraping logic lives in the linkcard package,
// which has no wasm directives of its own and is what main_test.go-style
// coverage would target (see linkcard/linkcard_test.go).
package main

import (
	"encoding/json"
	"unsafe"

	"github.com/PhoenixGreen/bisonrelay-prettylinks-plugin/linkcard"
)

// --- host imports: the only I/O this plugin can perform ---

//go:wasmimport env fetch_url_ex
func hostFetchURLEx(url string, headersJSON string) uint64

//go:wasmimport env fetch_last_content_type
func hostFetchLastContentType() uint64

// --- ABI plumbing every dynamic-wasm plugin needs ---

// pinned keeps allocated buffers alive: nothing else references them once
// alloc returns, so without this the Go GC could collect the memory the
// host is about to write to (or has just written to) before it's read.
var pinned = map[int32][]byte{}

//go:wasmexport alloc
func alloc(size int32) int32 {
	if size == 0 {
		size = 1
	}
	buf := make([]byte, size)
	// go vet flags this uintptr(unsafe.Pointer(...)) conversion as a
	// possible misuse since the address outlives the expression it's
	// taken in -- but Go's allocator doesn't move objects, and buf is
	// kept alive via pinned (keyed by this same address) for as long as
	// the host needs it, so there's no actual staleness risk here.
	ptr := int32(uintptr(unsafe.Pointer(&buf[0])))
	pinned[ptr] = buf
	return ptr
}

func readMem(ptr, length uint32) []byte {
	if length == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(uintptr(ptr))), length)
}

func unpack(packed uint64) (ptr, length uint32) {
	return uint32(packed >> 32), uint32(packed & 0xFFFFFFFF)
}

func writeResult(data []byte) uint64 {
	ptr := alloc(int32(len(data)))
	copy(pinned[ptr], data)
	return (uint64(uint32(ptr)) << 32) | uint64(len(data))
}

// --- linkcard.Fetcher implementation, backed by the host imports above ---

type hostBridge struct{}

func (hostBridge) Fetch(rawURL string, headers map[string]string) (body []byte, contentType string, ok bool) {
	headersJSON := "{}"
	if len(headers) > 0 {
		if b, err := json.Marshal(headers); err == nil {
			headersJSON = string(b)
		}
	}
	body = readMem(unpack(hostFetchURLEx(rawURL, headersJSON)))
	if body == nil {
		return nil, "", false
	}
	contentType = string(readMem(unpack(hostFetchLastContentType())))
	return body, contentType, true
}

// fetch_link_card returns a packed-pointer result of 0 (empty) when
// linkcard.FetchLinkCard reports ok=false -- the host then fails to
// unmarshal it and Runtime.FetchLinkCard returns a hard error, so the
// caller falls back to plain-link rendering.
//
//go:wasmexport fetch_link_card
func fetchLinkCard(rawURL string) uint64 {
	metadata, ok := linkcard.FetchLinkCard(hostBridge{}, rawURL)
	if !ok {
		return 0
	}
	b, err := json.Marshal(metadata)
	if err != nil {
		return 0
	}
	return writeResult(b)
}

func main() {}
