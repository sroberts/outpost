package gateway

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// A refused change on the account page comes back inside the confirm it was
// made from, opened, on that confirm's own password field, not on another
// form's.
func TestSecurityKeys_ErrorShowsBesideItsForm(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.signedIn("alice")
	if resp := h.enrol(c, h.newKey(), "YubiKey 5C"); resp.StatusCode != http.StatusOK {
		t.Fatalf("enrol = %d", resp.StatusCode)
	}
	keys, err := h.store.SecurityKeys("alice")
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	id := strconv.FormatInt(keys[0].ID, 10)

	resp := h.post(c, portal+"/account", portal, url.Values{"action": {"key-remove"}, "id": {id}, "current": {"not the password"}})
	b := body(t, resp)
	removeOpen := regexp.MustCompile(`<details class="confirm" name="keys" open><summary class="pill danger"><span>Remove<span class="sr"> YubiKey 5C</span>`)
	if !removeOpen.MatchString(b) {
		t.Errorf("the key's Remove confirm isn't open with the error:\n%s", b)
	}
	if strings.Count(b, `id="keys-error"`) != 1 || strings.Count(b, `aria-describedby="keys-error"`) != 1 {
		t.Errorf("want one error, described on one field:\n%s", b)
	}
	if i, j := strings.Index(b, `value="key-remove"`), strings.Index(b, `aria-invalid="true"`); j < i || j > strings.Index(b, `Remove YubiKey 5C</button>`) {
		t.Errorf("the invalid field isn't the Remove form's password:\n%s", b)
	}
	if strings.Contains(b, `id="keys-add-error" data-key-status role="alert">`) {
		t.Errorf("the add form shows the Remove error too:\n%s", b)
	}

	resp = h.post(c, portal+"/account", portal, url.Values{"action": {"codes-new"}, "current": {"not the password"}})
	b = body(t, resp)
	if !strings.Contains(b, `<details class="confirm" name="keys" open><summary class="pill"><span>New recovery codes<span aria-hidden="true">…</span>`) {
		t.Errorf("New recovery codes isn't open with the error:\n%s", b)
	}
}
