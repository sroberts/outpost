package e2e

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// A usage panel open while an action runs is open again after poll.js's
// reload brings the row back (#225): the figures refresh, and the admin
// reading them isn't shut out of them.
func TestUsagePanelSurvivesTheActionReload(t *testing.T) {
	chrome := findChrome(t)
	d := startDaemon(t)
	ctx, _ := newBrowser(t, chrome)
	must(t, chromedp.Run(ctx,
		chromedp.Navigate(d.setupURL),
		chromedp.SendKeys(`input[name="username"]`, adminName, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="confirm"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form[action="/setup"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`li#app-echo`, chromedp.ByQuery),
	))
	// One wait for the row to show up here has hung on CI until the test's
	// two-minute timeout, with echo started and the admin made, and it hasn't
	// been reproduced. Each look is a fresh load with its own timeout, so a
	// load that goes wrong is tried again, and a row that never comes up is
	// reported as it stood.
	deadline := time.Now().Add(30 * time.Second)
	for {
		var up bool
		var row string
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := chromedp.Run(lctx, chromedp.Navigate(d.portal+"/"),
			chromedp.Evaluate(`!!document.querySelector("li#app-echo.up a.name.go")`, &up),
			chromedp.Evaluate(`location.href + " " + ((document.getElementById("app-echo") || {}).outerHTML || "no echo row")`, &row))
		cancel()
		if err == nil && up {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("echo's row never showed it up: %v %s", err, row)
		}
		time.Sleep(time.Second)
	}

	// Usage needs a sample or two before the row offers a panel.
	deadline = time.Now().Add(30 * time.Second)
	for {
		var has bool
		must(t, chromedp.Run(ctx, chromedp.Navigate(d.portal+"/"),
			chromedp.Evaluate(`!!document.querySelector("li#app-echo details.stats")`, &has)))
		if has {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("echo's row never offered a usage panel")
		}
		time.Sleep(time.Second)
	}

	// An action under way, as the row shows one, with the panel open, and
	// the page's own poll.js loaded quickly: a real restart is over before
	// a panel can be opened. The reload is poll.js's own.
	var before string
	must(t, chromedp.Run(ctx,
		chromedp.Click(`li#app-echo details.stats > summary`, chromedp.ByQuery),
		chromedp.Evaluate(`(function () {
			document.getElementById("app-echo").classList.add("busy");
			window.__before = String(Math.random());
			var s = document.createElement("script");
			s.src = "/.outpost/static/poll.js";
			s.dataset.every = "0.2";
			document.body.appendChild(s);
			return window.__before;
		})()`, &before),
	))
	deadline = time.Now().Add(10 * time.Second)
	for {
		var same bool
		_ = chromedp.Run(ctx, chromedp.Evaluate(`window.__before === `+strconv.Quote(before), &same))
		if !same {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("poll.js never reloaded the page")
		}
		time.Sleep(100 * time.Millisecond)
	}
	must(t, chromedp.Run(ctx, chromedp.WaitVisible(`li#app-echo details.stats > summary`, chromedp.ByQuery)))

	var open bool
	must(t, chromedp.Run(ctx, chromedp.Evaluate(`!!document.querySelector("li#app-echo details.stats[open]")`, &open)))
	if !open {
		t.Error("the usage panel was closed by the reload")
	}
}
