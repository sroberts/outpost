package acquire

import (
	"strings"
	"testing"
)

// A release's [bus] is what tasking, span and domestique shipped, and an
// Outpost that dropped it left each with credentials that refused every
// event it sent.
func TestParseDescriptor_ReadsBus(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
name = "tasking"

[bus]
publishes  = ["card.changed", "card.deleted"]
subscribes = ["outpost.span.block.done"]
`))
	if err != nil {
		t.Fatalf("ParseDescriptor: %v", err)
	}
	if got := strings.Join(d.Bus.Publishes, ","); got != "card.changed,card.deleted" {
		t.Errorf("publishes = %q", got)
	}
	if got := strings.Join(d.Bus.Subscribes, ","); got != "outpost.span.block.done" {
		t.Errorf("subscribes = %q", got)
	}
	if len(d.Unknown) != 0 {
		t.Errorf("unknown = %q; want none", d.Unknown)
	}
}

// A bad entry is refused when the descriptor is read, before anything is
// downloaded, the same as it would be in a manifest.
func TestParseDescriptor_RejectsABadBus(t *testing.T) {
	for _, body := range []string{
		"[bus]\npublishes = [\"outpost.tasking.card.changed\"]\n",
		"[bus]\npublishes = [\"card\"]\n",
		"[bus]\nsubscribes = [\"span.block.done\"]\n",
		"[bus]\nsubscribes = [\"outpost.dlq.>\"]\n",
	} {
		if _, err := ParseDescriptor([]byte(body)); err == nil {
			t.Errorf("ParseDescriptor accepted:\n%s", body)
		}
	}
}

// Keys Outpost doesn't read are kept by name, so `add` can say what it left
// out rather than drop it unseen.
func TestParseDescriptor_ListsUnknownKeys(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
name   = "x"
funel  = true

[queue]
depth = 3
`))
	if err != nil {
		t.Fatalf("ParseDescriptor: %v", err)
	}
	got := strings.Join(d.Unknown, ",")
	for _, want := range []string{"funel", "queue.depth"} {
		if !strings.Contains(got, want) {
			t.Errorf("unknown = %q; want it to include %q", got, want)
		}
	}
	w := d.UnknownWarning("o/r")
	if !strings.Contains(w, "o/r") || !strings.Contains(w, "funel") {
		t.Errorf("warning = %q", w)
	}
	if (&Descriptor{}).UnknownWarning("o/r") != "" {
		t.Error("a descriptor with nothing unknown should give no warning")
	}
}
