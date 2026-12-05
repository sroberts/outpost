package gateway

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
)

// Every cookie the portal sets is one an app's response may not set, under
// http and https alike: a link's token and a sign-in waiting on its key
// included, or an app could plant or clear them.
func TestSessionCookieNames_CoverEveryPortalCookie(t *testing.T) {
	for _, public := range []string{"http://outpost.test", "https://outpost.test"} {
		h := newHarness(t, func(c *config.Gateway) { c.PublicURL = public })
		names := []string{h.g.cookieName, h.g.stateCookieName(), h.g.secondFactorCookieName(),
			h.g.linkCookieName(auth.LinkInvite), h.g.linkCookieName(auth.LinkReset)}
		for _, n := range names {
			if !slices.Contains(sessionCookieNames, n) {
				t.Errorf("%s: an app may set %q", public, n)
			}
		}
	}
}

// An app's response planting a reset link's cookie on the portal loses it.
func TestRemoveSetCookies_DropsLinkCookiesEitherScheme(t *testing.T) {
	hdr := http.Header{"Set-Cookie": {
		"outpost-reset=planted; Domain=outpost.test; Path=/",
		"a=1",
		"__Host-outpost-invite=planted; Path=/; Secure",
	}}
	removeSetCookies(hdr, sessionCookieNames)
	if got := hdr.Values("Set-Cookie"); !slices.Equal(got, []string{"a=1"}) {
		t.Errorf("Set-Cookie = %q; want only a=1", got)
	}
}

// A dead link is nobody's sign-in, and the feed doesn't call it one.
func TestActivity_LinkFailWording(t *testing.T) {
	since := time.Date(2026, 1, 2, 9, 5, 0, 0, time.Local)
	rp := repeat{kind: EventLinkFail, subject: "from ip", since: since, count: 2}
	if got, want := summary(&rp), "2 more dead invite or reset links from ip since 09:05"; got != want {
		t.Errorf("summary = %q; want %q", got, want)
	}
}
