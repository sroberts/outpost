package gateway

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/theme"
)

func useTheme(t *testing.T, h *harness, name, mode string) theme.Theme {
	t.Helper()
	th, err := theme.Resolve(name, mode, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.g.theme = newThemeFiles(th)
	return th
}

// The theme is on every host, the portal's and each app's, so an app links it
// from its own origin, and nobody needs to be signed in to have it: the
// sign-in page needs it first.
func TestTheme_ServedOnEveryHostToAnyone(t *testing.T) {
	h := newHarness(t)
	th := useTheme(t, h, "paper", theme.ModeAuto)
	for _, host := range []string{portal, yarr} {
		resp := h.get(h.client(false), host+themeCSSPath)
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", host, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
			t.Errorf("%s: Content-Type %q", host, ct)
		}
		if string(body) != th.CSS() {
			t.Errorf("%s: body isn't the theme's CSS:\n%s", host, body)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control %q; an unversioned link must revalidate", host, cc)
		}

		resp = h.get(h.client(false), host+themeJSONPath)
		body, _ = io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != string(th.JSON()) {
			t.Errorf("%s: JSON status %d, body %s", host, resp.StatusCode, body)
		}
	}
}

func TestTheme_RevalidatesByETag(t *testing.T) {
	h := newHarness(t)
	useTheme(t, h, "ledger", "")
	resp := h.get(h.client(false), yarr+themeCSSPath)
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	again := h.get(h.client(false), yarr+themeCSSPath, "If-None-Match", etag)
	if again.StatusCode != http.StatusNotModified {
		t.Errorf("status %d; want 304", again.StatusCode)
	}
	// The portal links it by hash, which names these bytes for good.
	pinned := h.get(h.client(false), portal+h.g.theme.cssURL)
	if cc := pinned.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control %q for the hashed link", cc)
	}
}

// A signed-in request reaches the app with the theme named; a client can't
// name one of its own, since every inbound X-Outpost-* header goes.
func TestTheme_HeaderOnProxiedRequests(t *testing.T) {
	h := newHarness(t)
	useTheme(t, h, "terminal", "")
	h.addUser(auth.User{Username: "alice"})
	c := h.client(true)
	backendSaw(t, h.login(c, "alice", "yarr", "/"))

	got := backendSaw(t, h.get(c, yarr+"/x", ThemeHeader, "evil; mode=light"))
	if v := got.Header.Get(ThemeHeader); v != "terminal; mode=dark" {
		t.Errorf("%s = %q; want terminal; mode=dark", ThemeHeader, v)
	}
	if n := len(got.Header.Values(ThemeHeader)); n != 1 {
		t.Errorf("%d %s headers reached the app", n, ThemeHeader)
	}
}

// Without a theme set the gateway serves the default, which is the portal's
// own palette.
func TestTheme_DefaultsToNight(t *testing.T) {
	h := newHarness(t)
	body, _ := io.ReadAll(h.get(h.client(false), portal+themeCSSPath).Body)
	if !strings.Contains(string(body), "--op-bg: #141a21;") || strings.Contains(string(body), "@media") {
		t.Errorf("default theme CSS:\n%s", body)
	}
}

func TestTheme_RefusesWrites(t *testing.T) {
	h := newHarness(t)
	req, _ := http.NewRequest(http.MethodPost, yarr+themeCSSPath, nil)
	resp, err := h.client(false).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status %d; want 405", resp.StatusCode)
	}
}

// The portal wears the theme too: its pages link the theme ahead of their own
// stylesheet, and tell the browser which appearances they have.
func TestTheme_PortalPagesLinkIt(t *testing.T) {
	h := newHarness(t)
	useTheme(t, h, "paper", theme.ModeAuto)
	body, _ := io.ReadAll(h.get(h.client(false), portal+"/login").Body)
	page := string(body)
	themeAt, cssAt := strings.Index(page, h.g.theme.cssURL), strings.Index(page, cssURL)
	if themeAt < 0 || cssAt < 0 || themeAt > cssAt {
		t.Errorf("theme linked at %d, portal.css at %d; want the theme first", themeAt, cssAt)
	}
	if !strings.Contains(page, `<meta name="color-scheme" content="light dark">`) {
		t.Error("an auto theme doesn't offer both appearances")
	}
	if !strings.Contains(page, `content="#1c1e22" media="(prefers-color-scheme: dark)"`) {
		t.Error("no dark theme-color")
	}

	useTheme(t, h, "night", "")
	body, _ = io.ReadAll(h.get(h.client(false), portal+"/login").Body)
	if !strings.Contains(string(body), `<meta name="color-scheme" content="dark">`) || !strings.Contains(string(body), `<meta name="theme-color" content="#141a21">`) {
		t.Error("the default theme's page isn't night, as it always was")
	}
}
