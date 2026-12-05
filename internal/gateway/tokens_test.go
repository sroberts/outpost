package gateway

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

var secretRE = regexp.MustCompile(`opat_[A-Za-z0-9_-]+`)

// A signed-in user makes a token from the account page: their password is
// asked for again, the secret is shown once on a page that isn't cached or
// redirected to, and the token works on the app it was scoped to (#105).
func TestAccountTokens_Create(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	h.g.now = func() time.Time { return now }
	h.addUser(auth.User{Username: "alice"})
	c := h.client(true)
	h.login(c, "alice", "", "/")

	page := body(t, h.get(c, portal+"/account"))
	for _, want := range []string{"Access tokens", "You have no access tokens", `value="yarr"`} {
		if !strings.Contains(page, want) {
			t.Errorf("account page lacks %q", want)
		}
	}

	form := url.Values{"action": {"token-create"}, "name": {"script"}, "app": {"yarr"}, "expires": {"30d"}, "current": {"wrong"}}
	resp := h.post(c, portal+"/account", portal, form)
	if b := body(t, resp); resp.StatusCode != http.StatusUnauthorized || secretRE.MatchString(b) {
		t.Fatalf("wrong password = %d, secret shown %v", resp.StatusCode, secretRE.MatchString(b))
	}
	for _, bad := range []url.Values{
		{"action": {"token-create"}, "name": {""}, "expires": {"30d"}, "current": {pw}},
		{"action": {"token-create"}, "name": {"x"}, "app": {"nosuch"}, "expires": {"30d"}, "current": {pw}},
		{"action": {"token-create"}, "name": {"x"}, "expires": {"5y"}, "current": {pw}},
	} {
		if resp := h.post(c, portal+"/account", portal, bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%v = %d; want 400", bad, resp.StatusCode)
		}
	}
	if list, _ := h.store.ListAccessTokens("alice"); len(list) != 0 {
		t.Fatalf("refused forms made %d tokens", len(list))
	}

	form.Set("current", pw)
	now = now.Add(time.Minute) // past the wait the wrong password started
	resp = h.post(c, portal+"/account", portal, form)
	b := body(t, resp)
	secret := secretRE.FindString(b)
	if resp.StatusCode != http.StatusOK || secret == "" || resp.Request.URL.Path != "/account" {
		t.Fatalf("create = %d at %s, secret %q:\n%s", resp.StatusCode, resp.Request.URL, secret, b)
	}
	// The way on must load a page: this one is the answer to a POST to
	// /account, so a link that changed only the #fragment would leave the
	// secret on screen.
	if !strings.Contains(b, `href="/account?token=saved#tokens"`) {
		t.Error("the secret's page doesn't link on with a real navigation")
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("the secret's page has Cache-Control %q", cc)
	}
	list, err := h.store.ListAccessTokens("alice")
	if err != nil || len(list) != 1 || list[0].Name != "script" || len(list[0].Apps) != 1 || list[0].Apps[0] != "yarr" {
		t.Fatalf("tokens = %+v, %v", list, err)
	}
	if want := time.Now().Add(30 * 24 * time.Hour); list[0].ExpiresAt.Sub(want).Abs() > time.Minute {
		t.Errorf("expires %v; want about %v", list[0].ExpiresAt, want)
	}

	// The token works, and its use is listed with where it came from.
	if resp := h.get(h.client(false), yarr+"/x", "Authorization", "Bearer "+secret); resp.StatusCode != http.StatusOK {
		t.Errorf("the new token on yarr = %d", resp.StatusCode)
	}
	page = body(t, h.get(c, portal+"/account"))
	if strings.Contains(page, secret) {
		t.Error("the account page shows the secret again")
	}
	if !strings.Contains(page, "script") || !strings.Contains(page, "Used in the last hour from 127.0.0.1") {
		t.Errorf("account page doesn't list the token's use:\n%s", page)
	}
}

// Revoking takes only the user's own tokens, whatever IDs the form names.
func TestAccountTokens_RevokeOnlyOwn(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	_, bobs, err := h.store.CreateAccessToken("bob", "bob's", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, a1, _ := h.store.CreateAccessToken("alice", "one", nil, 0)
	_, a2, _ := h.store.CreateAccessToken("alice", "two", nil, 0)
	c := h.client(true)
	h.login(c, "alice", "", "/")

	id := func(t auth.AccessToken) string { return strconv.FormatInt(t.ID, 10) }
	resp := h.post(c, portal+"/account", portal, url.Values{"action": {"token-revoke"}, "id": {id(bobs), id(a1), id(a2)}})
	if b := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(b, "2 tokens revoked") {
		t.Errorf("revoke = %d:\n%s", resp.StatusCode, b)
	}
	if list, _ := h.store.ListAccessTokens("alice"); len(list) != 0 {
		t.Errorf("alice still has %d tokens", len(list))
	}
	if list, _ := h.store.ListAccessTokens("bob"); len(list) != 1 {
		t.Error("alice's form revoked bob's token")
	}
	// No Origin, no revoking.
	resp = h.post(c, portal+"/account", "", url.Values{"action": {"token-revoke"}, "id": {id(bobs)}})
	if resp.StatusCode == http.StatusOK {
		t.Errorf("a cross-origin revoke = %d", resp.StatusCode)
	}
}

// Rotating asks for the password, shows the new secret once, and leaves the
// old token working for the grace period only.
func TestAccountTokens_Rotate(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	h.g.now = func() time.Time { return now }
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	oldSecret, old, err := h.store.CreateAccessToken("alice", "laptop", []string{"yarr"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, bobs, _ := h.store.CreateAccessToken("bob", "bob's", nil, 0)
	c := h.client(true)
	h.login(c, "alice", "", "/")

	rotate := url.Values{"action": {"token-rotate"}, "id": {strconv.FormatInt(old.ID, 10)}, "current": {"wrong"}}
	if resp := h.post(c, portal+"/account", portal, rotate); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("rotate with a wrong password = %d", resp.StatusCode)
	}
	rotate.Set("current", pw)
	now = now.Add(time.Minute) // past the wait the wrong password started
	resp := h.post(c, portal+"/account", portal, rotate)
	b := body(t, resp)
	secret := secretRE.FindString(b)
	if resp.StatusCode != http.StatusOK || secret == "" || secret == oldSecret || !strings.Contains(b, "replaces works until") {
		t.Fatalf("rotate = %d, secret %q:\n%s", resp.StatusCode, secret, b)
	}
	got, _, err := h.store.LookupAccessToken(oldSecret)
	if err != nil || got.ExpiresAt.Sub(time.Now().Add(tokenGrace)).Abs() > time.Minute {
		t.Errorf("old token after rotating: expires %v, %v; want in %s", got.ExpiresAt, err, tokenGrace)
	}
	if nt, _, err := h.store.LookupAccessToken(secret); err != nil || nt.Name != "laptop" || len(nt.Apps) != 1 || !nt.ExpiresAt.IsZero() {
		t.Errorf("new token = %+v, %v", nt, err)
	}

	rotate.Set("id", strconv.FormatInt(bobs.ID, 10))
	if resp := h.post(c, portal+"/account", portal, rotate); resp.StatusCode != http.StatusNotFound {
		t.Errorf("rotating bob's token = %d; want 404", resp.StatusCode)
	}
	if list, _ := h.store.ListAccessTokens("bob"); len(list) != 1 || !list[0].ExpiresAt.IsZero() {
		t.Errorf("bob's tokens after alice's try: %+v", list)
	}
}

// An admin sees everyone's tokens, filtered by user and app, and can revoke
// any; nobody else can open the page.
func TestTokensAdminPage(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	_, aliceYarr, _ := h.store.CreateAccessToken("alice", "alice-yarr", []string{"yarr"}, 0)
	_, _, _ = h.store.CreateAccessToken("alice", "alice-wiki", []string{"wiki"}, 0)
	_, _, _ = h.store.CreateAccessToken("bob", "bob-all", nil, 0)

	alice := h.client(true)
	h.login(alice, "alice", "", "/")
	resp := h.get(alice, portal+tokensPath)
	if b := body(t, resp); resp.StatusCode == http.StatusOK && strings.Contains(b, "bob-all") {
		t.Fatal("a non-admin sees everyone's tokens")
	}
	resp = h.post(alice, portal+tokensPath, portal, url.Values{"id": {strconv.FormatInt(aliceYarr.ID, 10)}})
	_ = body(t, resp)
	if list, _ := h.store.ListAccessTokens("alice"); len(list) != 2 {
		t.Fatal("a non-admin revoked through the admin page")
	}

	root := h.client(true)
	h.login(root, "root", "", "/")
	all := body(t, h.get(root, portal+tokensPath))
	for _, want := range []string{"alice-yarr", "alice-wiki", "bob-all", `href="/tokens"`} {
		if !strings.Contains(all, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}
	// An app filter keeps tokens for every app, which reach it too.
	yarrOnly := body(t, h.get(root, portal+tokensPath+"?app=yarr"))
	if !strings.Contains(yarrOnly, "alice-yarr") || !strings.Contains(yarrOnly, "bob-all") || strings.Contains(yarrOnly, "alice-wiki") {
		t.Errorf("?app=yarr shows the wrong tokens:\n%s", yarrOnly)
	}
	bobOnly := body(t, h.get(root, portal+tokensPath+"?user=bob"))
	if strings.Contains(bobOnly, "alice-") || !strings.Contains(bobOnly, "bob-all") {
		t.Errorf("?user=bob shows the wrong tokens")
	}

	resp = h.post(root, portal+tokensPath, portal, url.Values{"id": {strconv.FormatInt(aliceYarr.ID, 10)}, "user": {"alice"}})
	if b := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(b, "1 token revoked") || strings.Contains(b, "alice-yarr") {
		t.Errorf("admin revoke = %d:\n%s", resp.StatusCode, b)
	}
	if list, _ := h.store.ListAccessTokens("alice"); len(list) != 1 {
		t.Errorf("alice has %d tokens after the admin revoked one", len(list))
	}
}

// The scope is chosen outright: every app, or only the ones ticked, and a
// form that says both, or "only" with none, is refused rather than guessed.
func TestAccountTokens_ScopeChoice(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.client(true)
	h.login(c, "alice", "", "/")
	make := func(scope string, apps ...string) *http.Response {
		f := url.Values{"action": {"token-create"}, "name": {"t-" + scope}, "expires": {"7d"}, "current": {pw}, "scope": {scope}, "app": apps}
		return h.post(c, portal+"/account", portal, f)
	}
	if resp := make("all", "yarr"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("every app with yarr ticked = %d; want 400", resp.StatusCode)
	}
	if resp := make("some"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("only these with none ticked = %d; want 400", resp.StatusCode)
	}
	if list, _ := h.store.ListAccessTokens("alice"); len(list) != 0 {
		t.Fatalf("refused forms made %d tokens", len(list))
	}
	if b := body(t, make("all")); !strings.Contains(b, "every app you can open") {
		t.Errorf("an every-app token's page doesn't say so:\n%s", b)
	}
	if b := body(t, make("some", "yarr")); !strings.Contains(b, "only yarr") {
		t.Errorf("a yarr-only token's page doesn't say so:\n%s", b)
	}
	list, _ := h.store.ListAccessTokens("alice")
	if len(list) != 2 || len(list[0].Apps) != 0 || len(list[1].Apps) != 1 {
		t.Fatalf("tokens = %+v", list)
	}
	page := body(t, h.get(c, portal+"/account"))
	if !strings.Contains(page, "Every app you can open") || !strings.Contains(page, "Only yarr") {
		t.Errorf("the list doesn't word the two scopes")
	}
}

// A token a rotation replaced shows when it stops, offers no Rotate, and
// can't be rotated by a form that asks anyway.
func TestAccountTokens_ReplacedTokenIsNotRotatedAgain(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	_, old, err := h.store.CreateAccessToken("alice", "laptop", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.store.RotateAccessToken("alice", old.ID, tokenGrace); err != nil {
		t.Fatal(err)
	}
	c := h.client(true)
	h.login(c, "alice", "", "/")
	page := body(t, h.get(c, portal+"/account"))
	if !strings.Contains(page, "replaced; works until") {
		t.Error("the replaced token doesn't say when it stops")
	}
	oldForm := `value="token-rotate">` + "\n" + `<input type="hidden" name="id" value="` + strconv.FormatInt(old.ID, 10) + `"`
	if strings.Contains(page, oldForm) {
		t.Error("the replaced token still offers Rotate")
	}
	resp := h.post(c, portal+"/account", portal, url.Values{"action": {"token-rotate"}, "id": {strconv.FormatInt(old.ID, 10)}, "current": {pw}})
	if b := body(t, resp); resp.StatusCode != http.StatusConflict || secretRE.MatchString(b) {
		t.Errorf("rotating a replaced token = %d, secret shown %v", resp.StatusCode, secretRE.MatchString(b))
	}
	if list, _ := h.store.ListAccessTokens("alice"); len(list) != 2 {
		t.Errorf("%d tokens after the refused rotate; want 2", len(list))
	}
}
