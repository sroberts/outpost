package manifest

import (
	"strings"
	"testing"
)

// A service on the bus is named in outpost.<name>.>, so a name with a dot or
// wildcard would publish into another app's subjects.
func TestBus_NameMustBeSubjectToken(t *testing.T) {
	svc := func(name string, b Bus) *Service {
		return &Service{Name: name, Runtime: "process", Binary: "/usr/bin/true", Port: 8081, Storage: "data/x", Healthcheck: "/up", Bus: b}
	}
	withBus := Bus{Publishes: []string{"a.b"}}
	for _, name := range []string{"domestique.workout", "a*", "dlq"} {
		errs := ValidateWith([]*Service{svc(name, withBus)}, Options{})
		var joined strings.Builder
		for _, e := range errs {
			joined.WriteString(e.Error())
		}
		if !strings.Contains(joined.String(), "bus: name") {
			t.Errorf("%q with [bus]: got %q, want a bus name error", name, joined.String())
		}
	}
	// Without [bus] the name is left alone.
	for _, e := range ValidateWith([]*Service{svc("domestique.workout", Bus{})}, Options{}) {
		if strings.Contains(e.Error(), "bus: name") {
			t.Errorf("without [bus]: %v", e)
		}
	}
}
