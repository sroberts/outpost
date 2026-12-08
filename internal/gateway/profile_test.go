package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/supervisor"
)

func TestAccount_NameAloneNeedsNoPassword(t *testing.T) {
	h, _, jo := personSetup(t)
	resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {" Joanna "}, "email": {""}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/account?saved=details#details" {
		t.Fatalf("save name = %d %q\n%s", resp.StatusCode, resp.Header.Get("Location"), body(t, resp))
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Joanna" {
		t.Errorf("display name = %q", u.DisplayName)
	}
	if page := body(t, h.get(jo, portal+"/account?saved=details")); !strings.Contains(page, "Saved your details.") {
		t.Error("no notice after saving")
	}
}

func TestAccount_EmailAsksForYourPasswordAndIsYoursAlone(t *testing.T) {
	h, _, jo := personSetup(t)
	if err := h.store.SetProfile("root", "", "root@example.com"); err != nil {
		t.Fatal(err)
	}

	resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"jo@example.com"}, "current": {"wrong"}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(page, "your current password.") {
		t.Fatalf("wrong password = %d\n%s", resp.StatusCode, page)
	}
	if u, _ := h.store.GetUser("jo"); u.Email != "" {
		t.Errorf("email changed without the password: %q", u.Email)
	}
	// What they typed comes back, so a slip doesn't cost them the form.
	if !strings.Contains(page, `value="jo@example.com"`) {
		t.Error("the typed email wasn't kept")
	}
	later()

	resp = h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"ROOT@example.com"}, "current": {pw}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "Someone else here already has that email.") {
		t.Fatalf("taken email = %d\n%s", resp.StatusCode, page)
	}
	// Who has it isn't this page's to say.
	if strings.Contains(page, "root already has") {
		t.Error("the refusal named the person with that email")
	}
	later()

	resp = h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"jo@example.com"}, "current": {pw}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save email = %d", resp.StatusCode)
	}
	u, _ := h.store.GetUser("jo")
	if u.Email != "jo@example.com" || !u.EmailSelfSet {
		t.Errorf("after saving: email %q, self-set %v", u.Email, u.EmailSelfSet)
	}
	if _, err := h.store.UserForTailnetLogin("jo@example.com"); err == nil {
		t.Error("an email jo set matched a tailnet login")
	}
}

// An admin saving someone's edit form vouches for the email they set; the
// People page says which ones are still theirs alone.
func TestPeople_SelfSetEmailIsMarkedUntilAnAdminSavesIt(t *testing.T) {
	h, admin, _ := personSetup(t)
	if err := h.store.SetOwnProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	if page := body(t, h.get(admin, portal+"/people")); !strings.Contains(page, "jo@example.com (set by them)") {
		t.Error("the People list doesn't mark jo's self-set email")
	}
	if page := body(t, h.get(admin, portal+"/people/jo")); !strings.Contains(page, "jo@example.com (set by them)") {
		t.Error("jo's page doesn't mark the self-set email")
	}
	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"edit"}, "username": {"jo"}, "display_name": {"Jo"}, "email": {"jo@example.com"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin edit = %d", resp.StatusCode)
	}
	if u, _ := h.store.GetUser("jo"); u.EmailSelfSet {
		t.Error("the admin's save left the email marked self-set")
	}
	if u, err := h.store.UserForTailnetLogin("jo@example.com"); err != nil || u.Username != "jo" {
		t.Errorf("after the admin's save: %v %q", err, u.Username)
	}
}

// Renaming someone from the CLI or MCP touches only the name: it isn't a
// look at the email, so it can't vouch for one they set.
func TestEditPerson_NameOnlyDoesntVouchForTheirEmail(t *testing.T) {
	h, _, _ := personSetup(t)
	if err := h.store.SetOwnProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	name := "Joanna"
	u, err := EditPerson(h.store, "jo", &name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.DisplayName != "Joanna" || u.Email != "jo@example.com" || !u.EmailSelfSet {
		t.Errorf("after a name-only edit: %+v", u)
	}
}

func TestAccount_AppsYouCanOpen(t *testing.T) {
	h, admin, jo := personSetup(t)
	h.withServices(
		supervisor.ServiceStatus{Name: "yarr", Status: "running"},
		supervisor.ServiceStatus{Name: "wiki", Status: "running", Allow: []string{"group:family"}},
		supervisor.ServiceStatus{Name: "notes", Status: "running", Allow: []string{"jo"}},
		supervisor.ServiceStatus{Name: "books", Status: "running", Allow: []string{"root"}},
	)
	page := body(t, h.get(jo, portal+"/account"))
	for _, want := range []string{"Apps you can open", "Open to everyone here", "Through the family group", "Shared with you"} {
		if !strings.Contains(page, want) {
			t.Errorf("jo's account page lacks %q", want)
		}
	}
	if strings.Contains(page, "books.outpost.test") {
		t.Error("jo's list shows an app only root can open")
	}
	// An admin opens everything, which the page already says.
	if page := body(t, h.get(admin, portal+"/account")); strings.Contains(page, "Apps you can open") {
		t.Error("the admin's page lists apps")
	}
}

func TestAccount_DetailsRefusedCrossOrigin(t *testing.T) {
	h, _, jo := personSetup(t)
	resp := h.post(jo, portal+"/account", "http://evil.test", url.Values{"action": {"details"}, "name": {"Mallory"}})
	_ = body(t, resp)
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Jo" {
		t.Errorf("a cross-origin post renamed jo to %q (status %d)", u.DisplayName, resp.StatusCode)
	}
}

// The list names an app as the catalog does: its title, or its name in
// title case when it has none, so "yarr" isn't "Yarr" one page over.
func TestAccount_OpenAppsNamesAppsAsTheCatalogDoes(t *testing.T) {
	h, _, jo := personSetup(t)
	h.withServices(
		supervisor.ServiceStatus{Name: "yarr", Status: "running"},
		supervisor.ServiceStatus{Name: "wiki", Title: "Family wiki", Status: "running"},
	)
	page := body(t, h.get(jo, portal+"/account"))
	for _, want := range []string{`/">Yarr</a>`, `/">Family wiki</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("jo's list lacks %s", want)
		}
	}
}

// An admin changing their own email vouches for it there and then, as
// saving it on the People page would: no "(set by them)" for them to clear.
func TestAccount_AdminsOwnEmailCountsAsConfirmed(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/account", portal, url.Values{"action": {"details"}, "name": {""}, "email": {"root@example.com"}, "current": {pw}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save email = %d", resp.StatusCode)
	}
	u, _ := h.store.GetUser("root")
	if u.Email != "root@example.com" || u.EmailSelfSet {
		t.Errorf("after saving: email %q, self-set %v", u.Email, u.EmailSelfSet)
	}
	if _, err := h.store.UserForTailnetLogin("root@example.com"); err != nil {
		t.Errorf("the admin's own email doesn't match a tailnet login: %v", err)
	}
}
