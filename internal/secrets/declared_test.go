package secrets

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A service's manifest asking for a secret gives it the secret; an admin
// unbinding it refuses it over the manifest, through applies and a reopen,
// and binding it again undoes that.
func TestDeclared_ManifestBindsAndAdminWins(t *testing.T) {
	s, dir := openTest(t)
	need(t)(s.Create("openai-key", "OPENAI_API_KEY", "sk-1"))

	if warns := s.SetDeclared(map[string][]string{"tasking": {"openai-key", "nope"}}); len(warns) != 1 || !strings.Contains(warns[0], "nope") {
		t.Errorf("warnings = %q; want one about the missing secret", warns)
	}
	if vars, _ := s.Resolve("tasking"); vars["OPENAI_API_KEY"] != "sk-1" {
		t.Fatalf("tasking's vars = %v; want the declared secret", vars)
	}
	sec, _ := s.Get("openai-key")
	if !reflect.DeepEqual(sec.Services, []string{"tasking"}) || !reflect.DeepEqual(sec.FromManifest, []string{"tasking"}) {
		t.Errorf("secret = %+v; want tasking listed, from its manifest", sec)
	}
	_, revBefore := s.Resolve("tasking")

	need(t)(s.Unbind("openai-key", "tasking"))
	if vars, rev := s.Resolve("tasking"); len(vars) != 0 || rev == revBefore {
		t.Errorf("after the admin unbinds: %v, rev %q; want nothing, and a new revision so it restarts", vars, rev)
	}
	s.SetDeclared(map[string][]string{"tasking": {"openai-key"}})
	if vars, _ := s.Resolve("tasking"); len(vars) != 0 {
		t.Error("the next apply gave back a secret the admin took away")
	}

	// The refusal is kept on disk.
	s.Close()
	s, err := Open(filepath.Join(dir, "secrets.db"), filepath.Join(dir, "secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.SetDeclared(map[string][]string{"tasking": {"openai-key"}})
	if vars, _ := s.Resolve("tasking"); len(vars) != 0 {
		t.Error("a reopen forgot the admin's refusal")
	}

	need(t)(s.Bind("openai-key", "tasking"))
	s.SetDeclared(map[string][]string{})
	if vars, _ := s.Resolve("tasking"); vars["OPENAI_API_KEY"] != "sk-1" {
		t.Error("binding it again didn't stick once the manifest stopped asking")
	}
}

// An admin's by-name binding wins over a declared secret for the same
// variable, which wins over a global one; a manifest that stops asking
// takes its secret away.
func TestDeclared_Precedence(t *testing.T) {
	s, _ := openTest(t)
	need(t)(s.Create("global-key", "API_KEY", "global"))
	need(t)(s.Create("declared-key", "API_KEY", "declared"))
	need(t)(s.Create("named-key", "API_KEY", "named"))
	need(t)(s.Bind("global-key", ""))

	if vars, _ := s.Resolve("app"); vars["API_KEY"] != "global" {
		t.Fatalf("with only the global one: %v", vars)
	}
	s.SetDeclared(map[string][]string{"app": {"declared-key"}})
	if vars, _ := s.Resolve("app"); vars["API_KEY"] != "declared" {
		t.Errorf("declared over global: %v", vars)
	}
	need(t)(s.Bind("named-key", "app"))
	if vars, _ := s.Resolve("app"); vars["API_KEY"] != "named" {
		t.Errorf("named over declared: %v", vars)
	}
	if vars, _ := s.Resolve("other"); vars["API_KEY"] != "global" {
		t.Errorf("another app: %v", vars)
	}
	need(t)(s.Unbind("named-key", "app"))
	s.SetDeclared(nil)
	if vars, _ := s.Resolve("app"); vars["API_KEY"] != "global" {
		t.Errorf("after the manifest stops asking: %v", vars)
	}
}

// A removed service's refusals go with it, so one added again under its
// name gets what its manifest asks for.
func TestDeclared_ForgetService(t *testing.T) {
	s, _ := openTest(t)
	need(t)(s.Create("k", "K", "v"))
	s.SetDeclared(map[string][]string{"app": {"k"}})
	need(t)(s.Unbind("k", "app"))
	if err := s.ForgetService("app"); err != nil {
		t.Fatal(err)
	}
	if vars, _ := s.Resolve("app"); vars["K"] != "v" {
		t.Errorf("after forgetting the service: %v; want its manifest's secret", vars)
	}
}

// need fails the test on a store call's error.
func need(t *testing.T) func(Secret, error) {
	return func(_ Secret, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
}
