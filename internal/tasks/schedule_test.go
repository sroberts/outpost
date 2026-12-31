package tasks

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones below, on a machine without them
)

const stamp = "2006-01-02 15:04 -0700"

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// upcoming is the next len(want) times after from, checked against want.
func upcoming(t *testing.T, loc *time.Location, spec, from string, want ...string) {
	t.Helper()
	s, err := ParseSchedule(spec)
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(stamp, from)
	if err != nil {
		t.Fatal(err)
	}
	at = at.In(loc)
	for i, w := range want {
		at = s.Next(at)
		if got := at.Format(stamp); got != w {
			t.Fatalf("%q after %s: run %d is %s; want %s", spec, from, i+1, got, w)
		}
	}
}

func TestSchedule_Next(t *testing.T) {
	for _, c := range []struct {
		spec, from string
		want       []string
	}{
		{"0 7 * * 1-5", "2026-12-31 07:00 +0000", []string{"2027-01-01 07:00 +0000", "2027-01-04 07:00 +0000"}},
		{"0 7 * * mon-FRI", "2027-01-01 07:00 +0000", []string{"2027-01-04 07:00 +0000"}},
		{"*/20 9,17 * * *", "2027-01-01 09:30 +0000", []string{"2027-01-01 09:40 +0000", "2027-01-01 17:00 +0000"}},
		{"50/5 * * * *", "2027-01-01 09:51 +0000", []string{"2027-01-01 09:55 +0000", "2027-01-01 10:50 +0000"}},
		// 7 is Sunday, alone and at the end of a range.
		{"0 0 * * 7", "2027-01-01 00:00 +0000", []string{"2027-01-03 00:00 +0000"}},
		{"0 0 * * 6-7", "2027-01-01 00:00 +0000", []string{"2027-01-02 00:00 +0000", "2027-01-03 00:00 +0000", "2027-01-09 00:00 +0000"}},
		{"0 0 * * fri-sun", "2027-01-01 00:00 +0000", []string{"2027-01-02 00:00 +0000", "2027-01-03 00:00 +0000", "2027-01-08 00:00 +0000"}},
		// Both day fields set: either will do.
		{"0 0 13 * 5", "2027-01-08 00:00 +0000", []string{"2027-01-13 00:00 +0000", "2027-01-15 00:00 +0000"}},
		// One begins with *: both have to match.
		{"0 0 */2 * 1", "2027-01-01 00:00 +0000", []string{"2027-01-11 00:00 +0000", "2027-01-25 00:00 +0000"}},
		{"0 0 31 * *", "2027-01-31 00:00 +0000", []string{"2027-03-31 00:00 +0000"}},
		{"0 0 29 feb *", "2027-01-01 00:00 +0000", []string{"2028-02-29 00:00 +0000", "2032-02-29 00:00 +0000"}},
		{"0 0 29 2 *", "2096-03-01 00:00 +0000", []string{"2104-02-29 00:00 +0000"}},
	} {
		upcoming(t, time.UTC, c.spec, c.from, c.want...)
	}
}

func TestSchedule_NextIsAfterSecondsToo(t *testing.T) {
	s, err := ParseSchedule("* * * * *")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2027, 1, 1, 9, 0, 30, 5, time.UTC)
	if got, want := s.Next(from), time.Date(2027, 1, 1, 9, 1, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("got %v; want %v", got, want)
	}
}

func TestSchedule_ClocksGoForward(t *testing.T) {
	ny := zone(t, "America/New_York") // 02:00 to 03:00 is skipped on 14 March 2027
	upcoming(t, ny, "30 2 * * *", "2027-03-13 12:00 -0500",
		"2027-03-14 03:00 -0400", "2027-03-15 02:30 -0400")
	// Several skipped times, and one at the moment itself, are one run.
	upcoming(t, ny, "*/15 2,3 * * *", "2027-03-14 01:00 -0500",
		"2027-03-14 03:00 -0400", "2027-03-14 03:15 -0400")
	upcoming(t, ny, "30 * * * *", "2027-03-14 00:45 -0500",
		"2027-03-14 01:30 -0500", "2027-03-14 03:30 -0400")
	// Midnight itself is skipped in Beirut.
	upcoming(t, zone(t, "Asia/Beirut"), "0 0 * * *", "2022-03-26 12:00 +0200",
		"2022-03-27 01:00 +0300", "2022-03-28 00:00 +0300")
	// Lord Howe Island moves by half an hour.
	upcoming(t, zone(t, "Australia/Lord_Howe"), "15 2 * * *", "2023-09-30 12:00 +1030",
		"2023-10-01 02:30 +1100", "2023-10-02 02:15 +1100")
	// Samoa had no 30 December 2011.
	upcoming(t, zone(t, "Pacific/Apia"), "0 7 * * *", "2011-12-29 07:00 -1000",
		"2011-12-31 00:00 +1400", "2011-12-31 07:00 +1400")
}

func TestSchedule_ClocksGoBack(t *testing.T) {
	ny := zone(t, "America/New_York") // 01:00 to 02:00 happens twice on 7 November 2027
	upcoming(t, ny, "30 1 * * *", "2027-11-06 12:00 -0400",
		"2027-11-07 01:30 -0400", "2027-11-08 01:30 -0500")
	// Asked again during the second 01:00 hour, it isn't due again.
	upcoming(t, ny, "30 1 * * *", "2027-11-07 01:10 -0500", "2027-11-08 01:30 -0500")
	// Every hour is by elapsed time, both times round.
	upcoming(t, ny, "*/30 * * * *", "2027-11-07 01:00 -0400",
		"2027-11-07 01:30 -0400", "2027-11-07 01:00 -0500", "2027-11-07 01:30 -0500", "2027-11-07 02:00 -0500")
	// The hour that repeats is the one before midnight, so the day does too.
	upcoming(t, zone(t, "America/Havana"), "30 0 * * *", "2024-11-02 12:00 -0400",
		"2024-11-03 00:30 -0400", "2024-11-04 00:30 -0500")
}

// Over a year in awkward zones, times only go forward, and a daily one comes
// once for each day.
func TestSchedule_OncePerDay(t *testing.T) {
	for _, name := range []string{"UTC", "America/New_York", "Europe/London", "Australia/Lord_Howe", "Asia/Beirut", "America/Havana"} {
		loc := zone(t, name)
		for _, spec := range []string{"0 0 * * *", "30 1 * * *", "15 2 * * *", "59 23 * * *"} {
			s, err := ParseSchedule(spec)
			if err != nil {
				t.Fatal(err)
			}
			at := time.Date(2023, 1, 1, 0, 0, 0, 0, loc).Add(-time.Second)
			for i := range 365 {
				next := s.Next(at)
				if !next.After(at) {
					t.Fatalf("%s %q: %v then %v", name, spec, at, next)
				}
				if got, want := next.YearDay(), i+1; got != want {
					t.Fatalf("%s %q: run %d is on day %d (%v)", name, spec, want, got, next)
				}
				at = next
			}
		}
	}
}

func TestParseSchedule_Refuses(t *testing.T) {
	for spec, want := range map[string]string{
		"":                  "five",
		"0 7 * *":           "five",
		"0 0 7 * * 1":       "five",
		"@daily":            "five",
		"60 * * * *":        "out of range",
		"0 24 * * *":        "out of range",
		"0 0 0 * *":         "out of range",
		"0 0 * 13 *":        "out of range",
		"0 0 * * 8":         "out of range",
		"*/0 * * * *":       "step",
		"*/-1 * * * *":      "step",
		"*/ * * * *":        "step",
		"-1 * * * *":        "minute",
		"+1 * * * *":        "minute",
		"1, * * * *":        "minute",
		"x * * * *":         "minute",
		"0 0 * mon *":       "month",
		"0 22-6 * * *":      "22-23,0-6",
		"0 0 31 2 *":        "never",
		"0 0 31 4,6,9,11 *": "never",
	} {
		if _, err := ParseSchedule(spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want an error with %q", spec, err, want)
		}
	}
	// Rare, but it does come round.
	for _, spec := range []string{"0 0 29 2 *", "0 0 */31 2 1"} {
		if _, err := ParseSchedule(spec); err != nil {
			t.Error(err)
		}
	}
}
