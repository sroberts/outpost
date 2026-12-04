package gateway

import (
	"encoding/json"
	"net/http"
)

// frameJSONPath tells an app what it needs to draw the conventional frame
// (its name, a way home to the portal, who is signed in and a way out)
// without hard-coding Outpost's URLs. Like the theme, it is something an app
// reads and follows; Outpost never draws the frame into an app's pages. See
// outpost-service-spec.md §18.
const frameJSONPath = "/.outpost/frame.json"

// frame is the document at frameJSONPath. Its field names are a contract
// apps depend on: fields may be added, never renamed or removed.
type frame struct {
	Portal framePortal `json:"portal"`
	App    frameApp    `json:"app"`
	// User and SignOut are null for a request with no identity, the same
	// requests that reach the app with no X-Outpost-* headers.
	User    *frameUser    `json:"user"`
	SignOut *frameSignOut `json:"sign_out"`
}

type framePortal struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type frameApp struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// frameUser carries what X-Outpost-User and X-Outpost-Name would, and no
// more: a header needs a name to show, not an email or groups.
type frameUser struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

// frameSignOut is a form to post, not a link: appLogout takes only a
// same-origin POST, so a link elsewhere can't sign anyone out.
type frameSignOut struct {
	URL    string `json:"url"`
	Method string `json:"method"`
}

// serveFrame answers frameJSONPath on an app host. It comes after the
// identity strip, like everything in serveApp, and a request presenting an
// access token never reaches it: serveWithAccessToken refuses the whole of
// reservedPrefix. The user comes from the session cookie alone, and only
// when proxyApp would have sent the same request on with an identity, so
// frame.json never names someone the app itself wouldn't be told about.
//
// Without that, it is still served, with the user null, as theme.json is to
// anyone: a public page or the app's own error page can still link home,
// and what's left (the portal's name and address and the app's title) is
// already on the sign-in page.
func (g *Gateway) serveFrame(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f := frame{
		Portal: framePortal{Name: g.cfg.PortalName(), URL: g.portalLink()},
		App:    frameApp{Name: rt.Name, Title: g.titleOf(rt.Name)},
	}
	if tok, s, u, ok := g.session(r); ok && s.App == rt.Name && !g.mustEnrol(u) && allowed(u, rt) {
		g.touch(tok, s)
		noteUser(r, u.Username)
		f.User = &frameUser{Username: u.Username, Name: u.DisplayName}
		f.SignOut = &frameSignOut{URL: "/.outpost/logout", Method: http.MethodPost}
	}
	body, err := json.Marshal(f)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError) // can't happen: frame is plain data
		return
	}
	h := w.Header()
	// It's per user, so no cache may keep one person's for another, and the
	// browser's own back-forward cache mustn't show it after a sign-out.
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "application/json")
	h.Set("X-Content-Type-Options", "nosniff")
	// No Access-Control-Allow-Origin, unlike theme.json: this names the
	// user, and is for the app's own pages alone.
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body) // a client that hung up has nothing to be told
}
