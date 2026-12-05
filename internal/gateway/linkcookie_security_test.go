package gateway

import (
	"net/http"
	"slices"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// An app can't plant the invite or reset link's cookie, under either name,
// so it can't make the next password chosen from a link go to an account of
// its choosing.
func TestRemoveSetCookies_DropsLinkCookies(t *testing.T) {
	g := &Gateway{cookieName: "outpost"}
	gs := &Gateway{cookieName: "__Host-outpost"}
	var planted []string
	for _, p := range []auth.LinkPurpose{auth.LinkInvite, auth.LinkReset} {
		planted = append(planted,
			g.linkCookieName(p)+"=evil; Domain=outpost.test; Path="+linkPath(p),
			gs.linkCookieName(p)+"=evil; Path=/; Secure")
	}
	hdr := http.Header{"Set-Cookie": append(planted, "app=1")}
	removeSetCookies(hdr, sessionCookieNames)
	if got := hdr.Values("Set-Cookie"); !slices.Equal(got, []string{"app=1"}) {
		t.Errorf("Set-Cookie = %q; want only app=1", got)
	}
}
