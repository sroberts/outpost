package ai

import (
	"reflect"
	"testing"
)

// An app whose manifest asks for a model gets it on top of the apps chosen
// in config.toml or the portal; an admin leaving it out wins over the
// manifest until they give it back or reset.
func TestDeclaredApps(t *testing.T) {
	h := newHarness(t, "llama3", "")
	s := h.svc
	if err := s.SetApps(LLM, false, []string{"sous"}, "admin"); err != nil {
		t.Fatal(err)
	}
	s.SetDeclared(map[string][]string{LLM: {"tasking"}})
	c := s.Choice(LLM)
	if !reflect.DeepEqual(c.Apps, []string{"sous", "tasking"}) || !reflect.DeepEqual(c.FromManifest, []string{"tasking"}) || !c.allowed("tasking") {
		t.Fatalf("choice = %+v; want tasking added from its manifest", c)
	}

	// The admin saves the list without it: refused from then on.
	if err := s.SetApps(LLM, false, []string{"sous"}, "admin"); err != nil {
		t.Fatal(err)
	}
	s.SetDeclared(map[string][]string{LLM: {"tasking"}})
	if s.Choice(LLM).allowed("tasking") {
		t.Error("the manifest won over the admin leaving tasking out")
	}
	// A new app with the same grant still gets it.
	s.SetDeclared(map[string][]string{LLM: {"tasking", "domestique"}})
	if !s.Choice(LLM).allowed("domestique") {
		t.Error("an app added after the admin's list didn't get its manifest's grant")
	}
	// Given back by name, then reset: the refusal goes.
	if err := s.SetApps(LLM, false, []string{"sous", "tasking"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetApps(LLM, false, []string{"sous"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.ResetApps(LLM, "admin"); err != nil {
		t.Fatal(err)
	}
	if !s.Choice(LLM).allowed("tasking") {
		t.Error("after a reset, tasking's manifest doesn't count")
	}
	// Every app: the manifest changes nothing, and saving "every" refuses
	// no one.
	if err := s.SetApps(LLM, true, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if c := s.Choice(LLM); !c.Every || len(c.FromManifest) != 0 {
		t.Errorf("every app: %+v", c)
	}
	if s.store.isRefused(LLM, "tasking") {
		t.Error("giving every app the model left tasking refused")
	}
}

// A removed app's refusals go with it.
func TestDeclaredApps_ForgetApp(t *testing.T) {
	h := newHarness(t, "llama3", "")
	s := h.svc
	s.SetDeclared(map[string][]string{LLM: {"tasking"}})
	if err := s.SetApps(LLM, false, []string{}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetApp("tasking"); err != nil {
		t.Fatal(err)
	}
	if !s.Choice(LLM).allowed("tasking") {
		t.Error("after forgetting the app, its manifest doesn't count")
	}
}
