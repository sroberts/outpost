package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// ahead moves the gateway's clock on, past the wait a wrong password starts.
var ahead atomic.Int64

func later() { ahead.Add(int64(time.Minute)) }

// personSetup is an admin, root, and jo, who is signed in on a device of
// their own.
func personSetup(t *testing.T) (*harness, *http.Client, *http.Client) {
	t.Helper()
	h := newHarness(t)
	h.g.now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo", DisplayName: "Jo", Groups: []string{"family"}})
	return h, h.signedIn("root"), h.signedIn("jo")
}

// signedOut says c's sign-in is over: the account page sends it to log in.
func signedOut(h *harness, c *http.Client) bool {
	resp := h.get(c, portal+"/account")
	_ = body(h.t, resp)
	return resp.StatusCode == http.StatusFound && strings.HasPrefix(resp.Header.Get("Location"), "/login")
}

func TestPerson_AdminsOnlyAndNobodyIsA404(t *testing.T) {
	h, admin, jo := personSetup(t)
	if resp := h.get(jo, portal+"/people/root"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin GET = %d; want 403", resp.StatusCode)
	}
	resp := h.post(jo, portal+"/people/root", portal, url.Values{"action": {"disable"}})
	_ = body(t, resp)
	if u, _ := h.store.GetUser("root"); resp.StatusCode != http.StatusForbidden || u.Disabled {
		t.Errorf("non-admin POST = %d, root disabled %v", resp.StatusCode, u.Disabled)
	}
	if resp := h.get(admin, portal+"/people/nobody"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown person = %d; want 404", resp.StatusCode)
	}
	page := body(t, h.get(admin, portal+"/people"))
	if !strings.Contains(page, `<a href="/people/jo">Jo</a>`) {
		t.Error("the People list doesn't link jo's name to their page")
	}
	page = body(t, h.get(admin, portal+"/people/jo"))
	for _, want := range []string{"<h1>Jo</h1>", `value="family"`, "Turn off", "Remove Jo", "Where they're signed in", `aria-current="page">People`} {
		if !strings.Contains(page, want) {
			t.Errorf("jo's page lacks %q", want)
		}
	}
}

func TestPerson_TurnOffEndsAccessAndOnRestores(t *testing.T) {
	h, admin, jo := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"disable"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/people/jo?done=disabled#access" {
		t.Fatalf("turn off = %d %q\n%s", resp.StatusCode, resp.Header.Get("Location"), body(t, resp))
	}
	if u, _ := h.store.GetUser("jo"); !u.Disabled {
		t.Error("jo isn't turned off")
	}
	if !signedOut(h, jo) {
		t.Error("jo's sign-in outlived being turned off")
	}
	if page := body(t, h.get(admin, portal+resp.Header.Get("Location"))); !strings.Contains(page, "Jo is turned off") {
		t.Error("no notice after turning jo off")
	}
	h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"enable"}})
	if u, _ := h.store.GetUser("jo"); u.Disabled {
		t.Error("jo wasn't turned back on")
	}
}

func TestPerson_YouCantShutYourselfOut(t *testing.T) {
	h, admin, _ := personSetup(t)
	for _, action := range []string{"disable", "remove", "admin", "signout", "keys", "password"} {
		resp := h.post(admin, portal+"/people/root", portal, url.Values{
			"action": {action}, "admin": {"off"}, "confirm_username": {"root"}, "current": {pw},
			"password": {"another long password"}, "confirm": {"another long password"},
		})
		page := body(t, resp)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "That&#39;s you") {
			t.Errorf("%s on yourself = %d", action, resp.StatusCode)
		}
	}
	u, err := h.store.GetUser("root")
	if err != nil || u.Disabled || !u.Admin {
		t.Fatalf("root after trying to shut themselves out: %+v, %v", u, err)
	}
	if signedOut(h, admin) {
		t.Error("root was signed out")
	}
	page := body(t, h.get(admin, portal+"/people/root"))
	if strings.Contains(page, `value="disable"`) || strings.Contains(page, `value="remove"`) || !strings.Contains(page, "This is you.") {
		t.Error("your own page offers what you'd shut yourself out with")
	}
}

func TestPerson_AdminChangeAsksForYourPassword(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"admin"}, "admin": {"on"}, "current": {"wrong password"}})
	page := body(t, resp)
	if u, _ := h.store.GetUser("jo"); resp.StatusCode != http.StatusUnauthorized || u.Admin || !strings.Contains(page, "That isn&#39;t your current password.") {
		t.Fatalf("wrong password = %d, admin %v", resp.StatusCode, u.Admin)
	}
	later()
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"admin"}, "admin": {"on"}, "current": {pw}})
	if u, _ := h.store.GetUser("jo"); resp.StatusCode != http.StatusSeeOther || !u.Admin {
		t.Fatalf("right password = %d, admin %v", resp.StatusCode, u.Admin)
	}
	h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"admin"}, "admin": {"off"}, "current": {pw}})
	if u, _ := h.store.GetUser("jo"); u.Admin {
		t.Error("jo is still an admin")
	}
}

func TestPerson_GroupsReplaceTheList(t *testing.T) {
	h, admin, _ := personSetup(t)
	h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"groups"}, "groups": {"Friends, book-club"}})
	u, _ := h.store.GetUser("jo")
	if strings.Join(u.Groups, ",") != "book-club,friends" {
		t.Errorf("groups = %v; want book-club, friends", u.Groups)
	}
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"groups"}, "groups": {"no/slashes"}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "A group is lowercase") {
		t.Errorf("a bad group = %d", resp.StatusCode)
	}
	h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"groups"}, "groups": {""}})
	if u, _ := h.store.GetUser("jo"); len(u.Groups) != 0 {
		t.Errorf("emptied groups = %v", u.Groups)
	}
}

func TestPerson_SignOutOneAndEverywhere(t *testing.T) {
	h, admin, jo := personSetup(t)
	list, err := h.store.SignIns("jo")
	if err != nil || len(list) != 1 {
		t.Fatalf("jo's sign-ins = %v, %v", list, err)
	}
	page := body(t, h.get(admin, portal+"/people/jo"))
	if strings.Contains(page, "You&#39;re using this one") {
		t.Error("jo's sign-in is shown as the admin's own")
	}
	h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"end"}, "id": {list[0].ID}})
	if !signedOut(h, jo) {
		t.Error("ending jo's sign-in left it working")
	}
	jo2 := h.signedIn("jo")
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"signout"}})
	if resp.StatusCode != http.StatusSeeOther || !signedOut(h, jo2) {
		t.Errorf("sign out everywhere = %d", resp.StatusCode)
	}
	if signedOut(h, admin) {
		t.Error("signing jo out signed the admin out")
	}
}

func TestPerson_SetPassword(t *testing.T) {
	h, admin, jo := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"password"}, "password": {"a brand new password"}, "confirm": {"a different one entirely"}, "current": {pw}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "don&#39;t match") {
		t.Errorf("mismatch = %d", resp.StatusCode)
	}
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"password"}, "password": {"a brand new password"}, "confirm": {"a brand new password"}, "current": {"wrong"}})
	_ = body(t, resp)
	if _, err := h.store.Authenticate("jo", pw); resp.StatusCode != http.StatusUnauthorized || err != nil {
		t.Errorf("without the admin's password = %d; jo's password changed: %v", resp.StatusCode, err)
	}
	later()
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"password"}, "password": {"a brand new password"}, "confirm": {"a brand new password"}, "current": {pw}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("set password = %d\n%s", resp.StatusCode, body(t, resp))
	}
	if _, err := h.store.Authenticate("jo", "a brand new password"); err != nil {
		t.Errorf("the new password doesn't work: %v", err)
	}
	if !signedOut(h, jo) {
		t.Error("jo's sign-in outlived a new password")
	}
}

func TestPerson_ResetKeysAsksForYourPassword(t *testing.T) {
	h, admin, jo := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"keys"}, "current": {"wrong"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusUnauthorized || signedOut(h, jo) {
		t.Errorf("wrong password = %d, and jo signed out: %v", resp.StatusCode, signedOut(h, jo))
	}
	later()
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"keys"}, "current": {pw}})
	if resp.StatusCode != http.StatusSeeOther || !signedOut(h, jo) {
		t.Errorf("reset keys = %d; jo should be signed out", resp.StatusCode)
	}
}

func TestPerson_RemoveTakesTheTypedNameAndYourPassword(t *testing.T) {
	h, admin, jo := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"remove"}, "confirm_username": {"j"}, "current": {pw}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "Type jo to confirm.") {
		t.Errorf("wrong name = %d", resp.StatusCode)
	}
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"remove"}, "confirm_username": {"jo"}, "current": {"wrong"}})
	_ = body(t, resp)
	if _, err := h.store.GetUser("jo"); resp.StatusCode != http.StatusUnauthorized || err != nil {
		t.Fatalf("wrong password = %d; jo: %v", resp.StatusCode, err)
	}
	later()
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"remove"}, "confirm_username": {" JO "}, "current": {pw}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/people?done=removed&user=jo" {
		t.Fatalf("remove = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, err := h.store.GetUser("jo"); err == nil {
		t.Error("jo is still here")
	}
	if !signedOut(h, jo) {
		t.Error("jo's sign-in outlived their removal")
	}
	if page := body(t, h.get(admin, portal+"/people?done=removed&user=jo")); !strings.Contains(page, "Removed jo.") {
		t.Error("no notice after removing jo")
	}
	// Nobody can be said to be removed who's still here.
	if page := body(t, h.get(admin, portal+"/people?done=removed&user=root")); strings.Contains(page, "Removed root") {
		t.Error("a crafted link announced root's removal")
	}
}

func TestPerson_CrossOriginRefused(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", "https://evil.example", url.Values{"action": {"disable"}})
	_ = body(t, resp)
	if u, _ := h.store.GetUser("jo"); u.Disabled || resp.StatusCode < 400 {
		t.Errorf("cross-origin turn off = %d, disabled %v", resp.StatusCode, u.Disabled)
	}
}

func TestPeople_ClearedNameSaysSo(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"edit"}, "username": {"jo"}, "display_name": {""}})
	page := body(t, h.get(admin, portal+resp.Header.Get("Location")))
	if !strings.Contains(page, "With no name, they&#39;re shown by their username.") {
		t.Error("clearing jo's name saved without saying what that means")
	}
}

func TestPerson_WrongPasswordKeepsItsConfirmOpen(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"admin"}, "admin": {"on"}, "current": {"wrong"}})
	page := body(t, resp)
	if !strings.Contains(page, `<details class="confirm" name="access" open><summary class="pill"><span>Make an admin`) {
		t.Error("the admin change's confirm closed on a wrong password")
	}
	if !strings.Contains(page, `id="admin-current" name="current" type="password" autocomplete="current-password" required aria-describedby="admin-error"`) {
		t.Error("the wrong-password error isn't tied to the password field")
	}
	if strings.Count(page, "That isn&#39;t your current password.") != 1 {
		t.Error("the wrong-password error isn't shown exactly once")
	}
}

// A path that can't be a username isn't echoed onto the portal's page.
func TestPerson_ACraftedPathIsntRepeated(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.get(admin, portal+"/people/"+url.PathEscape("Call 555-0100 to restore access"))
	page := body(t, resp)
	if resp.StatusCode != http.StatusNotFound || strings.Contains(page, "555-0100") {
		t.Errorf("crafted path = %d, page repeats it: %v", resp.StatusCode, strings.Contains(page, "555-0100"))
	}
}
