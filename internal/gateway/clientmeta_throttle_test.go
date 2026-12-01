package gateway

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// /oauth/authorize fetches the client's document before it looks for a
// session, so a device that isn't signed in can make the gateway fetch.
// Past the free allowance, an address gets a 429 and nothing is fetched (#175).
func TestAuthorize_ThrottlesDocumentFetchesPerAddress(t *testing.T) {
	h, _ := funnelMCPHarness(t)
	now := time.Now()
	h.g.now = func() time.Time { return now }
	doc := newClientDoc(t, h)
	doc.status.Store(http.StatusNotFound) // never cached, so every request fetches
	c := h.client(false)                  // not signed in
	u := portal + oauthAuthorizePath + "?" + authorizeQuery(doc.id).Encode()

	// The free allowance, and the one that starts the backing off.
	for i := 0; i <= clientMetaFetchesFree; i++ {
		resp := h.get(c, u)
		_ = body(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("request %d = %d; want 400 (couldn't check the client)", i+1, resp.StatusCode)
		}
	}
	resp := h.get(c, u)
	page := body(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("past the allowance = %d, Retry-After %q; want 429 with one", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if !strings.Contains(page, "Too many apps") {
		t.Errorf("the 429 page doesn't say why:\n%s", page)
	}
	if got, want := int(doc.hits.Load()), clientMetaFetchesFree+1; got != want {
		t.Errorf("%d fetches; want %d, none for the throttled request", got, want)
	}

	// Once the wait is over, it may fetch again.
	now = now.Add(2 * throttleBase)
	if resp := h.get(c, u); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("after the wait = %d; want 400", resp.StatusCode)
	}
}

// A cached document costs nothing, so the consent page and its form, or a
// client reconnecting, never run into the throttle.
func TestAuthorize_CachedDocumentIsNotCounted(t *testing.T) {
	h, _ := funnelMCPHarness(t)
	doc := newClientDoc(t, h)
	c := h.client(false)
	u := portal + oauthAuthorizePath + "?" + authorizeQuery(doc.id).Encode()
	for i := 0; i < 3*clientMetaFetchesFree; i++ {
		resp := h.get(c, u)
		_ = body(t, resp)
		if resp.StatusCode == http.StatusTooManyRequests {
			t.Fatalf("request %d was throttled with the document cached", i+1)
		}
	}
	if n := doc.hits.Load(); n != 1 {
		t.Errorf("%d fetches; want 1", n)
	}
}

// The limit is per address, and the gateway's own lookups aren't limited.
func TestClientMeta_ThrottleIsPerAddress(t *testing.T) {
	h, _ := funnelMCPHarness(t)
	now := time.Now()
	h.g.now = func() time.Time { return now }
	doc := newClientDoc(t, h)
	doc.status.Store(http.StatusNotFound)

	for i := 0; i <= clientMetaFetchesFree; i++ {
		_, _ = h.g.clientMetadataFor(t.Context(), doc.id, "100.64.0.7") // 404s; counted
	}
	var throttled errClientMetaThrottled
	if _, err := h.g.clientMetadataFor(t.Context(), doc.id, "100.64.0.7"); !errors.As(err, &throttled) {
		t.Fatalf("the busy address = %v; want throttled", err)
	}
	if _, err := h.g.clientMetadataFor(t.Context(), doc.id, "100.64.0.8"); errors.As(err, &throttled) {
		t.Error("another address was throttled too")
	}
	if _, err := h.g.clientMetadata(t.Context(), doc.id); errors.As(err, &throttled) {
		t.Error("the gateway's own lookup was throttled")
	}
}

// Another site can't make a visitor's browser drive fetches, with an image,
// a script's fetch or a hidden frame, and spend that visitor's allowance; a
// page loaded on its own, as a client sends the browser, still fetches.
func TestAuthorize_SubresourceLoadsDontFetch(t *testing.T) {
	h, _ := funnelMCPHarness(t)
	doc := newClientDoc(t, h)
	doc.status.Store(http.StatusNotFound)
	c := h.client(false)
	u := portal + oauthAuthorizePath + "?" + authorizeQuery(doc.id).Encode()

	for _, dest := range []string{"image", "empty", "iframe", "script"} {
		resp := h.get(c, u, "Sec-Fetch-Dest", dest, "Sec-Fetch-Site", "cross-site")
		_ = body(t, resp)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Dest %s = %d; want 403", dest, resp.StatusCode)
		}
	}
	for i := 0; i <= 3*clientMetaFetchesFree; i++ {
		resp := h.get(c, u, "Sec-Fetch-Dest", "image")
		_ = body(t, resp)
		if resp.StatusCode == http.StatusTooManyRequests {
			t.Fatalf("request %d spent the address's allowance", i+1)
		}
	}
	if n := doc.hits.Load(); n != 0 {
		t.Fatalf("%d fetches for loads that weren't pages; want 0", n)
	}

	resp := h.get(c, u, "Sec-Fetch-Dest", "document", "Sec-Fetch-Site", "cross-site")
	_ = body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || doc.hits.Load() != 1 {
		t.Errorf("a page load = %d after %d fetches; want 400 after 1", resp.StatusCode, doc.hits.Load())
	}
}
