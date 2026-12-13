package e2e

import (
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// Reloading the page that shows an invite link just made shows the same
// link, rather than posting the form again and ending it (#206). Only a
// browser shows this: people.js puts the held URL in the address bar, and a
// reload then has nothing to post.
func TestReloadKeepsTheIssuedLink(t *testing.T) {
	chrome := findChrome(t)
	d := startDaemon(t)
	admin, adminErrors := newBrowser(t, chrome)

	var link, location string
	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.setupURL),
		chromedp.SendKeys(`input[name="username"]`, adminName, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="confirm"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form[action="/setup"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`li#app-echo`, chromedp.ByQuery),
		chromedp.Navigate(d.portal+"/people"),
		chromedp.WaitVisible(`#inv-name`, chromedp.ByQuery),
		chromedp.SendKeys(`#inv-name`, "Jo Bloggs", chromedp.ByQuery),
		chromedp.Submit(`#inv-name`, chromedp.ByQuery),
		chromedp.WaitVisible(`#issued-url`, chromedp.ByQuery),
		chromedp.Value(`#issued-url`, &link, chromedp.ByQuery),
		chromedp.Location(&location),
	))
	if !strings.HasPrefix(link, d.portal+"/welcome?t=") {
		t.Fatalf("invite link = %q", link)
	}
	if !strings.HasPrefix(location, d.portal+"/people?issued=") {
		t.Fatalf("address after inviting = %q; want the held URL", location)
	}

	var again string
	must(t, chromedp.Run(admin,
		chromedp.Reload(),
		chromedp.WaitVisible(`#issued-url`, chromedp.ByQuery),
		chromedp.Value(`#issued-url`, &again, chromedp.ByQuery),
	))
	if again != link {
		t.Errorf("after a reload the link is %q, want the same %q", again, link)
	}
	if errs := adminErrors.all(); len(errs) > 0 {
		var real []string
		for _, e := range errs {
			if !strings.Contains(e, "/favicon.ico") {
				real = append(real, e)
			}
		}
		if len(real) > 0 {
			t.Errorf("the browser reported errors:\n%s", strings.Join(real, "\n"))
		}
	}
}
