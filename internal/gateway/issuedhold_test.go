package gateway

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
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

// The page fetched again from the held URL says what a reload does there,
// not the warning meant for the answer to a post.
func TestPeople_HeldPageDoesNotWarnAboutReposting(t *testing.T) {
	h, admin, _ := personSetup(t)
	m := heldAttr.FindStringSubmatch(body(t, h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"jo"}})))
	if m == nil {
		t.Fatal("no held URL")
	}
	page := body(t, h.get(admin, portal+html.UnescapeString(m[1])))
	if !heldAttr.MatchString(page) || strings.Contains(page, "It won't be shown again") {
		t.Errorf("the held page lost its held URL or warns about reposting:\n%s", page)
	}
}

// A held link isn't shown once it can't be used: its person removed, or
// their invite accepted.
func TestPeople_HeldLinkGoesWhenItCantBeUsed(t *testing.T) {
	h, admin, _ := personSetup(t)
	h.addUser(auth.User{Username: "sam"})
	invite := func(name string) string {
		t.Helper()
		m := heldAttr.FindStringSubmatch(body(t, h.post(admin, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {name}})))
		if m == nil {
			t.Fatalf("no held URL for %s", name)
		}
		return html.UnescapeString(m[1])
	}
	shown := func(held string) bool { return strings.Contains(body(t, h.get(admin, portal+held)), `id="issued-url"`) }

	removed := invite("Kim Lee")
	if !shown(removed) {
		t.Fatal("a held invite isn't shown at all")
	}
	if err := h.store.RemoveUser("kim.lee"); err != nil {
		t.Fatal(err)
	}
	if shown(removed) {
		t.Error("an invite for someone removed is still shown")
	}

	accepted := invite("Ash Ray")
	if err := h.store.SetPassword("ash.ray", "a perfectly good password"); err != nil {
		t.Fatal(err)
	}
	if shown(accepted) {
		t.Error("an invite already accepted is still shown")
	}
}
