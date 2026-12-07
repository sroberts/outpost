package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/sroberts/outpost/internal/auth"
)

// Security keys: WebAuthn as a second factor after the password. The portal
// is the relying party, so a key belongs to public_url's host and nowhere
// else; nothing is fetched from anywhere to check one.

const (
	// keyLoginPath is the sign-in's second step, between a right password and
	// a session.
	keyLoginPath = "/login/key"
	// keysBeginPath hands the account page a challenge for adding a key,
	// once the password in the same form has been checked.
	keysBeginPath = "/account/keys/begin"
	// keysJSPath runs the browser's half of both ceremonies. It's a file
	// because the pages' CSP allows scripts from 'self' only.
	keysJSPath = "/.outpost/static/keys.js"

	// secondFactorTTL is how long a right password waits for its key, and
	// how long a challenge for adding one lasts.
	secondFactorTTL = 5 * time.Minute
	// maxSecondFactors bounds what clients can make the gateway hold, the
	// same as one-time codes.
	maxSecondFactors = 10000
	// maxSecondFactorsPerUser is how many of those one user can have at a
	// time: a sign-in in each of a few browsers.
	maxSecondFactorsPerUser = 5
	// keyCeremonyTimeout is what the browser is told to wait for a touch.
	keyCeremonyTimeout = 2 * time.Minute
	// defaultKeyName is a key's name when none is given.
	defaultKeyName = "Security key"
)

var keysURL = versioned(keysJSPath, "static/keys.js")

// newRelyingParty is the portal as a WebAuthn relying party: its host, without
// the port, as the RP ID, and exactly its own origin.
func newRelyingParty(host, origin, name string) (*webauthn.WebAuthn, error) {
	return webauthn.New(&webauthn.Config{
		RPID:                  host,
		RPDisplayName:         name,
		RPOrigins:             []string{origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementPreferred,
			UserVerification: protocol.VerificationPreferred,
		},
		// A browser may report an extension nobody asked for; it changes
		// nothing here, so it's no reason to turn a key away.
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Timeout: keyCeremonyTimeout, TimeoutUVD: keyCeremonyTimeout},
			Registration: webauthn.TimeoutConfig{Timeout: keyCeremonyTimeout, TimeoutUVD: keyCeremonyTimeout},
		},
	})
}

// keyUser is a user as the WebAuthn library sees them.
type keyUser struct {
	handle        []byte
	name, display string
	creds         []webauthn.Credential
	keys          []auth.SecurityKey // the same, as stored, for their names
}

func (k *keyUser) WebAuthnID() []byte                         { return k.handle }
func (k *keyUser) WebAuthnName() string                       { return k.name }
func (k *keyUser) WebAuthnDisplayName() string                { return k.display }
func (k *keyUser) WebAuthnCredentials() []webauthn.Credential { return k.creds }

// keyName is what a credential is called, for the feed.
func (k *keyUser) keyName(id []byte) string {
	for _, s := range k.keys {
		if string(s.CredentialID) == string(id) {
			return s.Name
		}
	}
	return defaultKeyName
}

func (g *Gateway) loadKeyUser(u auth.User) (*keyUser, error) {
	handle, err := g.auth.UserHandle(u.Username)
	if err != nil {
		return nil, err
	}
	keys, err := g.auth.SecurityKeys(u.Username)
	if err != nil {
		return nil, err
	}
	ku := &keyUser{handle: handle, name: u.Username, display: displayName(u), keys: keys}
	for _, k := range keys {
		var transports []protocol.AuthenticatorTransport
		for _, t := range k.Transports {
			transports = append(transports, protocol.AuthenticatorTransport(t))
		}
		ku.creds = append(ku.creds, webauthn.Credential{
			ID:        k.CredentialID,
			PublicKey: k.PublicKey,
			Transport: transports,
			Flags: webauthn.CredentialFlags{
				UserPresent:    true,
				BackupEligible: k.BackupEligible,
				BackupState:    k.BackupState,
			},
			Authenticator: webauthn.Authenticator{AAGUID: k.AAGUID, SignCount: k.SignCount},
		})
	}
	return ku, nil
}

// keyRequired reports whether u has to sign in with a security key: everyone
// does under [gateway] require_2fa, and u alone when their own flag is set.
func (g *Gateway) keyRequired(u auth.User) bool { return g.cfg.Require2FA || u.Require2FA }

// mustEnrol reports whether u is required to have a key and has none yet.
// Such a user signs in with their password alone, and the session that gets
// them reaches nothing but their account page, where they add one.
func (g *Gateway) mustEnrol(u auth.User) bool { return u.SecurityKeys == 0 && g.keyRequired(u) }

// enrolOnly is every portal path a user who must enrol can still use: their
// account page and what adding a key there needs, signing in and out, and
// the files pages are drawn with. An allow list, so a page added later is
// closed to them until someone decides otherwise.
func enrolOnly(p string) bool {
	switch p {
	case "/account", keysBeginPath, "/login", keyLoginPath, "/logout", "/setup", manifestPath, swPath, jwksPath,
		welcomePath, resetPath: // a link's token mustn't be lost to a held session in the same browser
		return true
	}
	return strings.HasPrefix(p, "/.outpost/static/")
}

// enrolGate turns a user who must enrol away from everything but enrolOnly,
// and reports whether it answered. GET goes to the account page's keys
// panel; anything else is told why, since a redirect would lose its body.
func (g *Gateway) enrolGate(w http.ResponseWriter, r *http.Request) bool {
	if enrolOnly(r.URL.Path) {
		return false
	}
	_, s, u, ok := g.session(r)
	if !ok || s.App != "" || !g.mustEnrol(u) {
		return false
	}
	g.sendToEnrol(w, r)
	return true
}

// sendToEnrol answers someone who must add a security key before going on.
func (g *Gateway) sendToEnrol(w http.ResponseWriter, r *http.Request) {
	noteRefused(r, "needs a security key")
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		http.Redirect(w, r, g.keysLink(), http.StatusSeeOther)
		return
	}
	g.message(w, r, http.StatusForbidden, "Add a security key first",
		"Your account needs a security key before you can do this. Add one on your account page, then try again.",
		g.keysLink(), "Add a security key")
}

// secondFactor is a sign-in whose password was right, waiting for its key.
type secondFactor struct {
	user, app, next string
	expires         time.Time
	// ceremony is the challenge the key page last sent, nil once an answer
	// to it has been checked, right or wrong, so no answer is good twice.
	ceremony *webauthn.SessionData
}

// secondFactors are the sign-ins between their two steps, in memory, keyed by
// the hash of a cookie only this browser holds. A restart ends them, which
// costs a password typed again.
type secondFactors struct {
	mu sync.Mutex
	m  map[string]*secondFactor
}

func (s *secondFactors) start(p secondFactor, now time.Time) (string, error) {
	tok, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*secondFactor{}
	}
	// One user gets a few at a time, the oldest giving way: a right password
	// resets the throttle, so without this one account could fill the table
	// and hold everyone else's sign-in at the password.
	oldest, mine := "", 0
	for k, v := range s.m {
		if v.user != p.user {
			continue
		}
		if !now.Before(v.expires) {
			delete(s.m, k)
			continue
		}
		mine++
		if oldest == "" || v.expires.Before(s.m[oldest].expires) {
			oldest = k
		}
	}
	if mine >= maxSecondFactorsPerUser {
		delete(s.m, oldest)
	}
	if len(s.m) >= maxSecondFactors {
		for k, v := range s.m {
			if !now.Before(v.expires) {
				delete(s.m, k)
			}
		}
		if len(s.m) >= maxSecondFactors {
			return "", errTooManyCodes
		}
	}
	p.expires = now.Add(secondFactorTTL)
	s.m[auth.HashToken(tok)] = &p
	return tok, nil
}

// get returns the sign-in tok names, if it hasn't expired.
func (s *secondFactors) get(tok string, now time.Time) (secondFactor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := auth.HashToken(tok)
	p, ok := s.m[h]
	if !ok {
		return secondFactor{}, false
	}
	if !now.Before(p.expires) {
		delete(s.m, h)
		return secondFactor{}, false
	}
	return *p, true
}

func (s *secondFactors) setCeremony(tok string, sd *webauthn.SessionData) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.m[auth.HashToken(tok)]; ok {
		p.ceremony = sd
	}
}

// takeCeremony uses up the challenge the key page was last given.
func (s *secondFactors) takeCeremony(tok string) *webauthn.SessionData {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.m[auth.HashToken(tok)]
	if !ok {
		return nil
	}
	sd := p.ceremony
	p.ceremony = nil
	return sd
}

func (s *secondFactors) drop(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, auth.HashToken(tok))
}

// enrolment is a key being added: the challenge handed out once the
// password in the account page's form was right.
type enrolment struct {
	user, name string
	ceremony   webauthn.SessionData
	expires    time.Time
}

// enrolments are keyed by the hash of the portal session that asked, so only
// the browser whose password was checked can finish one.
type enrolments struct {
	mu sync.Mutex
	m  map[string]enrolment
}

func (e *enrolments) put(session string, en enrolment, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.m == nil {
		e.m = map[string]enrolment{}
	}
	h := auth.HashToken(session)
	if _, ok := e.m[h]; !ok && len(e.m) >= maxSecondFactors {
		for k, v := range e.m {
			if !now.Before(v.expires) {
				delete(e.m, k)
			}
		}
		if len(e.m) >= maxSecondFactors {
			return errTooManyCodes
		}
	}
	en.expires = now.Add(secondFactorTTL)
	e.m[h] = en
	return nil
}

func (e *enrolments) take(session string, now time.Time) (enrolment, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := auth.HashToken(session)
	en, ok := e.m[h]
	delete(e.m, h)
	if !ok || !now.Before(en.expires) {
		return enrolment{}, false
	}
	return en, true
}

// secondFactorCookieName holds a sign-in between its two steps. It takes the
// session cookie's prefix, and so its protection, under https.
func (g *Gateway) secondFactorCookieName() string { return g.cookieName + "-2fa" }

func (g *Gateway) setSecondFactorCookie(w http.ResponseWriter, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     g.secondFactorCookieName(),
		Value:    tok,
		Path:     "/",
		MaxAge:   int(secondFactorTTL.Seconds()),
		HttpOnly: true,
		Secure:   g.secure,
		// Strict: both steps are on the portal, and nothing from another
		// site has any business carrying a half-finished sign-in.
		SameSite: http.SameSiteStrictMode,
	})
}

func (g *Gateway) clearSecondFactorCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     g.secondFactorCookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   g.secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// pendingSignIn is the half-finished sign-in this browser holds, if any.
func (g *Gateway) pendingSignIn(r *http.Request) (string, secondFactor, bool) {
	c, err := r.Cookie(g.secondFactorCookieName())
	if err != nil || c.Value == "" {
		return "", secondFactor{}, false
	}
	p, ok := g.secondFactors.get(c.Value, g.now())
	return c.Value, p, ok
}

// askForKey is the end of a right password for someone with a key: no session
// yet, only a short-lived cookie naming the sign-in, and the key page.
func (g *Gateway) askForKey(w http.ResponseWriter, r *http.Request, u auth.User, app, next string, form pageData) {
	tok, err := g.secondFactors.start(secondFactor{user: u.Username, app: app, next: next}, g.now())
	if err != nil {
		g.lg("err", err).Errorf("gateway: login: %v", err)
		form.Error = "Too many sign-ins are in progress. Try again in a minute."
		g.render(w, r, http.StatusServiceUnavailable, "login", form)
		return
	}
	g.setSecondFactorCookie(w, tok)
	http.Redirect(w, r, keyLoginPath, http.StatusSeeOther)
}

// signInAgain is the answer to a second step whose sign-in has gone: timed
// out, used, or from before a restart.
func (g *Gateway) signInAgain(w http.ResponseWriter, r *http.Request) {
	g.clearSecondFactorCookie(w)
	g.render(w, r, http.StatusBadRequest, "login", pageData{Title: "Sign in",
		Error: "That sign-in took too long, or has already finished. Sign in again."})
}

func (g *Gateway) serveKeyLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		tok, p, ok := g.pendingSignIn(r)
		if !ok {
			g.signInAgain(w, r)
			return
		}
		g.renderKeyPage(w, r, tok, p, http.StatusOK, "")
	case http.MethodPost:
		g.keySubmit(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// renderKeyPage asks for the key with a fresh challenge, replacing any the
// page was given before.
func (g *Gateway) renderKeyPage(w http.ResponseWriter, r *http.Request, tok string, p secondFactor, status int, msg string) {
	u, err := g.auth.GetUser(p.user)
	if err != nil || u.Disabled {
		g.secondFactors.drop(tok)
		g.signInAgain(w, r)
		return
	}
	ku, err := g.loadKeyUser(u)
	if err == nil && len(ku.creds) == 0 {
		// Reset by an admin since the password was checked: the password
		// alone is the sign-in now, so it's asked for again.
		g.secondFactors.drop(tok)
		g.signInAgain(w, r)
		return
	}
	var options []byte
	if err == nil {
		var assertion *protocol.CredentialAssertion
		var sd *webauthn.SessionData
		assertion, sd, err = g.relyingParty.BeginLogin(ku, webauthn.WithUserVerification(protocol.VerificationPreferred))
		if err == nil {
			g.secondFactors.setCeremony(tok, sd)
			options, err = json.Marshal(assertion)
		}
	}
	if err != nil {
		g.lg("user", p.user, "err", err).Errorf("gateway: security key: %v", err)
		status, msg = http.StatusInternalServerError, "Something went wrong. Try again."
	}
	d := pageData{Title: "Security key", App: p.app, AppTitle: g.titleOf(p.app), Error: msg,
		KeyOptions: string(options), KeysJS: keysURL, Username: p.user,
		// A wrong code comes back with the code form still open.
		CodeOpen: r.Method == http.MethodPost && r.PostForm.Get("action") == "recovery"}
	// No count of recovery codes left: this page is reached on the password
	// alone, and how many fallbacks an account has is for its owner, who
	// sees it on the account page once the second step is passed.
	g.render(w, r, status, "key", d)
}

// keySubmit checks the second step: an answer from the key, or a recovery
// code. Failures count against the same throttle as passwords, so a stolen
// password doesn't buy unlimited tries at a key or a code.
func (g *Gateway) keySubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	tok, p, ok := g.pendingSignIn(r)
	if !ok {
		g.signInAgain(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.renderKeyPage(w, r, tok, p, http.StatusBadRequest, "The form couldn't be read. Try again.")
		return
	}
	u, err := g.auth.GetUser(p.user)
	if err != nil || u.Disabled {
		// Gone or disabled since the password was checked: nothing here
		// could end in a session, so a recovery code isn't spent trying.
		g.secondFactors.drop(tok)
		g.signInAgain(w, r)
		return
	}
	ip := g.clientIP(r)
	keys := []string{"user:" + u.Username, "ip:" + ip}
	attempt := fmt.Sprintf("for %s from %s", quoted(u.Username), ip)
	recovery := r.PostForm.Get("action") == "recovery"
	if !recovery && r.PostForm.Get("assertion") == "" {
		// The button pressed with no script to ask the key: no attempt
		// was made, so none is counted.
		g.renderKeyPage(w, r, tok, p, http.StatusBadRequest,
			"Using a security key needs JavaScript. Turn it on and reload, or use a recovery code.")
		return
	}
	kind := EventKeyFail
	if recovery {
		kind = EventRecoveryFail
	}
	if d := g.throttle.begin(g.now(), keys...); d > 0 {
		g.activity.failed(kind, "from "+ip, true)
		g.renderKeyPage(w, r, tok, p, http.StatusTooManyRequests, "Too many attempts. Try again in "+waitWords(d)+".")
		return
	}
	failed := func(status int, msg string) {
		g.throttle.fail(g.now(), keys...)
		g.renderKeyPage(w, r, tok, p, status, msg)
	}

	how := ""
	if recovery {
		g.checks <- struct{}{}
		left, err := g.auth.UseRecoveryCode(u.Username, r.PostForm.Get("code"))
		<-g.checks
		if err != nil {
			if !errors.Is(err, auth.ErrBadRecoveryCode) {
				g.throttle.pass(keys...)
				g.lg("user", u.Username, "err", err).Errorf("gateway: recovery code: %v", err)
				g.renderKeyPage(w, r, tok, p, http.StatusInternalServerError, "Something went wrong. Try again.")
				return
			}
			g.activity.failed(EventRecoveryFail, attempt, false)
			failed(http.StatusUnauthorized, "That recovery code isn't right, or has been used. Check it and try again.")
			return
		}
		g.activity.settle(EventRecoveryFail, attempt)
		g.activity.record(EventRecovery, "%s used a recovery code to sign in from %s; %d %s left",
			u.Username, ip, left, plural(left, "code"))
		how = "with a recovery code "
	} else {
		name, err := g.checkAssertion(u, tok, r.PostForm.Get("assertion"), ip)
		switch {
		case errors.Is(err, errChallengeExpired):
			// The page sat past the challenge's timeout: a slow touch,
			// not a wrong key, so it isn't counted as one.
			g.throttle.pass(keys...)
			g.renderKeyPage(w, r, tok, p, http.StatusBadRequest, "That took too long. Touch your key again.")
			return
		case errors.Is(err, errKeyCloned):
			failed(http.StatusUnauthorized, "That key's check failed. If it happens again, sign in with a recovery code and remove the key from your account page.")
			return
		case err != nil:
			g.activity.failed(EventKeyFail, attempt, false)
			failed(http.StatusUnauthorized, "That key didn't work. Make sure it's one you added to this account, then try again.")
			return
		}
		g.activity.settle(EventKeyFail, attempt)
		how = fmt.Sprintf("with security key %s ", quoted(name))
	}
	g.throttle.reset("user:" + u.Username)
	g.throttle.pass("ip:" + ip)
	g.secondFactors.drop(tok)
	g.clearSecondFactorCookie(w)
	form := pageData{Title: "Sign in", App: p.app, AppTitle: g.titleOf(p.app), Next: p.next, Username: u.Username}
	g.startSession(w, r, u, ip, how, p.app, p.next, form)
}

// errKeyCloned is a key whose signature counter didn't move forward: the
// mark of a copy of it signing too.
var errKeyCloned = errors.New("security key counter went backwards")

// errChallengeExpired is an answer to a challenge older than the ceremony's
// timeout, which the library would refuse as it would a wrong key.
var errChallengeExpired = errors.New("security key challenge expired")

// checkAssertion verifies a key's answer to the challenge the sign-in was
// given, saves its new counter, and returns the key's name.
func (g *Gateway) checkAssertion(u auth.User, tok, assertion, ip string) (string, error) {
	sd := g.secondFactors.takeCeremony(tok)
	if sd == nil {
		return "", errors.New("no challenge outstanding")
	}
	// time.Now, not g.now: it's the library's clock that would refuse it.
	if !sd.Expires.IsZero() && sd.Expires.Before(time.Now()) {
		return "", errChallengeExpired
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes([]byte(assertion))
	if err != nil {
		return "", err
	}
	ku, err := g.loadKeyUser(u)
	if err != nil {
		return "", err
	}
	cred, err := g.relyingParty.ValidateLogin(ku, *sd, parsed)
	if err != nil {
		g.lg("user", u.Username, "err", err).Debugf("gateway: security key for %s refused: %v", u.Username, err)
		return "", err
	}
	name := ku.keyName(cred.ID)
	if cred.Authenticator.CloneWarning {
		// Recorded on its own line, not counted with typos: it's the one
		// failure here that says something about the key itself.
		g.activity.record(EventKeyFail, "security key %s for %s refused from %s: its signature counter went backwards, so it may have been copied",
			quoted(name), u.Username, ip)
		return "", errKeyCloned
	}
	if err := g.auth.RecordKeyUse(u.Username, cred.ID, cred.Authenticator.SignCount, cred.Flags.BackupState); err != nil {
		return "", err
	}
	return name, nil
}

// startSession is the end of every sign-in: a new portal session, always a
// new token and never the one the browser arrived with, so a session fixed in
// advance by someone else is worthless, and then on to the app or next.
func (g *Gateway) startSession(w http.ResponseWriter, r *http.Request, u auth.User, ip, how, app, next string, form pageData) {
	if old, err := r.Cookie(g.cookieName); err == nil {
		_ = g.auth.RevokeSession(old.Value) // replaced either way; a stale row is pruned later
	}
	tok, err := g.auth.CreateSessionFrom(u.Username, "", "", r.UserAgent(), ip)
	if err != nil {
		g.lg("err", err).Errorf("gateway: login: %v", err)
		form.Error = "Something went wrong. Try again."
		g.render(w, r, http.StatusInternalServerError, "login", form)
		return
	}
	if err := g.auth.NoteSignIn(u.Username); err != nil {
		// The sign-in still happens; only the "last signed in" shown for
		// them is out of date.
		g.lg("err", err).Warnf("gateway: %v", err)
	}
	g.activity.record(EventSignIn, "%s signed in %sfrom %s", u.Username, how, ip)
	g.setCookie(w, tok)
	g.continueTo(w, r, tok, u, app, next)
}

// keysView is the account page's Security keys panel.
type keysView struct {
	Keys      []keyView
	Required  bool // a key is required of this user
	Missing   bool // required, and they have none yet
	CodesLeft int
	Error     string
	// ErrorIn is the form an error came from, so it shows beside that form
	// and on its own password field: "remove" (with ErrorID, the key),
	// "codes", or "add" for anything else.
	ErrorIn string
	ErrorID int64
	Notice  string
	Name    string // what was typed as a new key's name, kept on a failure
}

type keyView struct {
	ID    int64
	Name  string
	Added string
	Used  string
}

func (g *Gateway) keysData(u auth.User) *keysView {
	v := &keysView{Required: g.keyRequired(u), Missing: g.mustEnrol(u)}
	keys, err := g.auth.SecurityKeys(u.Username)
	if err != nil {
		g.lg("err", err).Errorf("gateway: list security keys: %v", err)
		return v
	}
	now := g.now()
	for _, k := range keys {
		kv := keyView{ID: k.ID, Name: k.Name, Added: signedInAt(now, k.CreatedAt), Used: "Never used"}
		if !k.LastUsedAt.IsZero() {
			kv.Used = "Last used " + signedInAt(now, k.LastUsedAt)
		}
		v.Keys = append(v.Keys, kv)
	}
	if len(keys) > 0 {
		if n, err := g.auth.RecoveryCodesLeft(u.Username); err == nil {
			v.CodesLeft = n
		}
	}
	return v
}

// keysJSON answers the add-key script.
func keysJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // a client that hung up has nothing to be told
}

type keysError struct {
	Error string `json:"error"`
}

// keysBegin is the first half of adding a key. The form's password is
// checked here, before the key is touched, so a mistyped one doesn't leave a
// credential on the key that Outpost never kept.
func (g *Gateway) keysBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		keysJSON(w, http.StatusMethodNotAllowed, keysError{"Use the Add security key button."})
		return
	}
	if !g.sameOrigin(r) {
		keysJSON(w, http.StatusForbidden, keysError{"That came from another site, so Outpost didn't act on it."})
		return
	}
	tok, s, u, ok := g.session(r)
	if !ok || s.App != "" {
		keysJSON(w, http.StatusUnauthorized, keysError{"You've been signed out. Reload the page and sign in again."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		keysJSON(w, http.StatusBadRequest, keysError{"The form couldn't be read. Try again."})
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	if name == "" {
		name = defaultKeyName
	}
	if err := auth.ValidKeyName(name); err != nil {
		keysJSON(w, http.StatusBadRequest, keysError{"Give the key a shorter name, on one line."})
		return
	}
	if status, msg := g.recheck(r, u, r.PostForm.Get("current")); msg != "" {
		keysJSON(w, status, keysError{msg})
		return
	}
	ku, err := g.loadKeyUser(u)
	var creation *protocol.CredentialCreation
	var sd *webauthn.SessionData
	if err == nil {
		creation, sd, err = g.relyingParty.BeginRegistration(ku,
			webauthn.WithExclusions(webauthn.Credentials(ku.creds).CredentialDescriptors()),
			webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementPreferred),
			webauthn.WithConveyancePreference(protocol.PreferNoAttestation))
	}
	if err == nil {
		err = g.enrolments.put(tok, enrolment{user: u.Username, name: name, ceremony: *sd}, g.now())
	}
	if err != nil {
		g.lg("user", u.Username, "err", err).Errorf("gateway: add security key: %v", err)
		keysJSON(w, http.StatusInternalServerError, keysError{"Something went wrong. Try again."})
		return
	}
	keysJSON(w, http.StatusOK, creation)
}

// keysSubmit takes the account page's security key forms.
func (g *Gateway) keysSubmit(w http.ResponseWriter, r *http.Request, tok string, u auth.User) {
	d := g.accountData(r, u)
	fail := func(status int, msg string) {
		d.Keys.Error = msg
		d.Keys.Name = r.PostForm.Get("name")
		d.Keys.ErrorIn = "add"
		switch r.PostForm.Get("action") {
		case "key-remove":
			// Only beside a key still listed; one that's gone has no form.
			id, _ := strconv.ParseInt(r.PostForm.Get("id"), 10, 64) // no key matches a bad id
			for _, k := range d.Keys.Keys {
				if k.ID == id {
					d.Keys.ErrorIn, d.Keys.ErrorID = "remove", id
				}
			}
		case "codes-new":
			if len(d.Keys.Keys) > 0 {
				d.Keys.ErrorIn = "codes"
			}
		}
		g.render(w, r, status, "account", d)
	}
	ip := g.clientIP(r)
	switch r.PostForm.Get("action") {
	case "key-add":
		g.addKey(w, r, tok, u, d, fail)
	case "key-remove":
		if status, msg := g.recheck(r, u, r.PostForm.Get("current")); msg != "" {
			fail(status, msg)
			return
		}
		id, _ := strconv.ParseInt(r.PostForm.Get("id"), 10, 64) // a bad id is no key, below
		// Counted first, as for a password change, since the removal leaves
		// nothing to count. Only the feed line depends on it.
		tokens, err := g.auth.CountAccessTokens(u.Username)
		if err != nil {
			g.lg("err", err).Errorf("gateway: remove security key: %v", err)
		}
		remove := g.auth.RemoveSecurityKey
		if g.keyRequired(u) {
			// Down to none, the next sign-in is the password alone, and
			// whoever gives it first enrols the key the account then trusts.
			remove = g.auth.RemoveSecurityKeyKeepingOne
		}
		k, err := remove(u.Username, id)
		if errors.Is(err, auth.ErrLastKey) {
			fail(http.StatusConflict, "Your account needs a security key, so your only one can't be removed. Add another first, then remove this one.")
			return
		}
		if errors.Is(err, auth.ErrNoSuchKey) {
			d = g.accountData(r, u)
			d.Keys.Notice = "That key was already removed."
			g.render(w, r, http.StatusOK, "account", d)
			return
		}
		if err != nil {
			g.lg("err", err).Errorf("gateway: remove security key: %v", err)
			fail(http.StatusInternalServerError, "Something went wrong. Try again.")
			return
		}
		g.activity.record(EventKeyRemove, "%s removed security key %s from %s, ending their other sessions", u.Username, quoted(k.Name), ip)
		if tokens > 0 {
			g.activity.record(EventTokenRevoke, "%d access %s for %s revoked: security key removed", tokens, plural(tokens, "token"), u.Username)
		}
		// The removal ended every session, this one too, since whoever has
		// the key may be signed in with it; this browser starts a fresh one,
		// as after a password change.
		fresh, err := g.auth.CreateSessionFrom(u.Username, "", "", r.UserAgent(), ip)
		if err != nil {
			g.lg("err", err).Errorf("gateway: remove security key: %v", err)
			g.clearCookie(w)
			http.Redirect(w, r, g.signedOutURL(), http.StatusSeeOther)
			return
		}
		g.setCookie(w, fresh)
		r = withSessionCookie(r, g.cookieName, fresh)
		// On a failure the user as the session found them stands in, not
		// the zero User the page would show as nobody.
		if u2, err := g.auth.GetUser(u.Username); err != nil {
			g.lg("err", err).Errorf("gateway: remove security key: %v", err)
		} else {
			u = u2
		}
		d = g.accountData(r, u)
		d.Keys.Notice = k.Name + " is removed. It can't be used to sign in here any more. Every other device has been signed out, and any access tokens revoked."
		if u.SecurityKeys == 0 {
			d.Keys.Notice += " Your recovery codes went with it, since there's no key for them to stand in for."
		}
		g.render(w, r, http.StatusOK, "account", d)
	case "codes-new":
		if u.SecurityKeys == 0 {
			fail(http.StatusBadRequest, "Add a security key first. Recovery codes stand in for one.")
			return
		}
		if status, msg := g.recheck(r, u, r.PostForm.Get("current")); msg != "" {
			fail(status, msg)
			return
		}
		codes, err := g.auth.NewRecoveryCodes(u.Username)
		if err != nil {
			g.lg("err", err).Errorf("gateway: new recovery codes: %v", err)
			fail(http.StatusInternalServerError, "Something went wrong. Try again.")
			return
		}
		g.activity.record(EventRecovery, "%s made new recovery codes from %s; the old ones no longer work", u.Username, ip)
		g.renderCodes(w, r, u, codes, false)
	}
}

// withSessionCookie is r as the browser will send it next, carrying the
// session just started in place of the one that ended, so the page rendered
// in the same response marks this device as the one it's on.
func withSessionCookie(r *http.Request, name, tok string) *http.Request {
	r2 := r.Clone(r.Context())
	r2.Header.Del("Cookie")
	for _, c := range r.Cookies() {
		if c.Name != name {
			r2.AddCookie(c)
		}
	}
	r2.AddCookie(&http.Cookie{Name: name, Value: tok})
	return r2
}

// addKey is the second half of adding a key: the browser's answer to the
// challenge keysBegin handed this session.
func (g *Gateway) addKey(w http.ResponseWriter, r *http.Request, tok string, u auth.User, d pageData, fail func(int, string)) {
	en, ok := g.enrolments.take(tok, g.now())
	if !ok || en.user != u.Username {
		fail(http.StatusBadRequest, "That took too long. Add the key again.")
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes([]byte(r.PostForm.Get("credential")))
	var cred *webauthn.Credential
	var ku *keyUser
	if err == nil {
		ku, err = g.loadKeyUser(u)
	}
	if err == nil {
		cred, err = g.relyingParty.CreateCredential(ku, en.ceremony, parsed)
	}
	if err != nil {
		g.lg("user", u.Username, "err", err).Debugf("gateway: security key for %s not added: %v", u.Username, err)
		fail(http.StatusBadRequest, "That key couldn't be added. Try again, or try another key.")
		return
	}
	transports := make([]string, 0, len(cred.Transport))
	for _, t := range cred.Transport {
		transports = append(transports, string(t))
	}
	first, err := g.auth.AddSecurityKey(u.Username, auth.SecurityKey{
		Name: en.name, CredentialID: cred.ID, PublicKey: cred.PublicKey,
		SignCount: cred.Authenticator.SignCount, AAGUID: cred.Authenticator.AAGUID, Transports: transports,
		BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupState,
	})
	if errors.Is(err, auth.ErrKeyExists) {
		fail(http.StatusConflict, "That key is already added.")
		return
	}
	if err != nil {
		g.lg("err", err).Errorf("gateway: add security key: %v", err)
		fail(http.StatusInternalServerError, "Something went wrong. Try again.")
		return
	}
	g.activity.record(EventKeyAdd, "%s added security key %s from %s", u.Username, quoted(en.name), g.clientIP(r))
	if u2, err := g.auth.GetUser(u.Username); err == nil {
		u = u2
	}
	if first {
		codes, err := g.auth.NewRecoveryCodes(u.Username)
		if err != nil {
			g.lg("err", err).Errorf("gateway: recovery codes: %v", err)
			d = g.accountData(r, u)
			d.Keys.Error = en.name + " is added, but recovery codes couldn't be made. Use New recovery codes below."
			g.render(w, r, http.StatusInternalServerError, "account", d)
			return
		}
		g.renderCodes(w, r, u, codes, true)
		return
	}
	d = g.accountData(r, u)
	d.Keys.Notice = en.name + " is added. You can sign in with it from now on."
	g.render(w, r, http.StatusOK, "account", d)
}

// renderCodes shows recovery codes, the one time they are ever shown.
func (g *Gateway) renderCodes(w http.ResponseWriter, r *http.Request, u auth.User, codes []string, first bool) {
	shown := make([]string, len(codes))
	for i, c := range codes {
		shown[i] = auth.FormatRecoveryCode(c)
	}
	d := pageData{Title: "Recovery codes", Who: displayName(u), Username: u.Username, Admin: u.Admin,
		Codes: shown, FirstKey: first, KeysJS: keysURL}
	g.render(w, r, http.StatusOK, "codes", d)
}

// recheck confirms the signed-in user's current password before a change to
// their account, as a sign-in does and under the same throttle, so a session
// left open on someone else's screen can't be turned into a stolen account.
// It returns a status and what to say, or "" when the password was right.
func (g *Gateway) recheck(r *http.Request, u auth.User, current string) (int, string) {
	ip := g.clientIP(r)
	keys := []string{"user:" + u.Username, "ip:" + ip}
	attempt := fmt.Sprintf("for %s from %s", quoted(u.Username), ip)
	// Taken before the check, as at sign-in, so a burst can't all get in
	// before the first failure counts.
	if d := g.throttle.begin(g.now(), keys...); d > 0 {
		g.activity.failed(EventPasswordFail, "from "+ip, true)
		return http.StatusTooManyRequests, "Too many attempts. Try again in " + waitWords(d) + "."
	}
	g.checks <- struct{}{}
	_, err := g.auth.CheckPassword(u.Username, current) // a confirmation, not a sign-in
	<-g.checks
	if err != nil {
		if !errors.Is(err, auth.ErrBadCredentials) {
			g.throttle.pass(keys...)
			g.lg("err", err).Errorf("gateway: password check: %v", err)
			return http.StatusInternalServerError, "Something went wrong. Try again."
		}
		g.throttle.fail(g.now(), keys...)
		g.activity.failed(EventPasswordFail, attempt, false)
		return http.StatusUnauthorized, "That isn't your current password."
	}
	g.throttle.reset("user:" + u.Username)
	g.throttle.pass("ip:" + ip)
	g.activity.settle(EventPasswordFail, attempt)
	return 0, ""
}

// keysLink is the account page's keys panel, for a message that sends
// someone there.
func (g *Gateway) keysLink() string { return g.portalOrigin + "/account#keys" }
