package gateway

import (
	"testing"
	"time"
)

// A restarting app says how many times it has crashed once there's more than
// one, so a crash loop reads differently from a one-off.
func TestDescribe_RestartingCountsCrashes(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	g := &Gateway{now: func() time.Time { return now }}
	for _, tc := range []struct {
		count        int
		state, label string
		want         string
	}{
		{1, stateStarting, "Restarting", "Crashed; trying again in 4s"},
		// Past a few crashes in a row it's a crash loop, shown as down (#173).
		{14, stateDown, "Down", "Crashed 14 times; trying again in 4s"},
	} {
		st, label, reason := g.describe(route{Status: "failed", RestartCount: tc.count, NextAttempt: now.Add(4 * time.Second)})
		if st != tc.state || label != tc.label || reason != tc.want {
			t.Errorf("count %d: got %v %q %q, want %v %q %q", tc.count, st, label, reason, tc.state, tc.label, tc.want)
		}
	}
}
