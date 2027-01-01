package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// at builds archives at the given UTC times, as List would report them.
func at(times ...string) []Archive {
	var out []Archive
	for _, s := range times {
		t, err := time.Parse(time.DateTime, s)
		if err != nil {
			panic(err)
		}
		out = append(out, Archive{Service: "s", Timestamp: t.Format(TimestampFormat), CreatedAt: t})
	}
	return out
}

func stamps(as []Archive) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.CreatedAt.Format(time.DateTime)
	}
	return out
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSelect(t *testing.T) {
	cases := map[string]struct {
		archives []Archive
		policy   Policy
		keep     []string
	}{
		"fewer than keep_last keeps them all": {
			at("2026-12-01 03:00:00", "2026-12-02 03:00:00"),
			Policy{Last: 7},
			[]string{"2026-12-02 03:00:00", "2026-12-01 03:00:00"},
		},
		"keep_last keeps the newest, in whatever order they came": {
			at("2026-12-01 03:00:00", "2026-12-03 03:00:00", "2026-12-02 03:00:00"),
			Policy{Last: 2},
			[]string{"2026-12-03 03:00:00", "2026-12-02 03:00:00"},
		},
		"a policy of nothing still keeps the newest": {
			at("2026-12-01 03:00:00", "2026-12-02 03:00:00"),
			Policy{},
			[]string{"2026-12-02 03:00:00"},
		},
		// Monday 30 Nov to Sunday 6 Dec is ISO week 49; 7 Dec starts week 50.
		"weekly keeps the newest of each week": {
			at("2026-11-30 03:00:00", "2026-12-04 03:00:00", "2026-12-06 23:00:00", "2026-12-07 01:00:00", "2026-12-09 03:00:00"),
			Policy{Last: 1, Weekly: 2},
			[]string{"2026-12-09 03:00:00", "2026-12-06 23:00:00"},
		},
		"a week with no backup isn't counted": {
			at("2026-10-05 03:00:00", "2026-11-02 03:00:00", "2026-12-07 03:00:00"),
			Policy{Last: 1, Weekly: 3},
			[]string{"2026-12-07 03:00:00", "2026-11-02 03:00:00", "2026-10-05 03:00:00"},
		},
		"monthly keeps the newest of each month": {
			at("2026-09-10 03:00:00", "2026-10-01 03:00:00", "2026-10-31 03:00:00", "2026-11-15 03:00:00", "2026-12-01 03:00:00"),
			Policy{Last: 1, Monthly: 3},
			[]string{"2026-12-01 03:00:00", "2026-11-15 03:00:00", "2026-10-31 03:00:00"},
		},
		"the rules overlap rather than add up": {
			at("2026-12-07 03:00:00", "2026-12-08 03:00:00", "2026-12-09 03:00:00"),
			Policy{Last: 1, Weekly: 1, Monthly: 1},
			[]string{"2026-12-09 03:00:00"},
		},
		"weeks across a new year": {
			// 31 Dec 2026 is a Thursday, in ISO week 53 of 2026; 4 Jan 2027 is week 1.
			at("2026-12-28 03:00:00", "2026-12-31 03:00:00", "2027-01-04 03:00:00"),
			Policy{Last: 1, Weekly: 2},
			[]string{"2027-01-04 03:00:00", "2026-12-31 03:00:00"},
		},
	}
	for name, c := range cases {
		keep, drop := Select(c.archives, c.policy)
		if got := stamps(keep); !same(got, c.keep) {
			t.Errorf("%s: kept %v; want %v", name, got, c.keep)
		}
		if len(keep)+len(drop) != len(c.archives) {
			t.Errorf("%s: %d kept and %d dropped of %d", name, len(keep), len(drop), len(c.archives))
		}
	}
}

// The default policy over a year of nightly backups keeps 7 + 4 + 6 at most,
// and the rules overlap, so fewer.
func TestSelect_DefaultPolicyOverAYear(t *testing.T) {
	var archives []Archive
	start := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	for d := range 365 {
		ts := start.AddDate(0, 0, d)
		archives = append(archives, Archive{Timestamp: ts.Format(TimestampFormat), CreatedAt: ts})
	}
	keep, _ := Select(archives, DefaultPolicy)
	if len(keep) < 7 || len(keep) > 17 {
		t.Errorf("kept %d of a year of nightly backups: %v", len(keep), stamps(keep))
	}
	oldest := keep[len(keep)-1].CreatedAt
	if oldest.After(time.Date(2026, 7, 31, 23, 59, 59, 0, time.UTC)) || oldest.Before(time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("the oldest kept is %s; want the last of July, six months back", oldest)
	}
}

func TestPrune_RemovesOnlyWhatThePolicyDrops(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"2026-12-01T03-00-00", "2026-12-02T03-00-00", "2026-12-03T03-00-00"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n+archiveExt), []byte("archive "+n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Not named as Create names archives, so never Outpost's to remove.
	foreign := []string{"notes.txt", "copy.tar.gz", "2026-11-01T03-00-00.tar.gz.part"}
	for _, n := range foreign {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	dry, err := Prune(root, "svc", Policy{Last: 1}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.Removed) != 2 || dry.Kept != 1 || dry.Freed == 0 {
		t.Errorf("dry run: %+v", dry)
	}
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, n+archiveExt)); err != nil {
			t.Errorf("a dry run removed %s", n)
		}
	}

	got, err := Prune(root, "svc", Policy{Last: 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Removed) != 2 || got.Kept != 1 || got.Freed != dry.Freed {
		t.Errorf("prune: %+v; the dry run said %+v", got, dry)
	}
	left, _ := List(root, "svc")
	if len(left) != 1 || left[0].Timestamp != names[2] {
		t.Errorf("left %+v; want only the newest", left)
	}
	for _, n := range foreign {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("prune removed %s, which isn't an archive Outpost made", n)
		}
	}

	none, err := Prune(root, "nothing-here", DefaultPolicy, false)
	if err != nil || none.Kept != 0 || len(none.Removed) != 0 {
		t.Errorf("a service with no backups: %+v, %v", none, err)
	}
}
