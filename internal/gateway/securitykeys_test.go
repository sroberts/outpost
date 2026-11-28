package gateway

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
)

func init() {
	// Real hashing, at a cost that keeps the suite quick.
	auth.RecoveryParams = auth.Params{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
}

func (h *harness) newKey() *softKey { return newSoftKey(h.t, portal, "outpost.test") }

var (
	optionsAttr = regexp.MustCompile(`data-options="([^"]*)"`)
	codeItem    = regexp.MustCompile(`<li><code>([a-z2-9]{5}-[a-z2-9]{5})</code></li>`)
)

// signedIn is a client with a portal session for user.
func (h *harness) signedIn(user string) *http.Client {
	h.t.Helper()
	c := h.client(false)
	if resp := h.login(c, user, "", "/"); resp.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("sign in as %s = %d\n%s", user, resp.StatusCode, body(h.t, resp))
	}
	return c
}

// enrol adds k to the signed-in user's account the way the account page does:
// the password and name to keysBegin, then the key's answer to /account.
func (h *harness) enrol(c *http.Client, k *softKey, name string) *http.Response {
	h.t.Helper()
	resp := h.post(c, portal+keysBeginPath, portal, url.Values{"name": {name}, "current": {pw}})
	opts := body(h.t, resp)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("begin adding a key = %d: %s", resp.StatusCode, opts)
	}
	return h.post(c, portal+"/account", portal, url.Values{"action": {"key-add"}, "name": {name}, "credential": {k.create(opts)}})
}

// keyPage opens the sign-in's second step and returns the challenge it holds.
func (h *harness) keyPage(c *http.Client) string {
	h.t.Helper()
	resp := h.get(c, portal+keyLoginPath)
	b := body(h.t, resp)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("key page = %d\n%s", resp.StatusCode, b)
	}
	m := optionsAttr.FindStringSubmatch(b)
	if m == nil {
		h.t.Fatalf("no challenge on the key page:\n%s", b)
	}
	return html.UnescapeString(m[1])
}

func (h *harness) answer(c *http.Client, assertion string) *http.Response {
	h.t.Helper()
	return h.post(c, portal+keyLoginPath, portal, url.Values{"action": {"key"}, "assertion": {assertion}})
}

// passwordStep signs in with the password and checks the key is asked for.
func (h *harness) passwordStep(c *http.Client, user, app string) {
	h.t.Helper()
	resp := h.login(c, user, app, "/")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != keyLoginPath {
		h.t.Fatalf("password with a key enrolled = %d to %q; want 303 to %s", resp.StatusCode, resp.Header.Get("Location"), keyLoginPath)
	}
}

func hasSession(h *harness, c *http.Client) bool {
	resp := h.get(c, portal+"/")
	return resp.StatusCode == http.StatusOK
}

func TestSecurityKeys_EnrolThenSignIn(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	f := h.recording()
	k := h.newKey()

	c := h.signedIn("alice")
	resp := h.enrol(c, k, "YubiKey 5C")
	b := body(t, resp)
	codes := codeItem.FindAllStringSubmatch(b, -1)
	if resp.StatusCode != http.StatusOK || len(codes) != auth.RecoveryCodeCount || !strings.Contains(b, "Save your recovery codes") {
		t.Fatalf("first key = %d with %d codes\n%s", resp.StatusCode, len(codes), b)
	}
	u, _ := h.store.GetUser("alice")
	if u.SecurityKeys != 1 {
		t.Fatalf("alice has %d keys", u.SecurityKeys)
	}
	if b := body(t, h.get(c, portal+"/account")); !strings.Contains(b, "YubiKey 5C") || !strings.Contains(b, "10 of 10 recovery codes left") {
		t.Errorf("account page doesn't list the key:\n%s", b)
	}

	// The password alone is no longer a sign-in.
	c2 := h.client(false)
	h.passwordStep(c2, "alice", "")
	if hasSession(h, c2) {
		t.Fatal("a session exists before the key answered")
	}
	resp = h.answer(c2, k.get(h.keyPage(c2)))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("key answer = %d to %q\n%s", resp.StatusCode, resp.Header.Get("Location"), body(t, resp))
	}
	if !hasSession(h, c2) {
		t.Fatal("no session after the key answered")
	}
	keys, _ := h.store.SecurityKeys("alice")
	if keys[0].SignCount != 1 || keys[0].LastUsedAt.IsZero() {
		t.Errorf("key after use = %+v; want its counter and last use saved", keys[0])
	}
	// The half-finished sign-in is over: its cookie can't start another.
	if resp := h.get(c2, portal+keyLoginPath); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("key page after signing in = %d", resp.StatusCode)
	}

	got := f.wait(t, 3)
	if got[0].kind != EventSignIn || got[1].kind != EventKeyAdd || !strings.Contains(got[1].message, `"YubiKey 5C"`) {
		t.Errorf("feed = %+v", got)
	}
	if got[2].kind != EventSignIn || got[2].message != `alice signed in with security key "YubiKey 5C" from 127.0.0.1` {
		t.Errorf("key sign-in recorded as %+v", got[2])
	}
}

// The second step's cookie is short-lived, host-only, Strict and out of
// script's reach, and no session cookie is set until the key answers.
func TestSecurityKeys_PendingCookie(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.enrol(h.signedIn("alice"), h.newKey(), "key")

	resp := h.login(h.client(false), "alice", "", "/")
	var pending *http.Cookie
	for _, c := range resp.Cookies() {
		switch c.Name {
		case "outpost":
			t.Errorf("a session cookie was set by the password alone: %v", c)
		case "outpost-2fa":
			pending = c
		}
	}
	if pending == nil || !pending.HttpOnly || pending.SameSite != http.SameSiteStrictMode || pending.MaxAge != 300 || pending.Domain != "" || pending.Path != "/" {
		t.Fatalf("pending cookie = %+v", pending)
	}
}

func TestSecurityKeys_SignInContinuesToApp(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "yarr")
	resp := h.answer(c, k.get(h.keyPage(c)))
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, yarr+"/.outpost/callback?") {
		t.Fatalf("after the key = %d to %q", resp.StatusCode, loc)
	}
	// Follow the handshake the rest of the way.
	follow := h.client(true)
	follow.Jar = c.Jar
	saw := backendSaw(t, h.get(follow, resp.Header.Get("Location")))
	if saw.Header.Get("X-Outpost-User") != "alice" {
		t.Errorf("app saw %q", saw.Header.Get("X-Outpost-User"))
	}
}

func TestSecurityKeys_WrongKeyIsRefused(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	f := h.recording()
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")
	bobs := h.newKey()
	h.enrol(h.signedIn("bob"), bobs, "bob's key")

	// Not enrolled anywhere; then bob's, which is real but not alice's; then
	// one claiming alice's credential with another private key.
	impostor := h.newKey()
	impostor.credID = k.credID
	for name, key := range map[string]*softKey{"stranger": h.newKey(), "bob's": bobs, "impostor": impostor} {
		c := h.client(false)
		h.passwordStep(c, "alice", "")
		resp := h.answer(c, key.get(h.keyPage(c)))
		if b := body(t, resp); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(b, "That key didn&#39;t work") {
			t.Errorf("%s key = %d\n%s", name, resp.StatusCode, b)
		}
		if hasSession(h, c) {
			t.Errorf("%s key got a session", name)
		}
		now = now.Add(time.Minute) // past the throttle
	}
	// The first failure is recorded at once; repeats are counted for later.
	var fails int
	for _, ev := range f.wait(t, 5) {
		if ev.kind == EventKeyFail {
			fails++
		}
	}
	if fails == 0 {
		t.Error("no failed key check in the feed")
	}
}

// An answer is good for the challenge it was given, once.
func TestSecurityKeys_ChallengesAreSingleUse(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "")
	stale := h.keyPage(c)
	h.keyPage(c) // a reload hands out a new challenge, and the first is gone
	if resp := h.answer(c, k.get(stale)); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("answer to a replaced challenge = %d", resp.StatusCode)
	}
	now = now.Add(time.Minute)

	// A good answer, replayed into a later sign-in, is refused there.
	c = h.client(false)
	h.passwordStep(c, "alice", "")
	good := k.get(h.keyPage(c))
	if resp := h.answer(c, good); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("good answer = %d", resp.StatusCode)
	}
	c2 := h.client(false)
	h.passwordStep(c2, "alice", "")
	h.keyPage(c2)
	if resp := h.answer(c2, good); resp.StatusCode != http.StatusUnauthorized || hasSession(h, c2) {
		t.Errorf("replayed answer = %d", resp.StatusCode)
	}
	now = now.Add(time.Minute)
	// And posting it with no page asked for since is no better.
	if resp := h.answer(c2, good); resp.StatusCode != http.StatusUnauthorized || hasSession(h, c2) {
		t.Errorf("answer with no challenge out = %d", resp.StatusCode)
	}
}

func TestSecurityKeys_PendingSignInExpires(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "")
	opts := h.keyPage(c)
	now = now.Add(secondFactorTTL + time.Second)
	resp := h.answer(c, k.get(opts))
	if b := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(b, "took too long") {
		t.Errorf("answer after the wait = %d\n%s", resp.StatusCode, b)
	}
	if hasSession(h, c) {
		t.Error("an expired sign-in got a session")
	}
	if resp := h.get(c, portal+keyLoginPath); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("key page after the wait = %d", resp.StatusCode)
	}
}

// A counter that doesn't move forward is a key that may have been copied.
func TestSecurityKeys_CounterGoingBackIsRefused(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	f := h.recording()
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	k.counter = 41
	c := h.client(false)
	h.passwordStep(c, "alice", "")
	if resp := h.answer(c, k.get(h.keyPage(c))); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("first use = %d", resp.StatusCode)
	}
	now = now.Add(time.Minute)

	k.counter = 10 // a copy that has signed less often
	c = h.client(false)
	h.passwordStep(c, "alice", "")
	resp := h.answer(c, k.get(h.keyPage(c)))
	if b := body(t, resp); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(b, "check failed") {
		t.Errorf("counter gone back = %d\n%s", resp.StatusCode, b)
	}
	if hasSession(h, c) {
		t.Error("a key with a counter gone back got a session")
	}
	keys, _ := h.store.SecurityKeys("alice")
	if keys[0].SignCount != 42 {
		t.Errorf("stored counter = %d; want it left at 42", keys[0].SignCount)
	}
	found := false
	for _, ev := range f.wait(t, 4) {
		if ev.kind == EventKeyFail && strings.Contains(ev.message, "signature counter went backwards") {
			found = true
		}
	}
	if !found {
		t.Error("the feed doesn't say the counter went backwards")
	}
}

func TestSecurityKeys_RecoveryCode(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	f := h.recording()
	codes := codeItem.FindAllStringSubmatch(body(t, h.enrol(h.signedIn("alice"), h.newKey(), "key")), -1)
	if len(codes) != auth.RecoveryCodeCount {
		t.Fatalf("got %d codes", len(codes))
	}
	code := codes[3][1]

	useCode := func(code string) (*http.Client, *http.Response) {
		c := h.client(false)
		h.passwordStep(c, "alice", "")
		h.keyPage(c)
		return c, h.post(c, portal+keyLoginPath, portal, url.Values{"action": {"recovery"}, "code": {code}})
	}
	// Typed in capitals, with a space for the hyphen: still the code.
	c, resp := useCode(strings.ToUpper(strings.Replace(code, "-", " ", 1)))
	if resp.StatusCode != http.StatusSeeOther || !hasSession(h, c) {
		t.Fatalf("recovery code = %d\n%s", resp.StatusCode, body(t, resp))
	}
	if n, _ := h.store.RecoveryCodesLeft("alice"); n != auth.RecoveryCodeCount-1 {
		t.Errorf("%d codes left", n)
	}
	now = now.Add(time.Minute)
	c, resp = useCode(code)
	if b := body(t, resp); resp.StatusCode != http.StatusUnauthorized || hasSession(h, c) || !strings.Contains(b, "recovery code isn&#39;t right") || !strings.Contains(b, `class="confirm key-fallback" open`) {
		t.Errorf("a used code = %d\n%s", resp.StatusCode, b)
	}
	var used bool
	for _, ev := range f.wait(t, 5) {
		if ev.kind == EventRecovery && strings.Contains(ev.message, "9 codes left") {
			used = true
		}
	}
	if !used {
		t.Error("the feed doesn't say a code was used and how many are left")
	}
}

// Failures at the key step count against the sign-in throttle.
func TestSecurityKeys_KeyStepIsThrottled(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "")
	if resp := h.answer(c, h.newKey().get(h.keyPage(c))); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key = %d", resp.StatusCode)
	}
	if resp := h.answer(c, k.get(h.keyPage(c))); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("right key straight after = %d; want 429", resp.StatusCode)
	}
	// So are recovery codes, which share it.
	if resp := h.post(c, portal+keyLoginPath, portal, url.Values{"action": {"recovery"}, "code": {"aaaaa-aaaaa"}}); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("recovery code straight after = %d; want 429", resp.StatusCode)
	}
	now = now.Add(2 * time.Second)
	if resp := h.answer(c, k.get(h.keyPage(c))); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("after the backoff = %d", resp.StatusCode)
	}
}

func TestSecurityKeys_KeyStepChecksOrigin(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")
	c := h.client(false)
	h.passwordStep(c, "alice", "")
	resp := h.post(c, portal+keyLoginPath, "http://evil.example", url.Values{"action": {"key"}, "assertion": {k.get(h.keyPage(c))}})
	if resp.StatusCode != http.StatusForbidden || hasSession(h, c) {
		t.Errorf("cross-origin answer = %d", resp.StatusCode)
	}
	if resp := h.post(c, portal+keysBeginPath, "http://evil.example", url.Values{"current": {pw}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin begin = %d", resp.StatusCode)
	}
}

func TestSecurityKeys_AddingAndRemovingNeedThePassword(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	c := h.signedIn("alice")

	resp := h.post(c, portal+keysBeginPath, portal, url.Values{"name": {"key"}, "current": {"not my password"}})
	if b := body(t, resp); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(b, "current password") {
		t.Errorf("begin with a wrong password = %d %s", resp.StatusCode, b)
	}
	// No challenge was handed out, so an answer has nothing to finish.
	k := h.newKey()
	fake := k.create(`{"publicKey":{"challenge":"AAAA"}}`)
	resp = h.post(c, portal+"/account", portal, url.Values{"action": {"key-add"}, "credential": {fake}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("an answer nobody asked for = %d", resp.StatusCode)
	}
	now = now.Add(time.Minute)
	h.enrol(c, k, "first")
	second := h.newKey()
	resp = h.enrol(c, second, "second")
	if b := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(b, "second is added") || codeItem.MatchString(b) {
		t.Errorf("second key = %d, and it shouldn't come with new codes\n%s", resp.StatusCode, b)
	}
	keys, _ := h.store.SecurityKeys("alice")
	if len(keys) != 2 {
		t.Fatalf("%d keys", len(keys))
	}
	// The same key twice is refused: the browser is asked to exclude it,
	// and the store would refuse it anyway.
	if resp := h.enrol(c, k, "again"); resp.StatusCode != http.StatusConflict {
		t.Errorf("same key again = %d", resp.StatusCode)
	}

	remove := func(id int64, password string) *http.Response {
		return h.post(c, portal+"/account", portal, url.Values{"action": {"key-remove"}, "id": {itoa(id)}, "current": {password}})
	}
	if resp := remove(keys[0].ID, "not my password"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("remove with a wrong password = %d", resp.StatusCode)
	}
	now = now.Add(time.Minute)
	if resp := remove(keys[0].ID, pw); resp.StatusCode != http.StatusOK {
		t.Errorf("remove = %d", resp.StatusCode)
	}
	if n, _ := h.store.RecoveryCodesLeft("alice"); n != auth.RecoveryCodeCount {
		t.Errorf("codes went with a key that wasn't the last: %d left", n)
	}
	if b := body(t, remove(keys[1].ID, pw)); !strings.Contains(b, "recovery codes went with it") {
		t.Errorf("removing the last key doesn't say the codes went:\n%s", b)
	}
	if n, _ := h.store.RecoveryCodesLeft("alice"); n != 0 {
		t.Errorf("%d codes left with no key", n)
	}
	// Bob can't remove alice's key by its id.
	h.addUser(auth.User{Username: "bob"})
	c = h.signedIn("alice")
	h.enrol(c, h.newKey(), "third")
	keys, _ = h.store.SecurityKeys("alice")
	bob := h.signedIn("bob")
	h.post(bob, portal+"/account", portal, url.Values{"action": {"key-remove"}, "id": {itoa(keys[0].ID)}, "current": {pw}})
	if keys, _ := h.store.SecurityKeys("alice"); len(keys) != 1 {
		t.Error("bob removed alice's key")
	}
}

func TestSecurityKeys_NewRecoveryCodes(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.signedIn("alice")
	old := codeItem.FindAllStringSubmatch(body(t, h.enrol(c, h.newKey(), "key")), -1)
	resp := h.post(c, portal+"/account", portal, url.Values{"action": {"codes-new"}, "current": {pw}})
	b := body(t, resp)
	fresh := codeItem.FindAllStringSubmatch(b, -1)
	if resp.StatusCode != http.StatusOK || len(fresh) != auth.RecoveryCodeCount || !strings.Contains(b, "no longer work") {
		t.Fatalf("new codes = %d\n%s", resp.StatusCode, b)
	}
	if _, err := h.store.UseRecoveryCode("alice", old[0][1]); err == nil {
		t.Error("an old code still works")
	}
	if _, err := h.store.UseRecoveryCode("alice", fresh[0][1]); err != nil {
		t.Errorf("a new code doesn't: %v", err)
	}
}

// Someone required to have a key, without one, signs in with their password
// and reaches only their account page until they add one.
func TestSecurityKeys_RequiredUserIsHeldToTheAccountPage(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice", Admin: true})

	// An app session from before the requirement.
	early := h.client(true)
	backendSaw(t, h.login(early, "alice", "yarr", "/"))
	if err := h.store.SetRequire2FA("alice", true); err != nil {
		t.Fatal(err)
	}
	if resp := h.get(h.client(false), yarr+"/", "Cookie", cookieFor(t, early, yarr)); resp.StatusCode == http.StatusOK {
		t.Error("an app session from before the requirement still reaches the app")
	}

	c := h.client(false)
	resp := h.login(c, "alice", "yarr", "/")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != portal+"/account#keys" {
		t.Fatalf("sign-in = %d to %q; want the account page's keys", resp.StatusCode, resp.Header.Get("Location"))
	}
	b := body(t, h.get(c, portal+"/account"))
	if !strings.Contains(b, "Your account needs a security key") || strings.Contains(b, `href="/updates"`) {
		t.Errorf("account page:\n%s", b)
	}
	for _, p := range []string{"/", "/updates", "/logs", "/secrets", "/continue?code=x&state=y", oauthAuthorizePath + "?x=1"} {
		resp := h.get(c, portal+p)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != portal+"/account#keys" {
			t.Errorf("GET %s = %d to %q", p, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	if resp := h.post(c, portal+"/apps", portal, url.Values{"service": {"yarr"}, "action": {"stop"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("POST /apps = %d", resp.StatusCode)
	}
	// Signed in already, the login page carries on to the app: not now.
	if resp := h.get(c, portal+"/login?app=yarr"); resp.Header.Get("Location") != portal+"/account#keys" {
		t.Errorf("login page with a session = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// A handshake code minted before the requirement can't finish either.
	code, err := h.g.codes.mint(pendingCode{user: "alice", app: "yarr", parent: sessionOf(t, c), state: "s"}, h.g.now())
	if err != nil {
		t.Fatal(err)
	}
	resp = h.get(c, yarr+"/.outpost/callback?code="+code+"&state=s", "Cookie", "outpost-state=s")
	if strings.Contains(resp.Header.Get("Set-Cookie"), "outpost=") || resp.Header.Get("Location") != portal+"/account#keys" {
		t.Errorf("handshake = %d to %q; want no session and the account page", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Adding a key, from that same session, lifts it.
	k := h.newKey()
	if resp := h.enrol(c, k, "key"); resp.StatusCode != http.StatusOK {
		t.Fatalf("enrol while held = %d", resp.StatusCode)
	}
	if resp := h.get(c, portal+"/"); resp.StatusCode != http.StatusOK {
		t.Errorf("catalog after adding a key = %d", resp.StatusCode)
	}
	// And from now on the key is asked for.
	h.passwordStep(h.client(false), "alice", "")
}

// [gateway] require_2fa holds everyone to it.
func TestSecurityKeys_RequiredOfEveryone(t *testing.T) {
	const local = "http://localhost"
	h := newHarness(t, func(c *config.Gateway) { c.PublicURL = local; c.Require2FA = true })
	h.addUser(auth.User{Username: "bob"})
	c := h.client(false)
	resp := h.post(c, local+"/login", local, url.Values{"username": {"bob"}, "password": {pw}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != local+"/account#keys" {
		t.Fatalf("sign-in = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp := h.get(c, local+"/"); resp.Header.Get("Location") != local+"/account#keys" {
		t.Errorf("catalog = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if st := h.g.Status(); !st.Require2FA {
		t.Error("status doesn't say a key is required")
	}
}

// Access tokens are their own credential: a requirement, or a key, changes
// nothing about them.
func TestSecurityKeys_AccessTokensAreUnaffected(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	if err := h.store.SetRequire2FA("alice", true); err != nil {
		t.Fatal(err)
	}
	h.enrol(h.signedIn("bob"), h.newKey(), "key")
	for _, user := range []string{"alice", "bob"} {
		secret, _, err := h.store.CreateAccessToken(user, "script", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		saw := backendSaw(t, h.get(h.client(false), yarr+"/", "Authorization", "Bearer "+secret))
		if saw.Header.Get("X-Outpost-User") != user {
			t.Errorf("%s's token reached the app as %q", user, saw.Header.Get("X-Outpost-User"))
		}
	}
}

// An admin's reset ends a sign-in waiting for its key too: the password is
// the whole sign-in again, and has to be given again.
func TestSecurityKeys_ResetEndsTheWait(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")
	c := h.client(false)
	h.passwordStep(c, "alice", "")
	opts := h.keyPage(c)
	if _, _, _, err := h.store.ResetSecondFactor("alice"); err != nil {
		t.Fatal(err)
	}
	if resp := h.answer(c, k.get(opts)); resp.StatusCode == http.StatusSeeOther || hasSession(h, c) {
		t.Errorf("answer after a reset = %d", resp.StatusCode)
	}
	if resp := h.get(c, portal+keyLoginPath); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("key page after a reset = %d", resp.StatusCode)
	}
	now = now.Add(time.Minute) // past the throttle the refused answer set off
	if resp := h.login(c, "alice", "", "/"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Errorf("password after a reset = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// cookieFor is the Cookie header c would send to rawURL.
func cookieFor(t *testing.T, c *http.Client, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, ck := range c.Jar.Cookies(u) {
		parts = append(parts, ck.Name+"="+ck.Value)
	}
	return strings.Join(parts, "; ")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// sessionOf is the portal session token c holds.
func sessionOf(t *testing.T, c *http.Client) string {
	t.Helper()
	u, _ := url.Parse(portal)
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == "outpost" {
			return ck.Value
		}
	}
	t.Fatal("no session cookie")
	return ""
}
