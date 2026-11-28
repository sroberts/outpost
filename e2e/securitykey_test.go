package e2e

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/webauthn"
	"github.com/chromedp/chromedp"
)

// A security key from enrolment to sign-in, through the browser's own
// WebAuthn and a virtual authenticator: what only a browser shows is whether
// keys.js, the CSP and the relying party's origin hold up together. It runs
// on http://localhost, a secure context, because Chrome refuses WebAuthn on a
// page whose certificate it had to be told to ignore.
func TestSecurityKeyInABrowser(t *testing.T) {
	chrome := findChrome(t)
	d := startLocalDaemon(t)

	ctx, browserErrors := newBrowser(t, chrome)
	run := func(what string, actions ...chromedp.Action) {
		t.Helper()
		if err := chromedp.Run(ctx, actions...); err != nil {
			t.Fatalf("%s: %v\ndaemon log:\n%s", what, err, d.log())
		}
	}
	run("plug in a virtual key",
		chromedp.Navigate("about:blank"),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if err := webauthn.Enable().WithEnableUI(false).Do(ctx); err != nil {
				return err
			}
			_, err := webauthn.AddVirtualAuthenticator(&webauthn.VirtualAuthenticatorOptions{
				Protocol:                    webauthn.AuthenticatorProtocolCtap2,
				Transport:                   webauthn.AuthenticatorTransportUsb,
				HasResidentKey:              true,
				HasUserVerification:         true,
				IsUserVerified:              true,
				AutomaticPresenceSimulation: true,
			}).Do(ctx)
			return err
		}),
	)

	run("create the first admin",
		chromedp.Navigate(d.setupURL),
		chromedp.SendKeys(`input[name="username"]`, adminName, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="confirm"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form[action="/setup"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`nav.acct`, chromedp.ByQuery),
	)

	var codes []string
	run("add a key on the account page",
		chromedp.Navigate(d.portal+"/account#keys"),
		chromedp.SendKeys(`form[data-keys="create"] input[name="name"]`, "Virtual key", chromedp.ByQuery),
		chromedp.SendKeys(`form[data-keys="create"] input[name="current"]`, adminPassword, chromedp.ByQuery),
		chromedp.Click(`form[data-keys="create"] button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`ol.codes`, chromedp.ByQuery),
		chromedp.Evaluate(`Array.from(document.querySelectorAll("ol.codes code")).map(c => c.textContent)`, &codes),
	)
	if len(codes) != 10 {
		t.Fatalf("the first key came with %d recovery codes; want 10", len(codes))
	}

	var location string
	run("sign out, then in with the password and the key",
		chromedp.Navigate(d.portal+"/account"),
		chromedp.WaitVisible(`#keys .device-name`, chromedp.ByQuery),
		chromedp.Submit(`form[action="/logout"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`form[action="/login"]`, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="username"]`, adminName, chromedp.ByQuery),
		chromedp.SendKeys(`input[name="password"]`, adminPassword, chromedp.ByQuery),
		chromedp.Submit(`form[action="/login"]`, chromedp.ByQuery),
		// keys.js answers the challenge as the page opens; the virtual key
		// is touched at once, and the catalog follows.
		chromedp.WaitVisible(`nav.acct`, chromedp.ByQuery),
		chromedp.Location(&location),
	)
	if location != d.portal+"/" {
		t.Errorf("after the key the browser is at %s; want %s/", location, d.portal)
	}
	var used string
	run("the account page says the key was used",
		chromedp.Navigate(d.portal+"/account"),
		chromedp.Text(`#keys .device-meta`, &used, chromedp.ByQuery),
	)
	if !strings.Contains(used, "Last used") {
		t.Errorf("key row says %q; want when it was last used", used)
	}

	var errs []string
	for _, e := range browserErrors.all() {
		// Chrome asks for one over plain http, and the portal has none.
		if !strings.Contains(e, "/favicon.ico") {
			errs = append(errs, e)
		}
	}
	if len(errs) > 0 {
		t.Errorf("the browser reported errors on Outpost's pages:\n%s", strings.Join(errs, "\n"))
	}
}

// startLocalDaemon is an `outpost serve` with the portal at
// http://localhost:<port> and no services, in a fresh home.
func startLocalDaemon(t *testing.T) *daemon {
	t.Helper()
	home, err := os.MkdirTemp("", "ope2e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) }) // a leftover temp dir is harmless
	bin := filepath.Join(home, "bin")
	outpost := build(t, bin, "outpost", "github.com/sroberts/outpost/cmd/outpost", "..")

	d := &daemon{home: home, bin: bin, port: freePort(t)}
	d.portal = fmt.Sprintf("http://localhost:%d", d.port)
	must(t, os.MkdirAll(filepath.Join(home, "services"), 0o700))
	must(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(fmt.Sprintf(`
[tailscale]
enabled = false

[gateway]
enabled = true
listen = "127.0.0.1:%d"
public_url = %q

# Ports of their own, so a daemon already running here doesn't hold them.
[ai]
listen = "127.0.0.1:%d"

[mail]
listen = "127.0.0.1:%d"
`, d.port, d.portal, freePort(t), freePort(t))), 0o600))

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, outpost, "--home", home, "serve")
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 15 * time.Second
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	cmd.Stderr = cmd.Stdout
	must(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait() // the daemon exits non-zero on a signal; its log is what matters
		if t.Failed() {
			t.Logf("daemon log:\n%s", d.log())
		}
	})

	setupRe := regexp.MustCompile(`create the first admin at (\S+)`)
	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stdout)
		var once sync.Once
		for sc.Scan() {
			line := sc.Text()
			d.mu.Lock()
			d.out.WriteString(line + "\n")
			if m := setupRe.FindStringSubmatch(line); m != nil {
				d.setupURL = m[1]
				once.Do(func() { close(ready) })
			}
			d.mu.Unlock()
		}
		_, _ = io.Copy(io.Discard, stdout) // drain whatever is left so the daemon never blocks on a write
	}()
	select {
	case <-ready:
	case <-time.After(60 * time.Second):
		t.Fatalf("the daemon didn't print a setup link within a minute:\n%s", d.log())
	}
	return d
}
