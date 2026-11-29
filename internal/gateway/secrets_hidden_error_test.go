package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A new secret whose second binding is refused is left bound to the first
// app by name, so it isn't one of this page's rows; the refusal must still
// be shown rather than cleared as if its row had it.
func TestSecretsPage_RefusalForAnUnlistedSecretIsShown(t *testing.T) {
	h, st := secretsHarness(t)
	c := h.client(true)
	h.login(c, "root", "", "/")

	if _, err := st.Create("a", "SAME", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Bind("a", "yarr"); err != nil {
		t.Fatal(err)
	}
	resp := h.post(c, portal+"/secrets", portal, url.Values{
		"action": {"create"}, "name": {"b"}, "env": {"SAME"}, "value": {"2"}, "app": {"sous", "yarr"},
	})
	b := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(b, "already gets SAME from secret a") {
		t.Errorf("the refused binding isn't reported: %d\n%s", resp.StatusCode, b)
	}
}
