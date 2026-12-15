package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// The connect page checks an app's MCP endpoint, then makes a token and the
// setup to paste, checked with that token through a real daemon (#106).
func TestConnectAnAssistantInABrowser(t *testing.T) {
	chrome := findChrome(t)
	d := startDaemon(t)
	admin, adminErrors := newBrowser(t, chrome)

	// A second copy of the echo app, saying where it serves MCP.
	port := freePort(t)
	must(t, os.WriteFile(filepath.Join(d.home, "services", "tools.toml"), []byte(fmt.Sprintf(`
name = "tools"
runtime = "process"
binary = %q
args = ["-port", "%d"]
port = %d
storage = %q
healthcheck = "/up"
mcp_path = "/mcp"
`, filepath.Join(d.bin, "echoapp"), port, port, filepath.Join(d.home, "data", "tools"))), 0o600))
	if out, err := exec.Command(filepath.Join(d.bin, "outpost"), "--home", d.home, "apply").CombinedOutput(); err != nil {
		t.Fatalf("outpost apply: %v\n%s", err, out)
	}
	for deadline := time.Now().Add(time.Minute); d.started("tools") == 0; {
		if time.Now().After(deadline) {
			t.Fatalf("tools didn't start; daemon log:\n%s", d.log())
		}
		time.Sleep(100 * time.Millisecond)
	}

	must(t, chromedp.Run(admin,
		chromedp.Navigate(d.setupURL),
		chromedp.SendKeys(`input[name="username"]`, adminName, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="confirm"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form[action="/setup"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`li#app-echo`, chromedp.ByQuery),
	))

	// The gateway learns of the new app on its next tick.
	var listed bool
	for deadline := time.Now().Add(30 * time.Second); !listed; {
		must(t, chromedp.Run(admin,
			chromedp.Navigate(d.portal+"/connect"),
			chromedp.WaitVisible(`h1`, chromedp.ByQuery),
			chromedp.Evaluate(`!!document.querySelector('form input[name="action"][value="check"]')`, &listed),
		))
		if !listed && time.Now().After(deadline) {
			t.Fatalf("the connect page never listed tools; daemon log:\n%s", d.log())
		}
	}

	var checked string
	must(t, chromedp.Run(admin,
		chromedp.Submit(`form:has(input[name="action"][value="check"])`, chromedp.ByQuery),
		chromedp.WaitVisible(`.device .notice`, chromedp.ByQuery),
		chromedp.Text(`.device .notice`, &checked, chromedp.ByQuery),
	))
	if checked != "Connected: 1 tool." {
		t.Errorf("check said %q", checked)
	}
	shot(t, admin, "connect")

	var result, setup string
	must(t, chromedp.Run(admin,
		chromedp.SendKeys(`form:has(input[name="action"][value="make"]) input[name="current"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form:has(input[name="action"][value="make"])`, chromedp.ByQuery),
		chromedp.WaitVisible(`#setup-code`, chromedp.ByQuery),
		chromedp.Text(`#checks-title + ul .notice`, &result, chromedp.ByQuery),
		chromedp.Text(`#setup-code`, &setup, chromedp.ByQuery),
	))
	if result != "Connected: 1 tool." {
		t.Errorf("the check with the new token said %q", result)
	}
	if want := "claude mcp add --transport http --scope user tools " + d.portal + "/mcp/tools"; !strings.HasPrefix(setup, want) || !strings.Contains(setup, "Bearer opat_") {
		t.Errorf("Claude Code setup = %q", setup)
	}
	shot(t, admin, "connected")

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
