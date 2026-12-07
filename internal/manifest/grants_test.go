package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadGrants(t *testing.T, body string) *Service {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "services")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "app.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

const grantsBase = `
runtime = "process"
binary  = "/usr/bin/true"
port    = 9400
storage = "/tmp/app"
tailscale_name = "app"
`

// A manifest declares the secrets, mail and AI an app is given.
func TestGrants_Parse(t *testing.T) {
	svc := loadGrants(t, grantsBase+`
secrets = ["openai-key", "sentry.dsn"]

[mail]
send = true

[ai]
llm = true
`)
	if !reflect.DeepEqual(svc.Secrets, []string{"openai-key", "sentry.dsn"}) || !svc.Mail.Send || !svc.AI.LLM || svc.AI.System1 {
		t.Errorf("grants = %v %+v %+v", svc.Secrets, svc.Mail, svc.AI)
	}
	if errs := svc.validateWith(DefaultOptions()); len(errs) != 0 {
		t.Errorf("valid grants refused: %v", errs)
	}
	if keys := svc.UnknownKeys(); len(keys) != 0 {
		t.Errorf("unknown keys = %q; want none", keys)
	}
}

// Secret names follow the secrets store's rule, once each.
func TestGrants_BadSecretNames(t *testing.T) {
	for _, list := range []string{`["OpenAI"]`, `["a b"]`, `[""]`, `["k", "k"]`} {
		svc := loadGrants(t, grantsBase+"secrets = "+list+"\n")
		if errs := svc.validateWith(DefaultOptions()); len(errs) == 0 {
			t.Errorf("secrets = %s was accepted", list)
		}
	}
}

// Keys no field takes are kept, so the daemon can say so: a misspelt one
// would otherwise do nothing and say nothing.
func TestUnknownKeys(t *testing.T) {
	svc := loadGrants(t, grantsBase+`
funel = true

[mail]
sends = true
`)
	got := strings.Join(svc.UnknownKeys(), ",")
	if got != "funel,mail.sends" {
		t.Errorf("unknown keys = %q; want funel and mail.sends", got)
	}
}
