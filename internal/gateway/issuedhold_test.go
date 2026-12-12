package gateway

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var heldAttr = regexp.MustCompile(`data-held="([^"]+)"`)
var linkInput = regexp.MustCompile(`id="issued-url"[^>]*value="([^"]+)"`)

// A link just made can be fetched again for a few minutes by the admin who
// made it, from the same sign-in, so a reload needn't post again and end it
// (#206). Nobody else gets it, and a newer link for the same person ends it.
func TestPeople_IssuedLinkIsHeldBrieflyForItsAdmin(t *testing.T) {
	h, admin, jo := personSetup(t)
	now := time.Now()
	h.g.now = func() time.Time { return now }

	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"jo"}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d", resp.StatusCode)
	}
	m, l := heldAttr.FindStringSubmatch(page), linkInput.FindStringSubmatch(page)
	if m == nil || l == nil {
		t.Fatalf("no held URL or no link on the page:\n%s", page)
	}
	held, link := html.UnescapeString(m[1]), l[1]
	if !strings.HasPrefix(held, "/people?issued=") {
		t.Fatalf("held URL = %q", held)
	}

	// The same admin, same sign-in: the same link, not a new one.
	again := body(t, h.get(admin, portal+held))
	if !strings.Contains(again, link) {
		t.Error("fetching the held URL doesn't show the link just made")
	}

	// Another sign-in of the same admin, or someone else, sees nothing.
	if page := body(t, h.get(h.signedIn("root"), portal+held)); strings.Contains(page, link) || !strings.Contains(page, "shown here any more") {
		t.Error("another sign-in was shown the link")
	}
	if page := body(t, h.get(jo, portal+held)); strings.Contains(page, link) {
		t.Error("a non-admin was shown the link")
	}

	// Gone after five minutes.
	now = now.Add(issuedHoldFor)
	if page := body(t, h.get(admin, portal+held)); strings.Contains(page, link) {
		t.Error("the link was still shown after it should have gone")
	}
}

func TestPeople_NewerLinkEndsTheHeldOne(t *testing.T) {
	h, admin, _ := personSetup(t)
	first := heldAttr.FindStringSubmatch(body(t, h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"jo"}})))
	second := body(t, h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"jo"}}))
	if first == nil || heldAttr.FindStringSubmatch(second) == nil {
		t.Fatal("no held URL")
	}
	if page := body(t, h.get(admin, portal+html.UnescapeString(first[1]))); strings.Contains(page, `id="issued-url"`) {
		t.Error("a link a newer one replaced is still shown")
	}
}
