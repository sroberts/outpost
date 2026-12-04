package gateway

import (
	"io"
	"net/http"
	"net/url"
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
	h.g.setTheme(th)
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
	pinned := h.get(h.client(false), portal+h.g.currentTheme().cssURL)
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
	if !strings.Contains(string(body), "--op-bg: #141a21;") || strings.Contains(string(body), "prefers-color-scheme") {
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
	themeAt, cssAt := strings.Index(page, h.g.currentTheme().cssURL), strings.Index(page, cssURL)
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

// fakeThemes stands in for the daemon's themeChoice.
type fakeThemes struct {
	picked     bool
	name, mode string
	by         string
}

func (f *fakeThemes) Choose(name, mode, by string) (theme.Theme, error) {
	t, err := theme.Resolve(name, mode, nil, nil)
	if err != nil {
		return t, err
	}
	f.picked, f.name, f.mode, f.by = true, name, mode, by
	return t, nil
}

func (f *fakeThemes) Reset() (theme.Theme, error) {
	f.picked = false
	return theme.Default(), nil
}

func (f *fakeThemes) FromPortal() (string, bool) { return f.mode, f.picked }

func themeHarness(t *testing.T) (*harness, *fakeThemes, *http.Client) {
	t.Helper()
	h := newHarness(t)
	f := &fakeThemes{}
	h.g.themes = f
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "alice"})
	c := h.client(false)
	h.login(c, "root", "", "/")
	return h, f, c
}

// An admin's pick is served at once, on the portal and on every app's host,
// with no restart, and lands in the activity feed.
func TestThemePage_PickTakesEffectAtOnce(t *testing.T) {
	h, f, c := themeHarness(t)
	page, _ := io.ReadAll(h.get(c, portal+"/theme").Body)
	if !strings.Contains(string(page), `value="night" checked`) || !strings.Contains(string(page), swatchURL) {
		t.Fatalf("the page doesn't show night in use, or lacks its previews:\n%s", page)
	}

	resp := h.post(c, portal+"/theme", portal, url.Values{"action": {"choose"}, "name": {"terminal"}, "mode": {"light"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/theme?done=saved" {
		t.Fatalf("status %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if f.name != "terminal" || f.mode != "light" || f.by != "root" {
		t.Errorf("kept %+v", f)
	}
	css, _ := io.ReadAll(h.get(h.client(false), yarr+themeCSSPath).Body)
	if !strings.Contains(string(css), `"terminal", mode light`) {
		t.Errorf("an app's host still serves:\n%s", css)
	}

	resp = h.post(c, portal+"/theme", portal, url.Values{"action": {"reset"}})
	if resp.Header.Get("Location") != "/theme?done=reset" || f.picked {
		t.Errorf("reset: %q, picked %v", resp.Header.Get("Location"), f.picked)
	}
	css, _ = io.ReadAll(h.get(h.client(false), portal+themeCSSPath).Body)
	if !strings.Contains(string(css), `"night"`) {
		t.Errorf("after a reset the portal serves:\n%s", css)
	}
}

func TestThemePage_RefusesABadPick(t *testing.T) {
	h, f, c := themeHarness(t)
	resp := h.post(c, portal+"/theme", portal, url.Values{"action": {"choose"}, "name": {"nope"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d; want 400", resp.StatusCode)
	}
	if f.picked || h.g.currentTheme().t.Name != "night" {
		t.Error("a bad pick changed the theme")
	}
}

func TestThemePage_AdminsOnly(t *testing.T) {
	h, f, _ := themeHarness(t)
	c := h.client(false)
	h.login(c, "alice", "", "/")
	if resp := h.get(c, portal+"/theme"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("GET status %d; want 403", resp.StatusCode)
	}
	h.post(c, portal+"/theme", portal, url.Values{"action": {"choose"}, "name": {"paper"}})
	if f.picked {
		t.Error("a non-admin's pick was kept")
	}
}

func TestThemePage_RefusesCrossOrigin(t *testing.T) {
	h, f, c := themeHarness(t)
	h.post(c, portal+"/theme", "https://evil.example", url.Values{"action": {"choose"}, "name": {"paper"}})
	if f.picked {
		t.Error("a cross-origin pick was kept")
	}
}

// Without a chooser there's no page, and no link to one.
func TestThemePage_AbsentWithoutAChooser(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	c := h.client(false)
	h.login(c, "root", "", "/")
	if resp := h.get(c, portal+"/theme"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("status %d; want 404", resp.StatusCode)
	}
	body, _ := io.ReadAll(h.get(c, portal+"/").Body)
	if strings.Contains(string(body), `href="/theme"`) {
		t.Error("the places list links a page that isn't there")
	}
}

// The sign-in plate is a night scene: a page in a light rendition shows the
// lamp instead, and under auto the stylesheet decides by the device.
func TestTheme_SignInByDay(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct{ name, mode, want string }{
		{"night", "", `<main class="door">`},
		{"paper", theme.ModeLight, `<main class="door by-day">`},
		{"paper", theme.ModeAuto, `<main class="door by-device">`},
		{"terminal", theme.ModeDark, `<main class="door">`},
	} {
		useTheme(t, h, c.name, c.mode)
		body, _ := io.ReadAll(h.get(h.client(false), portal+"/login").Body)
		if !strings.Contains(string(body), c.want) {
			t.Errorf("%s/%s: sign-in page lacks %s", c.name, c.mode, c.want)
		}
	}
}
