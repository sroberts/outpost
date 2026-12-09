package exposure

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestAllow_SetResetAndKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exposure.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.AllowOverride("wiki"); ok {
		t.Fatal("an app the portal never set has an override")
	}
	if err := s.SetAllow("wiki", []string{"jo", "group:family"}, "root"); err != nil {
		t.Fatal(err)
	}
	// Everyone is a setting of its own, apart from no setting.
	if err := s.SetAllow("yarr", nil, "root"); err != nil {
		t.Fatal(err)
	}
	// It survives a reopen: exposure.db is the only record of it.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, ok := s.AllowOverride("wiki"); !ok || !slices.Equal(got, []string{"jo", "group:family"}) {
		t.Errorf("wiki = %v, %v", got, ok)
	}
	if got, ok := s.AllowOverride("yarr"); !ok || len(got) != 0 {
		t.Errorf("yarr = %v, %v; want everyone", got, ok)
	}
	// Changing what it returns doesn't change what's kept.
	got, _ := s.AllowOverride("wiki")
	got[0] = "mallory"
	if again, _ := s.AllowOverride("wiki"); again[0] != "jo" {
		t.Error("the caller's copy reached the store")
	}
	// Each setting resets on its own.
	if err := s.SetMCPFunnel("wiki", true, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.ResetAllow("wiki"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.AllowOverride("wiki"); ok {
		t.Error("ResetAllow left the override")
	}
	if on, ok := s.MCPOverride("wiki"); !ok || !on {
		t.Error("ResetAllow took the MCP setting too")
	}
}

// Forgetting an app drops every setting the portal made for it, who may
// open it included, so a new app given its name starts from its manifest.
func TestForget_DropsEverySetting(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "exposure.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Set("files", true, []string{"/hook"}, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMCPFunnel("files", true, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAllow("files", nil, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAllow("wiki", []string{"jo"}, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.Forget("files"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("files"); ok {
		t.Error("its public paths were kept")
	}
	if _, ok := s.MCPOverride("files"); ok {
		t.Error("its MCP setting was kept")
	}
	if _, ok := s.AllowOverride("files"); ok {
		t.Error("who may open it was kept")
	}
	if _, ok := s.AllowOverride("wiki"); !ok {
		t.Error("another app's setting went too")
	}
}
