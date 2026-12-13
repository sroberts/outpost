package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// An invite or reset link made on the People page is held here for a few
// minutes, so a page that shows it can be fetched again (#206). Shown only
// as the answer to the post, a reload would post again, making a new link
// and ending the one the admin may already have sent.
//
// Holding it is the cost: for issuedHoldFor the link can be read again, but
// only with the handle it was held under and the same admin's same sign-in,
// and every page here is no-store. Nothing is written to disk; a restart
// forgets them, and the page then says to make a new one.
const (
	issuedHoldFor = 5 * time.Minute
	issuedHoldMax = 64 // more than any admin makes in five minutes
)

type issuedHold struct {
	mu sync.Mutex
	m  map[string]heldIssued
}

type heldIssued struct {
	view    issuedView
	admin   string
	session [32]byte // the sign-in's cookie, hashed
	until   time.Time
}

// showIssued answers the post with iv, held so that the page's script can
// put a URL that shows it again in the address bar: a reload then fetches
// that rather than posting again. Without script, or if it can't be held,
// the page is as it always was.
func (g *Gateway) showIssued(w http.ResponseWriter, r *http.Request, by auth.User, iv *issuedView) {
	g.holdIssued(r, by, iv)
	g.renderPeople(w, r, by, http.StatusOK, peopleView{Issued: iv})
}

// holdIssued holds iv and sets its Held. Held is set before the copy is
// taken, so the page fetched again from it says what a reload does there.
func (g *Gateway) holdIssued(r *http.Request, by auth.User, iv *issuedView) {
	c, err := r.Cookie(g.cookieName)
	if err != nil || c.Value == "" {
		return
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return
	}
	handle := base64.RawURLEncoding.EncodeToString(b[:])
	now := g.now()

	h := &g.issuedHold
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[string]heldIssued{}
	}
	for k, e := range h.m {
		// A newer link for the same person ends the one held before it, so
		// a stale page can't show a link that no longer works.
		if !now.Before(e.until) || e.view.Username == iv.Username {
			delete(h.m, k)
		}
	}
	if len(h.m) >= issuedHoldMax {
		return
	}
	iv.Held = peoplePath + "?" + url.Values{"issued": {handle}}.Encode() + "#issued"
	h.m[handle] = heldIssued{view: *iv, admin: by.Username, session: sha256.Sum256([]byte(c.Value)), until: now.Add(issuedHoldFor)}
}

// heldIssuedFor is the link held under handle for this admin's sign-in, or
// nil if there's none: expired, never made, or someone else's.
func (g *Gateway) heldIssuedFor(r *http.Request, by auth.User, handle string) *issuedView {
	c, err := r.Cookie(g.cookieName)
	if err != nil || c.Value == "" || handle == "" {
		return nil
	}
	session := sha256.Sum256([]byte(c.Value))
	h := &g.issuedHold
	h.mu.Lock()
	e, ok := h.m[handle]
	h.mu.Unlock()
	if !ok || !g.now().Before(e.until) || e.admin != by.Username ||
		subtle.ConstantTimeCompare(e.session[:], session[:]) != 1 {
		return nil
	}
	// Nor once it can't be used: they've been removed or disabled, or have
	// accepted the invite. (A used reset link can't be told from here; it
	// goes with the hold.)
	p, err := g.auth.GetUser(e.view.Username)
	if err != nil || p.Disabled || (!e.view.Reset && p.HasPassword) {
		return nil
	}
	v := e.view
	return &v
}
