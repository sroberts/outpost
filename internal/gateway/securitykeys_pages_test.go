package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// The recovery codes page reads the same without script: Copy all and Print
// are in a container hidden until keys.js, which the page loads, shows it.
func TestSecurityKeys_CodesPageActionsNeedTheScript(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	b := body(t, h.enrol(h.signedIn("alice"), h.newKey(), "key"))
	if n := len(codeItem.FindAllString(b, -1)); n != auth.RecoveryCodeCount {
		t.Fatalf("%d codes on the page", n)
	}
	for _, want := range []string{
		`<div class="codes-actions" data-codes-actions hidden>`,
		`<button class="plain" type="button" data-copy-codes hidden>Copy all</button>`,
		`<button class="plain" type="button" data-print-codes>Print</button>`,
		`<p class="hint" data-copied role="status"></p>`,
		`<script src="` + keysURL + `" defer></script>`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("codes page lacks %s:\n%s", want, b)
		}
	}
	if strings.Contains(b, "onclick") {
		t.Error("an inline handler, which the CSP refuses")
	}
}

// The key page and the add form each have a polite, empty line for "Waiting
// for your key…", and the add form's hint comes before its button.
func TestSecurityKeys_WaitingLineAndHintOrder(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.signedIn("alice")
	resp := h.get(c, portal+"/account")
	b := body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("account = %d", resp.StatusCode)
	}
	wait := `<p class="hint key-wait" data-key-wait role="status"></p>`
	if !strings.Contains(b, wait) {
		t.Errorf("add form has no waiting line:\n%s", b)
	}
	if i, j := strings.Index(b, "Your browser asks next"), strings.Index(b, `Add security key</button>`); i < 0 || j < 0 || i > j {
		t.Errorf("the hint doesn't come before the Add button:\n%s", b)
	}

	h.enrol(c, h.newKey(), "key")
	other := h.client(false)
	h.passwordStep(other, "alice", "")
	resp = h.get(other, portal+keyLoginPath)
	if b := body(t, resp); !strings.Contains(b, wait) {
		t.Errorf("key page has no waiting line:\n%s", b)
	}
}
