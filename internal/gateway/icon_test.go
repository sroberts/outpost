package gateway

import (
	"encoding/binary"
	"net/http"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// Every page names a tab icon that reads at 16px, and the portal answers
// /favicon.ico, which browsers ask for whatever a page says, without a
// session (#142).
func TestTabIcon_LinkedAndServedWithoutASession(t *testing.T) {
	h := newHarness(t)
	c := h.client(false)

	page := body(t, h.get(c, portal+"/login"))
	for _, want := range []string{`type="image/svg+xml" href="` + iconSVGURL + `"`, `href="` + faviconURL + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the sign-in page doesn't link %s", want)
		}
	}

	resp := h.get(c, portal+faviconPath)
	ico := []byte(body(t, resp))
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/x-icon" {
		t.Fatalf("favicon.ico: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	// An ICO header: reserved 0, type 1, then how many images: 16, 32 and 48.
	if len(ico) < 6 || binary.LittleEndian.Uint16(ico[2:]) != 1 || binary.LittleEndian.Uint16(ico[4:]) != 3 {
		t.Errorf("favicon.ico isn't an icon of three sizes: % x", ico[:min(len(ico), 6)])
	}

	resp = h.get(c, portal+iconSVGPath)
	if svg := body(t, resp); resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(svg, "<svg") {
		t.Errorf("icon.svg: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

// An app's own /favicon.ico is the app's: only the portal answers it.
func TestTabIcon_AnAppKeepsItsOwnFavicon(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.client(true)
	if resp := h.login(c, "alice", "yarr", "/"); resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status)
	}
	if s := backendSaw(t, h.get(c, yarr+faviconPath)); s.Path != faviconPath {
		t.Errorf("yarr's favicon reached the app as %q", s.Path)
	}
}
