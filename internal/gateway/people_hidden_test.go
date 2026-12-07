package gateway

import (
	"strings"
	"testing"
)

// The issued-link panel's Send and Copy pills start hidden, and people.js
// shows each only where the browser can do it. .pill sets a display, which
// beats the hidden attribute's own, so without a rule putting [hidden] back
// a browser with no share sheet shows a Send button that does nothing.
func TestPortalCSS_IssuedPillsHonourHidden(t *testing.T) {
	b, err := assets.ReadFile("static/portal.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	if !strings.Contains(css, ".issued .pill[hidden] { display: none; }") {
		t.Error("portal.css lets .pill's display override [hidden] on the issued-link panel")
	}
}
