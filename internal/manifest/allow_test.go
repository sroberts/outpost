package manifest

import (
	"slices"
	"testing"
)

func TestWithAllow(t *testing.T) {
	s := &Service{Name: "wiki", Allow: []string{"jo"}}
	got, errs := s.WithAllow([]string{"kim", "group:family", "kim"})
	if len(errs) != 0 || !slices.Equal(got.Allow, []string{"kim", "group:family"}) {
		t.Errorf("WithAllow = %v, %v", got.Allow, errs)
	}
	if !slices.Equal(s.Allow, []string{"jo"}) {
		t.Error("WithAllow changed the manifest it was given")
	}
	if got, errs := s.WithAllow(nil); len(errs) != 0 || len(got.Allow) != 0 {
		t.Errorf("everyone = %v, %v", got.Allow, errs)
	}
	if _, errs := s.WithAllow([]string{"Not A Name", "group:"}); len(errs) != 2 {
		t.Errorf("bad entries: %v", errs)
	}
}
