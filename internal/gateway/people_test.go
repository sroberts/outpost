package gateway

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

func TestLinkURL(t *testing.T) {
	for _, c := range []struct {
		origin string
		p      auth.LinkPurpose
		want   string
	}{
		{"https://outpost.example", auth.LinkInvite, "https://outpost.example/welcome?t=a-b_c"},
		{"https://outpost.example/", auth.LinkReset, "https://outpost.example/reset?t=a-b_c"},
	} {
		if got := LinkURL(c.origin, c.p, "a-b_c"); got != c.want {
			t.Errorf("LinkURL(%q, %s) = %q; want %q", c.origin, c.p, got, c.want)
		}
	}
}

func TestSuggestUsername(t *testing.T) {
	for in, want := range map[string]string{
		"Alex Smith":            "alex.smith",
		"  Jo  ":                "jo",
		"Mary-Jane O'Neil":      "mary-jane.oneil",
		"Zoë":                   "zo",
		"李":                     "",
		"":                      "",
		".hidden":               "hidden",
		strings.Repeat("a", 40): strings.Repeat("a", 32),
	} {
		if got := suggestUsername(in); got != want {
			t.Errorf("suggestUsername(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestPersonStatus(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		u    auth.User
		want string
	}{
		{auth.User{HasPassword: true}, "active"},
		{auth.User{HasPassword: true, Disabled: true}, "turned off"},
		{auth.User{InviteExpiresAt: now.Add(time.Hour)}, "invited"},
		{auth.User{InviteExpiresAt: now.Add(-time.Hour)}, "invite expired"},
		{auth.User{}, "not set up"},
	} {
		if got := PersonStatus(c.u, now); got != c.want {
			t.Errorf("PersonStatus(%+v) = %q; want %q", c.u, got, c.want)
		}
	}
}

func TestInvitePerson(t *testing.T) {
	h := newHarness(t)
	u, tok, _, err := InvitePerson(h.store, Invite{Username: " Jo ", DisplayName: "Jo", Groups: []string{"family"}}, "root")
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "jo" || u.HasPassword || tok == "" {
		t.Fatalf("InvitePerson = %+v, %q", u, tok)
	}
	// Named alone, they get a new link and the old one stops.
	_, again, _, err := InvitePerson(h.store, Invite{Username: "jo"}, "root")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.LookupLink(tok, auth.LinkInvite); err == nil {
		t.Error("the first invite still works after a second was made")
	}
	if _, err := h.store.LookupLink(again, auth.LinkInvite); err != nil {
		t.Errorf("second invite: %v", err)
	}
	// Named with details, it's a mistake rather than a resend.
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "jo", Admin: true}, "root"); err == nil {
		t.Error("inviting an existing user with details was taken as a resend")
	}
	if u, _ := h.store.GetUser("jo"); u.Admin {
		t.Error("a refused invite made jo an admin")
	}
}

// EditPerson finds someone by the username as typed, as InvitePerson and a
// reset link do, so "Jo " from the CLI or the API edits jo.
func TestEditPerson_NormalisesUsername(t *testing.T) {
	h := newHarness(t)
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "jo"}, "root"); err != nil {
		t.Fatal(err)
	}
	name := "Jo Bloggs"
	u, err := EditPerson(h.store, " Jo ", &name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "jo" || u.DisplayName != "Jo Bloggs" {
		t.Errorf("EditPerson = %+v", u)
	}
}

var linkInPage = regexp.MustCompile(`value="(http://outpost\.test/(?:welcome|reset)\?t=[^"]+)"`)

// issuedLink pulls the link the People page just showed.
func issuedLink(t *testing.T, page string) string {
	t.Helper()
	m := linkInPage.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no link on the page:\n%s", page)
	}
	return html.UnescapeString(m[1])
}

func TestPeople_InviteAndAccept(t *testing.T) {
	h := newHarness(t)
	f := h.recording()
	h.addUser(auth.User{Username: "root", Admin: true})
	admin := h.signedIn("root")

	resp := h.post(admin, portal+"/people", portal, url.Values{
		"action": {"invite"}, "display_name": {"Alex Smith"}, "email": {"alex@example.com"}, "groups": {"family, kids"},
	})
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("invite = %d\n%s", resp.StatusCode, page)
	}
	link := issuedLink(t, page)
	if !strings.Contains(page, "Hi Alex, I&#39;ve set you up") {
		t.Errorf("no message to send on the page:\n%s", page)
	}
	u, err := h.store.GetUser("alex.smith")
	if err != nil {
		t.Fatalf("the username wasn't made from the name: %v", err)
	}
	if u.Email != "alex@example.com" || strings.Join(u.Groups, ",") != "family,kids" || u.HasPassword {
		t.Errorf("invited user = %+v", u)
	}

	// The invitee opens the link: the token moves into a cookie and out of
	// the address.
	alex := h.client(false)
	resp = h.get(alex, link)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != welcomePath {
		t.Fatalf("open link = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("Referrer-Policy = %q", resp.Header.Get("Referrer-Policy"))
	}
	resp = h.get(alex, portal+welcomePath)
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Welcome, Alex Smith") || !strings.Contains(page, "alex.smith") {
		t.Fatalf("welcome page = %d\n%s", resp.StatusCode, page)
	}

	resp = h.post(alex, portal+welcomePath, portal, url.Values{"password": {pw}, "confirm": {"something else"}})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body(t, resp), "don&#39;t match") {
		t.Errorf("mismatched passwords = %d", resp.StatusCode)
	}
	resp = h.post(alex, portal+welcomePath, portal, url.Values{"password": {"short"}, "confirm": {"short"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("short password = %d", resp.StatusCode)
	}

	resp = h.post(alex, portal+welcomePath, portal, url.Values{"password": {pw}, "confirm": {pw}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("choose password = %d\n%s", resp.StatusCode, body(t, resp))
	}
	// Signed in: the catalog opens without the login.
	if resp := h.get(alex, portal+"/"); resp.StatusCode != http.StatusOK {
		t.Errorf("catalog after accepting = %d", resp.StatusCode)
	}
	if u, _ := h.store.GetUser("alex.smith"); u.LastLoginAt.IsZero() {
		t.Error("signing in by the invite left no last sign-in")
	}
	if _, err := h.store.Authenticate("alex.smith", pw); err != nil {
		t.Errorf("sign in with the chosen password: %v", err)
	}

	// The link is spent, in this browser and any other.
	other := h.client(false)
	h.get(other, link)
	resp = h.get(other, portal+welcomePath)
	if resp.StatusCode != http.StatusGone {
		t.Errorf("used link = %d; want 410", resp.StatusCode)
	}

	f.waitFor(t, EventPeople, "root made an invite link for alex.smith from")
	f.waitFor(t, EventLink, "alex.smith accepted their invite from")
}

// waitFor waits for an event of kind whose message contains want.
func (f *feed) waitFor(t *testing.T, kind, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		got := append([]activityEvent(nil), f.events...)
		f.mu.Unlock()
		for _, e := range got {
			if e.kind == kind && strings.Contains(e.message, want) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s event containing %q in %+v", kind, want, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A dead link doesn't slow that address's sign-ins.
func TestPeople_BadLinkDoesNotThrottleSignIn(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "jo"})
	c := h.client(false)
	h.get(c, portal+welcomePath+"?t=nonsense")
	if resp := h.get(c, portal+welcomePath); resp.StatusCode != http.StatusGone {
		t.Fatalf("bad link = %d", resp.StatusCode)
	}
	if resp := h.login(c, "jo", "", "/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("sign in after a bad link = %d", resp.StatusCode)
	}
}

// The page's script is served, as JavaScript, at the address the page asks
// for: an asset left out of the embed only shows in a browser otherwise.
func TestPeople_ScriptServed(t *testing.T) {
	h := newHarness(t)
	if !strings.Contains(peopleURL, "?v=") {
		t.Fatalf("peopleURL = %q; the script isn't embedded", peopleURL)
	}
	resp := h.get(h.client(false), portal+peopleURL)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("GET %s = %d, %q", peopleURL, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestPeople_LinkPageWithoutToken(t *testing.T) {
	h := newHarness(t)
	resp := h.get(h.client(false), portal+welcomePath)
	page := body(t, resp)
	if resp.StatusCode != http.StatusGone || !strings.Contains(page, "Ask whoever sent it") {
		t.Errorf("no link = %d\n%s", resp.StatusCode, page)
	}
}

func TestPeople_ResetPageRefusesInviteToken(t *testing.T) {
	h := newHarness(t)
	_, tok, _, err := InvitePerson(h.store, Invite{Username: "jo"}, "root")
	if err != nil {
		t.Fatal(err)
	}
	c := h.client(false)
	h.get(c, portal+resetPath+"?t="+tok)
	if resp := h.get(c, portal+resetPath); resp.StatusCode != http.StatusGone {
		t.Errorf("invite token on the reset page = %d; want 410", resp.StatusCode)
	}
	// It's still good where it belongs, once the backoff the wrong page
	// earned has passed.
	later := time.Now().Add(time.Minute)
	h.g.now = func() time.Time { return later }
	h.get(c, portal+welcomePath+"?t="+tok)
	if resp := h.get(c, portal+welcomePath); resp.StatusCode != http.StatusOK {
		t.Errorf("invite token on the welcome page = %d", resp.StatusCode)
	}
}

func TestPeople_ResetKeepsSecurityKey(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo"})
	if _, err := h.store.AddSecurityKey("jo", auth.SecurityKey{CredentialID: []byte("c"), PublicKey: []byte("p")}); err != nil {
		t.Fatal(err)
	}
	old := h.signedIn("jo")

	admin := h.signedIn("root")
	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"jo"}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d\n%s", resp.StatusCode, page)
	}
	link := issuedLink(t, page)
	if !strings.Contains(link, resetPath+"?t=") {
		t.Fatalf("reset link = %q", link)
	}

	c := h.client(false)
	h.get(c, link)
	resp = h.post(c, portal+resetPath, portal, url.Values{"password": {"a brand new password"}, "confirm": {"a brand new password"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login?changed=1" {
		t.Fatalf("reset with a key = %d to %q; want the sign-in page", resp.StatusCode, resp.Header.Get("Location"))
	}
	for _, ck := range resp.Cookies() {
		if ck.Name == h.g.cookieName && ck.Value != "" {
			t.Error("a reset started a session for someone with a security key")
		}
	}
	// The browser signed in before the reset is signed out.
	if resp := h.get(old, portal+"/"); resp.StatusCode != http.StatusFound {
		t.Errorf("old session after reset = %d; want a redirect to sign in", resp.StatusCode)
	}
	resp = h.get(c, portal+"/login?changed=1")
	if !strings.Contains(body(t, resp), "security key") {
		t.Error("the sign-in page didn't say a key is still needed")
	}
}

func TestPeople_AdminsOnly(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo"})
	jo := h.signedIn("jo")
	if resp := h.get(jo, portal+"/people"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin GET /people = %d", resp.StatusCode)
	}
	resp := h.post(jo, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"root"}})
	if resp.StatusCode != http.StatusForbidden || strings.Contains(body(t, resp), "/reset?t=") {
		t.Errorf("non-admin reset = %d", resp.StatusCode)
	}
	if resp := h.get(h.client(false), portal+"/people"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("signed out GET /people = %d; want a redirect to sign in", resp.StatusCode)
	}

	admin := h.signedIn("root")
	resp = h.post(admin, portal+"/people", "http://evil.test", url.Values{"action": {"reset"}, "username": {"jo"}})
	if resp.StatusCode != http.StatusForbidden || strings.Contains(body(t, resp), "/reset?t=") {
		t.Errorf("cross-site reset = %d", resp.StatusCode)
	}
}

func TestPeople_PageListsAndEdits(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo", DisplayName: "Jo"})
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "sam", DisplayName: "Sam"}, "root"); err != nil {
		t.Fatal(err)
	}
	admin := h.signedIn("root")
	page := body(t, h.get(admin, portal+"/people"))
	for _, want := range []string{"Sam", "Invited; the link works until", "New invite link", "Reset password", `href="/people" aria-current="page"`} {
		if !strings.Contains(page, want) {
			t.Errorf("People page lacks %q", want)
		}
	}

	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"edit"}, "username": {"jo"}, "display_name": {"Joanna"}, "email": {"jo@example.com"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit = %d\n%s", resp.StatusCode, body(t, resp))
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Joanna" || u.Email != "jo@example.com" {
		t.Errorf("after edit: %+v", u)
	}
	if page := body(t, h.get(admin, portal+resp.Header.Get("Location"))); !strings.Contains(page, "Saved Joanna&#39;s details.") {
		t.Error("no confirmation after an edit")
	}

	// A taken username is refused with the form kept.
	resp = h.post(admin, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Another Jo"}, "username": {"jo"}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "already here") || !strings.Contains(page, `value="Another Jo"`) {
		t.Errorf("taken username = %d\n%s", resp.StatusCode, page)
	}
	// A reset for someone with no password points at an invite.
	resp = h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"sam"}})
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "send an invite instead") {
		t.Errorf("reset without a password = %d\n%s", resp.StatusCode, page)
	}
}

func peopleAPI(h *harness, hdr http.Header, path, body string) *http.Response {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, portal+peopleAPIPath+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, vs := range hdr {
		req.Header[k] = vs
	}
	resp, err := h.client(false).Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestPeopleAPI(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo"})
	tok := bearer(h.pat("root"))

	// No link over the API: the token an assistant holds for the people MCP
	// server works here too.
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "sam"}, "root"); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetPassword("jo", "jo has a long password"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, body string }{
		{"/invite", `{"username":"pat","display_name":"Pat"}`},
		{"/invite", `{"username":"sam"}`},
		{"/reset", `{"username":"jo"}`},
	} {
		resp := peopleAPI(h, tok, c.path, c.body)
		if b := body(t, resp); resp.StatusCode != http.StatusForbidden || strings.Contains(b, "t=") {
			t.Errorf("%s = %d: %s; want 403 and no link", c.path, resp.StatusCode, b)
		}
	}
	if _, err := h.store.GetUser("pat"); err == nil {
		t.Error("an invite over the API added someone")
	}

	// edit changes only what it names.
	if err := h.store.SetProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	resp := peopleAPI(h, tok, "/edit", `{"username":"jo","display_name":"Joanna"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit = %d: %s", resp.StatusCode, body(t, resp))
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Joanna" || u.Email != "jo@example.com" {
		t.Errorf("after edit: %+v", u)
	}

	for _, c := range []struct{ path, body string }{
		{"/edit", `{"username":"jo"}`},
		{"/edit", `{"username":"jo","admin":true}`},
		{"/edit", `{"username":"jo","is_admin":true}`},
		{"/edit", `not json`},
	} {
		if resp := peopleAPI(h, tok, c.path, c.body); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s %s = %d; want 400", c.path, c.body, resp.StatusCode)
		}
	}
	if resp := peopleAPI(h, tok, "/edit", `{"username":"nobody","display_name":"N"}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("edit for nobody = %d; want 404", resp.StatusCode)
	}

	resp = h.send(http.MethodGet, portal+peopleAPIPath, tok)
	var list struct {
		People []personJSON `json:"people"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || len(list.People) != 3 {
		t.Errorf("list = %d, %v, %+v", resp.StatusCode, err, list)
	}
	if strings.Contains(body(t, h.send(http.MethodGet, portal+peopleAPIPath, tok)), "t=") {
		t.Error("the list carries a link")
	}
}

func TestPeopleAPI_Refusals(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo"})

	// A session works for reading, not for changing anything.
	admin := h.signedIn("root")
	if resp := h.get(admin, portal+peopleAPIPath); resp.StatusCode != http.StatusOK {
		t.Errorf("GET with a session = %d", resp.StatusCode)
	}
	resp := h.sendJSON(admin, http.MethodPost, portal+peopleAPIPath+"/edit", portal, "application/json", `{"username":"jo"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST with a session = %d; want 401", resp.StatusCode)
	}

	scoped := bearer(h.pat("root", "yarr"))
	if resp := peopleAPI(h, scoped, "/edit", `{"username":"jo","display_name":"X"}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("scoped token = %d; want 403", resp.StatusCode)
	}
	if resp := peopleAPI(h, bearer(h.pat("jo")), "/edit", `{"username":"root","display_name":"X"}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin token = %d; want 403", resp.StatusCode)
	}
	if resp := peopleAPI(h, nil, "/edit", `{"username":"jo","display_name":"X"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no credential = %d; want 401", resp.StatusCode)
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName == "X" {
		t.Error("a refused call changed someone")
	}
}

// peopleMCP posts one JSON-RPC message to the people MCP server.
func peopleMCP(h *harness, hdr http.Header, msg string) *http.Response {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, portal+peopleMCPPath, strings.NewReader(msg))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, vs := range hdr {
		req.Header[k] = vs
	}
	resp, err := h.client(false).Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestPeopleMCP(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	tok := bearer(h.pat("root"))

	r := decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
	if r.Error != nil || r.Result.ServerInfo.Name != "outpost-people" {
		t.Errorf("initialize = %+v", r)
	}
	r = decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	var names []string
	for _, tl := range r.Result.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "list_people,add_person,rename_person" {
		t.Errorf("tools = %v", names)
	}

	r = decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"add_person","arguments":{"display_name":"Jo Bloggs","groups":["family"]}}}`))
	if r.Error != nil || r.Result.IsError || len(r.Result.Content) != 1 {
		t.Fatalf("add_person = %+v", r)
	}
	text := r.Result.Content[0].Text
	if strings.Contains(text, "t=") || strings.Contains(string(r.Result.StructuredContent), "t=") {
		t.Errorf("add_person handed out a link: %s", text)
	}
	u, err := h.store.GetUser("jo.bloggs")
	if err != nil {
		t.Fatal(err)
	}
	if u.HasPassword || !u.InviteExpiresAt.IsZero() || u.Admin {
		t.Errorf("added = %+v; want no password, no link, not an admin", u)
	}

	// What a model isn't given is refused, not ignored.
	for _, args := range []string{
		`{"display_name":"Eve","admin":true}`,
		`{"display_name":"Eve","password":"x"}`,
	} {
		r := decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"add_person","arguments":`+args+`}}`))
		if r.Error == nil {
			t.Errorf("add_person %s accepted", args)
		}
	}
	if _, err := h.store.GetUser("eve"); err == nil {
		t.Error("a refused add_person added someone")
	}
	r = decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"rename_person","arguments":{"username":"jo.bloggs","email":"evil@example.com","display_name":"x"}}}`))
	if r.Error == nil {
		t.Error("rename_person took an email")
	}
	r = decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"rename_person","arguments":{"username":"jo.bloggs","display_name":"Jo B"}}}`))
	if r.Error != nil || r.Result.IsError {
		t.Errorf("rename_person = %+v", r)
	}
	if u, _ := h.store.GetUser("jo.bloggs"); u.DisplayName != "Jo B" {
		t.Errorf("after rename: %+v", u)
	}

	r = decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_people"}}`))
	if r.Error != nil || !strings.Contains(r.Result.Content[0].Text, "Jo B (jo.bloggs): not set up, groups family") {
		t.Errorf("list_people = %+v", r)
	}
}

func TestPeopleMCP_Refusals(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo"})
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if resp := peopleMCP(h, bearer(h.pat("root", "yarr")), list); resp.StatusCode != http.StatusForbidden {
		t.Errorf("scoped token = %d; want 403", resp.StatusCode)
	}
	if resp := peopleMCP(h, bearer(h.pat("jo")), list); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin token = %d; want 403", resp.StatusCode)
	}
	// A session cookie is no way in: a cross-site form could carry one.
	admin := h.signedIn("root")
	if resp := h.sendJSON(admin, http.MethodPost, portal+peopleMCPPath, portal, "application/json", list); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("session = %d; want 401", resp.StatusCode)
	}
	hdr := bearer(h.pat("root"))
	hdr.Set("Origin", "http://evil.test")
	if resp := peopleMCP(h, hdr, list); resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Origin = %d; want 403", resp.StatusCode)
	}
}

// Opening a link page with no link in the browser ends the attempt it took,
// so the address isn't left "in flight" and refused every link after.
func TestPeople_LinkPageWithoutTokenDoesNotThrottle(t *testing.T) {
	h := newHarness(t)
	_, tok, _, err := InvitePerson(h.store, Invite{Username: "jo"}, "root")
	if err != nil {
		t.Fatal(err)
	}
	c := h.client(false)
	h.get(c, portal+welcomePath)
	h.get(c, portal+welcomePath+"?t="+tok)
	if resp := h.get(c, portal+welcomePath); resp.StatusCode != http.StatusOK {
		t.Errorf("a good link after an empty visit = %d; want 200", resp.StatusCode)
	}
}

// An invite can't hand a new person an email someone already has, the same
// refusal an edit gets.
func TestInvitePerson_RefusesTakenEmail(t *testing.T) {
	h := newHarness(t)
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "jo", Email: "jo@example.com"}, "root"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "eve", Email: " JO@example.com "}, "root"); err == nil {
		t.Error("a second person was given jo's email")
	}
	if _, err := h.store.GetUser("eve"); err == nil {
		t.Error("the refused invite added someone")
	}
}

// An email given to add_person would match a tailnet login of that address
// (UserForTailnetLogin), letting it through a node's tcp forwards with no
// invite: an assistant steered by text it read could hand an account out.
func TestPeopleMCP_AddPersonTakesNoEmail(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	tok := bearer(h.pat("root"))

	r := decodeRPC(t, peopleMCP(h, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_person","arguments":{"display_name":"Eve","groups":["family"],"email":"eve@example.com"}}}`))
	if r.Error == nil {
		t.Errorf("add_person took an email: %+v", r)
	}
	if _, err := h.store.GetUser("eve"); err == nil {
		t.Error("a refused add_person added someone")
	}
	if u, err := h.store.UserForTailnetLogin("eve@example.com"); err == nil {
		t.Errorf("tailnet login eve@example.com is %s's", u.Username)
	}

	for _, tl := range peopleMCPTools() {
		if tl["name"] != "add_person" {
			continue
		}
		props := tl["inputSchema"].(map[string]any)["properties"].(map[string]any)
		if _, ok := props["email"]; ok {
			t.Error("add_person's schema still offers email")
		}
	}
}

// The admin's own row hides its reset link, but only on the page: a reset
// they ask for themselves is made exactly as before.
func TestPeople_SelfResetIsPresentationOnly(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	admin := h.signedIn("root")
	page := body(t, h.get(admin, portal+"/people"))
	if strings.Contains(page, `name="person-root"><summary class="pill"><span>Reset password`) {
		t.Error("the admin's own row offers a reset link")
	}
	if !strings.Contains(page, `href="/account"`) {
		t.Error("the admin's own row doesn't point at their account page")
	}
	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"root"}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(issuedLink(t, page), resetPath+"?t=") {
		t.Errorf("self reset = %d\n%s", resp.StatusCode, page)
	}
}

// The welcome page's "Show password" stays hidden without script, and the
// script puts the fields back to passwords before the form goes, so a
// revealed password isn't filed in the browser's form history.
func TestPeople_RevealedPasswordLeavesAsPassword(t *testing.T) {
	h := newHarness(t)
	_, tok, _, err := InvitePerson(h.store, Invite{Username: "jo"}, "root")
	if err != nil {
		t.Fatal(err)
	}
	c := h.client(false)
	h.get(c, portal+welcomePath+"?t="+tok)
	page := body(t, h.get(c, portal+welcomePath))
	if !strings.Contains(page, `data-reveal hidden>`) || !strings.Contains(page, `src="`+html.EscapeString(peopleURL)+`"`) {
		t.Fatalf("welcome page lacks the hidden reveal or its script:\n%s", page)
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, " style=") {
		t.Error("welcome page has inline script or style, which its CSP refuses")
	}
	js := body(t, h.get(c, portal+peopleURL))
	if !strings.Contains(js, `form.addEventListener("submit"`) || !strings.Contains(js, "show(false)") {
		t.Error("people.js doesn't turn revealed fields back into passwords on submit")
	}
}

// A username that can't be one is refused in words, at the username field,
// and an edit's confirmation lands in the edited row, where the page scrolls.
func TestPeople_ErrorsAndNoticesWhereTheyBelong(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo", DisplayName: "Jo"})
	admin := h.signedIn("root")

	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Bad"}, "username": {"bad user!"}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "A username is up to 32") || strings.Contains(page, "invalid username") {
		t.Errorf("bad username = %d\n%s", resp.StatusCode, page)
	}
	if !strings.Contains(page, `aria-describedby="inv-user-hint invite-error" aria-invalid="true"`) {
		t.Error("the username error isn't tied to the username field")
	}
	if _, err := h.store.GetUser("bad user!"); err == nil {
		t.Error("a bad username was added")
	}

	resp = h.post(admin, portal+"/people", portal, url.Values{"action": {"edit"}, "username": {"jo"}, "display_name": {"Joanna"}})
	page = body(t, h.get(admin, portal+resp.Header.Get("Location")))
	row := page[strings.Index(page, `<li id="p-jo">`):]
	row = row[:strings.Index(row, "</li>")]
	if !strings.Contains(row, "Saved Joanna&#39;s details.") {
		t.Errorf("the edit's notice isn't in jo's row:\n%s", row)
	}
	if n := strings.Count(page, "Saved Joanna&#39;s details."); n != 1 {
		t.Errorf("the edit's notice is shown %d times; want once, in the row", n)
	}
}
