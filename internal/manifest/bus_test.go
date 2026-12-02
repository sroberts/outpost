package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBus_LoadAndValidate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "domestique.toml")
	src := `
name = "domestique"
binary = "/usr/bin/true"
port = 8080
storage = "data/domestique"

[bus]
publishes = ["workout.moved", "workout.created"]
subscribes = ["outpost.span.proposal.accepted", "outpost.span.block.moved", "outpost.tasking.>"]
`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if errs := ValidateWith([]*Service{svc}, Options{}); len(errs) > 0 {
		t.Fatalf("unexpected validation errors: %v", errs)
	}
	pubs := svc.BusPublishSubjects()
	if len(pubs) != 2 || pubs[0] != "outpost.domestique.workout.moved" || pubs[1] != "outpost.domestique.workout.created" {
		t.Errorf("BusPublishSubjects = %v", pubs)
	}
	subs := svc.BusSubscribeSubjects()
	if len(subs) != 3 || subs[2] != "outpost.tasking.>" {
		t.Errorf("BusSubscribeSubjects = %v", subs)
	}
}

func TestBus_ValidationErrors(t *testing.T) {
	base := func(b Bus) *Service {
		svc := &Service{
			Name:        "span",
			Runtime:     "process",
			Binary:      "/usr/bin/true",
			Port:        8081,
			Storage:     "data/span",
			Healthcheck: "/up",
			Bus:         b,
		}
		return svc
	}
	cases := []struct {
		name string
		bus  Bus
		want string
	}{
		{"empty publish", Bus{Publishes: []string{""}}, "must not be empty"},
		{"prefixed publish", Bus{Publishes: []string{"outpost.span.proposal.created"}}, "omit the outpost.<app>. prefix"},
		{"single token publish", Bus{Publishes: []string{"workout"}}, "want <object>.<action>"},
		{"wildcard publish", Bus{Publishes: []string{"workout.*"}}, "no wildcards"},
		{"duplicate publish", Bus{Publishes: []string{"a.b", "a.b"}}, "duplicate entry"},
		{"empty subscribe", Bus{Subscribes: []string{""}}, "must not be empty"},
		{"wrong prefix subscribe", Bus{Subscribes: []string{"foo.bar"}}, "must start with"},
		{"dlq subscribe", Bus{Subscribes: []string{"outpost.dlq.span"}}, "reserved"},
		{"gt not last", Bus{Subscribes: []string{"outpost.>.moved"}}, "last token"},
		{"uppercase subscribe", Bus{Subscribes: []string{"outpost.Span.moved"}}, "lowercase"},
		{"duplicate subscribe", Bus{Subscribes: []string{"outpost.a.b", "outpost.a.b"}}, "duplicate entry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateWith([]*Service{base(tc.bus)}, Options{})
			if len(errs) == 0 {
				t.Fatalf("expected error containing %q, got none", tc.want)
			}
			var joined strings.Builder
			for _, e := range errs {
				joined.WriteString(e.Error())
			}
			if !strings.Contains(joined.String(), tc.want) {
				t.Errorf("got %q, want substring %q", joined.String(), tc.want)
			}
		})
	}
}

// A declared publish has to fit the OUTPOST stream's 6-token subjects, or
// every publish of it would be refused at runtime.
func TestBus_PublishFitsTheStream(t *testing.T) {
	if err := validateBusPublish("a.b.c.d"); err != nil {
		t.Fatalf("4-token publish refused: %v", err)
	}
	if err := validateBusPublish("a.b.c.d.e"); err == nil {
		t.Fatal("5-token publish accepted, making a 7-token subject the stream won't store")
	}
}
