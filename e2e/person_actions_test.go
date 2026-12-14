package e2e

import (
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// A person's page makes their links itself, and the account page asks for
// the password only once the email typed is a new one (#216, #221).
func TestPersonPageActionsInABrowser(t *testing.T) {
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

	var hiddenAtFirst, hiddenAfter bool
	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.portal+"/account"),
		chromedp.WaitVisible(`#details-email`, chromedp.ByQuery),
		chromedp.Evaluate(`document.getElementById('details-current').offsetParent === null`, &hiddenAtFirst),
		chromedp.SendKeys(`#details-email`, "me@example.com", chromedp.ByQuery),
		chromedp.Evaluate(`document.getElementById('details-current').offsetParent === null`, &hiddenAfter),
	))
	if !hiddenAtFirst || hiddenAfter {
		t.Errorf("current password hidden before typing an email %v, after %v; want hidden then shown", hiddenAtFirst, hiddenAfter)
	}

	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.portal+"/people"),
		chromedp.WaitVisible(`#inv-name`, chromedp.ByQuery),
		chromedp.SendKeys(`#inv-name`, "Jo Bloggs", chromedp.ByQuery),
		chromedp.Submit(`#inv-name`, chromedp.ByQuery),
		chromedp.WaitVisible(`#issued-url`, chromedp.ByQuery),
		chromedp.Navigate(d.portal+"/people/jo.bloggs"),
		chromedp.WaitVisible(`#details`, chromedp.ByQuery),
	))
	shot(t, admin, "person-page")

	var link, done string
	must(t, chromedp.Run(admin,
		chromedp.Click(`#password summary`, chromedp.ByQuery),
		chromedp.Submit(`#password form input[name="action"][value="invite"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#issued-url`, chromedp.ByQuery),
		chromedp.Value(`#issued-url`, &link, chromedp.ByQuery),
		chromedp.AttributeValue(`.issued .onward a`, "href", &done, nil, chromedp.ByQuery),
	))
	if !strings.HasPrefix(link, d.portal+"/welcome?t=") {
		t.Errorf("invite link from Jo's page = %q", link)
	}
	if done != "/people/jo.bloggs" {
		t.Errorf("Done goes to %q; want Jo's page", done)
	}

	var errs []string
	for _, e := range adminErrors.all() {
		if !strings.Contains(e, "/favicon.ico") {
			errs = append(errs, e)
		}
	}
	if len(errs) > 0 {
		t.Errorf("the browser reported errors:\n%s", strings.Join(errs, "\n"))
	}
}
