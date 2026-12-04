package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// An invite from the People page to the invitee signed in, in two browsers:
// what only a browser shows is whether the link's token survives being moved
// into a cookie across the redirect (a cross-site navigation, as from a mail
// app), and whether people.js loads under the CSP. Set OUTPOST_E2E_SHOTS to a
// directory to keep screenshots of the pages.
func TestInviteInABrowser(t *testing.T) {
	chrome := findChrome(t)
	d := startDaemon(t)

	admin, adminErrors := newBrowser(t, chrome)

	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.setupURL),
		chromedp.SendKeys(`input[name="username"]`, adminName, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="confirm"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form[action="/setup"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`li#app-echo`, chromedp.ByQuery),
	))

	var link string
	var copyHidden bool
	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.portal+"/people"),
		chromedp.WaitVisible(`#invite`, chromedp.ByQuery),
		// With only the admin here, the invite form starts open.
		chromedp.WaitVisible(`#inv-name`, chromedp.ByQuery),
		chromedp.SendKeys(`#inv-name`, "Jo Bloggs", chromedp.ByQuery),
		chromedp.SendKeys(`#inv-groups`, "family", chromedp.ByQuery),
		chromedp.Submit(`#inv-name`, chromedp.ByQuery),
		chromedp.WaitVisible(`#issued-url`, chromedp.ByQuery),
		chromedp.Value(`#issued-url`, &link, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector('button[data-copy="issued-url"]').hidden`, &copyHidden),
	))
	shot(t, admin, "people-issued")
	if !strings.HasPrefix(link, d.portal+"/welcome?t=") {
		t.Fatalf("invite link = %q", link)
	}
	if copyHidden {
		t.Error("people.js didn't show the copy button")
	}

	// The invitee, in a browser of their own, opens the link from outside.
	jo, joErrors := newBrowser(t, chrome)
	var location, heading string
	must(t, chromedp.Run(jo,
		chromedp.Navigate(link),
		chromedp.WaitVisible(`#link-title`, chromedp.ByQuery),
		chromedp.Location(&location),
		chromedp.Text(`#link-title`, &heading, chromedp.ByQuery),
	))
	shot(t, jo, "welcome")
	if location != d.portal+"/welcome" {
		t.Errorf("after opening the link the address is %q; want the token gone from it", location)
	}
	if heading != "Welcome, Jo Bloggs" {
		t.Errorf("heading = %q", heading)
	}
	must(t, chromedp.Run(jo,
		chromedp.SendKeys(`input[name="password"]`, "my own good password", chromedp.ByQuery),
		chromedp.SendKeys(`input[name="confirm"]`, "my own good password", chromedp.ByQuery),
		chromedp.Submit(`input[name="password"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`li#app-echo`, chromedp.ByQuery),
	))

	// The admin's list shows them as active now.
	var meta string
	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.portal+"/people"),
		chromedp.Text(`#p-jo\.bloggs .meta`, &meta, chromedp.ByQuery),
	))
	shot(t, admin, "people-list")
	if !strings.Contains(meta, "Last signed in") || !strings.Contains(meta, "family") {
		t.Errorf("Jo's row after accepting: %q", meta)
	}

	for who, l := range map[string]*errorLog{"admin": adminErrors, "invitee": joErrors} {
		var errs []string
		for _, e := range l.all() {
			// Chrome asks for one, and the portal has none.
			if !strings.Contains(e, "/favicon.ico") {
				errs = append(errs, e)
			}
		}
		if len(errs) > 0 {
			t.Errorf("the %s's browser reported errors:\n%s", who, strings.Join(errs, "\n"))
		}
	}
}

// shot keeps a full-page screenshot when OUTPOST_E2E_SHOTS names a directory.
func shot(t *testing.T, ctx context.Context, name string) {
	t.Helper()
	dir := os.Getenv("OUTPOST_E2E_SHOTS")
	if dir == "" {
		return
	}
	var buf []byte
	if err := chromedp.Run(ctx, chromedp.FullScreenshot(&buf, 90)); err != nil {
		t.Logf("screenshot %s: %v", name, err)
		return
	}
	must(t, os.WriteFile(filepath.Join(dir, name+".png"), buf, 0o644))
}
