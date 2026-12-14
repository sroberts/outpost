package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// A reset link is made from the person's page, not only the People list,
// and the panel showing it comes back to their page (#216).
func TestPerson_ResetLinkFromTheirPage(t *testing.T) {
	h, admin, _ := personSetup(t)
	page := body(t, h.get(admin, portal+"/people/jo"))
	if !strings.Contains(page, `name="action" value="reset"`) {
		t.Fatal("jo's page offers no reset link")
	}
	if strings.Contains(page, "use Reset password on") {
		t.Error("jo's page still sends the admin to People for a reset link")
	}
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"reset"}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Reset link for Jo") {
		t.Fatalf("reset from jo's page = %d; want the link shown", resp.StatusCode)
	}
	if !strings.Contains(page, `<a class="button" href="/people/jo">Done</a>`) {
		t.Error("Done doesn't go back to jo's page")
	}
	// Someone with a password gets no invite link from here.
	if strings.Contains(body(t, h.get(admin, portal+"/people/jo")), `name="action" value="invite"`) {
		t.Error("jo, who has a password, is offered an invite link")
	}
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"invite"}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || strings.Contains(page, "Invite link for Jo") {
		t.Errorf("an invite for someone with a password = %d", resp.StatusCode)
	}
}

func TestPerson_InviteLinkFromTheirPage(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Sam"}, "username": {"sam"}})
	if page := body(t, resp); !strings.Contains(page, "Invite link for Sam") {
		t.Fatalf("inviting sam = %d", resp.StatusCode)
	}
	page := body(t, h.get(admin, portal+"/people/sam"))
	if !strings.Contains(page, `name="action" value="invite"`) || !strings.Contains(page, "New invite link") {
		t.Fatal("sam's page offers no new invite link")
	}
	if strings.Contains(page, `name="action" value="reset"`) {
		t.Error("sam, with no password yet, is offered a reset link")
	}
	resp = h.post(admin, portal+"/people/sam", portal, url.Values{"action": {"invite"}})
	if page := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(page, "Invite link for Sam") ||
		!strings.Contains(page, `href="/people/sam">Done`) {
		t.Errorf("a new invite from sam's page = %d", resp.StatusCode)
	}
	resp = h.post(admin, portal+"/people/sam", portal, url.Values{"action": {"reset"}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "doesn&#39;t fit") {
		t.Errorf("a reset for someone with no password = %d", resp.StatusCode)
	}
}

// No link for someone turned off, and none for the admin themselves, whose
// own password is changed on their account page.
func TestPerson_NoLinkForTheTurnedOffOrYourself(t *testing.T) {
	h, admin, _ := personSetup(t)
	if err := h.store.SetDisabled("jo", true); err != nil {
		t.Fatal(err)
	}
	if page := body(t, h.get(admin, portal+"/people/jo")); strings.Contains(page, `name="action" value="reset"`) {
		t.Error("jo, turned off, is offered a reset link")
	}
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"reset"}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "back on first") {
		t.Errorf("a reset for someone turned off = %d", resp.StatusCode)
	}
	resp = h.post(admin, portal+"/people/root", portal, url.Values{"action": {"reset"}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || strings.Contains(page, "Reset link for") {
		t.Errorf("a reset link for yourself = %d", resp.StatusCode)
	}
}

func TestPerson_EditFromTheirPage(t *testing.T) {
	h, admin, _ := personSetup(t)
	if err := h.store.SetProfile("root", "", "root@example.com"); err != nil {
		t.Fatal(err)
	}
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"edit"}, "display_name": {"Jo Bloggs"}, "email": {"jo@example.com"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/people/jo?done=edited#details" {
		t.Fatalf("edit = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	u, _ := h.store.GetUser("jo")
	if u.DisplayName != "Jo Bloggs" || u.Email != "jo@example.com" || u.EmailSelfSet {
		t.Errorf("after the edit: %q %q self %v", u.DisplayName, u.Email, u.EmailSelfSet)
	}
	if page := body(t, h.get(admin, portal+"/people/jo?done=edited")); !strings.Contains(page, "Saved Jo Bloggs&#39;s details.") {
		t.Error("no confirmation after the edit")
	}
	// A taken email keeps what was typed, beside the error.
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"edit"}, "display_name": {"Joanna"}, "email": {"root@example.com"}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, `value="Joanna"`) || !strings.Contains(page, `value="root@example.com"`) ||
		!strings.Contains(page, `id="edit-error"`) {
		t.Errorf("a taken email = %d, typed values kept: %v", resp.StatusCode, strings.Contains(page, `value="Joanna"`))
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Jo Bloggs" {
		t.Errorf("the refused edit changed the name to %q", u.DisplayName)
	}
}

// An email someone set themselves is confirmed with one button on their
// page, and only the address the admin was shown (#221).
func TestPerson_ConfirmASelfSetEmail(t *testing.T) {
	h, admin, _ := personSetup(t)
	if err := h.store.SetOwnProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	page := body(t, h.get(admin, portal+"/people/jo"))
	if !strings.Contains(page, "Confirm their email") || strings.Contains(page, "open Edit") {
		t.Fatal("jo's page has no Confirm button for a self-set email")
	}
	selfSet := func() bool {
		u, err := h.store.GetUser("jo")
		if err != nil {
			t.Fatal(err)
		}
		return u.EmailSelfSet
	}
	// Changed by jo since the page loaded: the old address isn't confirmed
	// as the new one.
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"confirm"}, "email": {"old@example.com"}})
	if page := body(t, resp); resp.StatusCode != http.StatusConflict || !selfSet() || !strings.Contains(page, "changed since this page loaded") {
		t.Errorf("confirming a stale address = %d, still self-set %v", resp.StatusCode, selfSet())
	}
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"confirm"}, "email": {"jo@example.com"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || selfSet() {
		t.Fatalf("confirm = %d, still self-set %v", resp.StatusCode, selfSet())
	}
	if u, _ := h.store.GetUser("jo"); u.Email != "jo@example.com" || appEmail(u) != "jo@example.com" {
		t.Errorf("after confirming, email %q, apps see %q", u.Email, appEmail(u))
	}
	if page := body(t, h.get(admin, portal+"/people/jo")); strings.Contains(page, "Confirm their email") {
		t.Error("the Confirm button is still there")
	}
}

func TestPerson_NewActionsRefusedCrossOrigin(t *testing.T) {
	h, admin, _ := personSetup(t)
	if err := h.store.SetOwnProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	for _, form := range []url.Values{
		{"action": {"edit"}, "display_name": {"Mallory"}, "email": {"m@example.com"}},
		{"action": {"confirm"}, "email": {"jo@example.com"}},
		{"action": {"reset"}},
	} {
		resp := h.post(admin, portal+"/people/jo", "http://evil.test", form)
		page := body(t, resp)
		if resp.StatusCode != http.StatusForbidden || strings.Contains(page, "Reset link for") {
			t.Errorf("%s cross-origin = %d", form.Get("action"), resp.StatusCode)
		}
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Jo" || !u.EmailSelfSet {
		t.Errorf("a cross-origin form changed jo: %q self %v", u.DisplayName, u.EmailSelfSet)
	}
}

// Someone who can open no apps still sees the panel, and who to ask (#221).
func TestAccount_NoAppsStillSaysWhoToAsk(t *testing.T) {
	h, admin, jo := personSetup(t)
	page := body(t, h.get(jo, portal+"/account"))
	if !strings.Contains(page, "Apps you can open") || !strings.Contains(page, "ask whoever runs this Outpost") {
		t.Error("jo, with no apps, isn't told who to ask")
	}
	if page := body(t, h.get(admin, portal+"/account")); strings.Contains(page, "Apps you can open") {
		t.Error("the admin's page lists apps")
	}
}

// After a failed save, focus goes to the field at fault, and the password
// is marked as asked for only with a new email (#221).
func TestAccount_FailedSaveFocusesTheFieldAtFault(t *testing.T) {
	h, _, jo := personSetup(t)
	h.addUser(auth.User{Username: "sam", Email: "sam@example.com"})
	page := body(t, h.get(jo, portal+"/account"))
	if !strings.Contains(page, `data-recheck-for="details-email"`) || !strings.Contains(page, `data-saved=""`) {
		t.Error("the password field isn't tied to the email")
	}
	resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"sam@example.com"}, "current": {pw}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, `aria-invalid="true" autofocus data-saved=""`) {
		t.Errorf("a taken email = %d; want the email field focused", resp.StatusCode)
	}
	later()
	resp = h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"jo@example.com"}, "current": {"not it"}})
	page = body(t, resp)
	if !strings.Contains(page, `aria-invalid="true" autofocus>`) || !strings.Contains(page, `id="details-current"`) {
		t.Errorf("a wrong password = %d; want the password field focused", resp.StatusCode)
	}
}
