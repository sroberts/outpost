package tasks

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// Schedule is a five-field cron schedule: minute, hour, day of the month,
// month and day of the week. It is written here, not taken from a library,
// for what it does when the clocks change: robfig/cron skips a time that
// doesn't exist that day, and runs one that happens twice, twice.
type Schedule struct {
	minute, hour, dom, month, dow uint64 // a bit per value
	// domStar and dowStar say the field began with *. As in every cron, a
	// day has to match both fields if either did, and only one if neither.
	domStar, dowStar bool
	text             string
}

// String is the schedule as it was written.
func (s Schedule) String() string { return s.text }

// field is one of a schedule's five.
type field struct {
	name   string
	lo, hi int // what * covers
	max    int // the most a number can be: 7 is Sunday too
	names  []string
}

var fields = [5]field{
	{name: "minute", lo: 0, hi: 59, max: 59},
	{name: "hour", lo: 0, hi: 23, max: 23},
	{name: "day of the month", lo: 1, hi: 31, max: 31},
	{name: "month", lo: 1, hi: 12, max: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{name: "day of the week", lo: 0, hi: 6, max: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// everyHour is the hour field when it leaves none out.
const everyHour = 1<<24 - 1

// ParseSchedule reads a cron schedule. One that can never come round, such
// as 31 February, is an error.
func ParseSchedule(text string) (Schedule, error) {
	parts := strings.Fields(text)
	if len(parts) != len(fields) {
		return Schedule{}, fmt.Errorf("schedule %q has %d fields; it needs five: minute, hour, day of the month, month, day of the week, like \"0 7 * * 1-5\"", text, len(parts))
	}
	var sets [5]uint64
	for i, p := range parts {
		set, err := fields[i].parse(p)
		if err != nil {
			return Schedule{}, fmt.Errorf("schedule %q: %s: %w", text, fields[i].name, err)
		}
		sets[i] = set
	}
	s := Schedule{
		minute: sets[0], hour: sets[1], dom: sets[2], month: sets[3], dow: sets[4],
		domStar: strings.HasPrefix(parts[2], "*"), dowStar: strings.HasPrefix(parts[4], "*"),
		text: strings.Join(parts, " "),
	}
	if s.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		return Schedule{}, fmt.Errorf("schedule %q never comes round: no month it names has that day", text)
	}
	return s, nil
}

// parse reads one field: a comma-separated list of *, n, a-b, each with an
// optional /step.
func (f field) parse(s string) (uint64, error) {
	var set uint64
	for _, item := range strings.Split(s, ",") {
		span, stepText, stepped := strings.Cut(item, "/")
		step := 1
		if stepped {
			n, err := number(stepText)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%q: the step after / has to be a number, 1 or more", item)
			}
			step = n
		}
		var a, b int
		if span == "*" {
			a, b = f.lo, f.hi
		} else {
			from, to, ranged := strings.Cut(span, "-")
			var err error
			if a, err = f.value(from); err != nil {
				return 0, err
			}
			b = a
			switch {
			case ranged:
				if b, err = f.value(to); err != nil {
					return 0, err
				}
				if f.max == 7 && b == 0 && a > 0 {
					b = 7 // fri-sun
				}
			case stepped:
				b = max(a, f.hi) // n/step runs to the end
			}
		}
		if b < a {
			return 0, fmt.Errorf("%q runs backwards; write it as two, like \"%d-%d,%d-%d\"", span, a, f.hi, f.lo, b)
		}
		for v := a; v <= b; v += step {
			if f.max == 7 && v == 7 {
				set |= 1 // Sunday
				continue
			}
			set |= 1 << v
		}
	}
	return set, nil
}

// value is a number in the field's range, or one of its names.
func (f field) value(s string) (int, error) {
	for i, n := range f.names {
		if strings.EqualFold(s, n) {
			return f.lo + i, nil
		}
	}
	n, err := number(s)
	if err != nil {
		return 0, fmt.Errorf("%q isn't a %s", s, f.name)
	}
	if n < f.lo || n > f.max {
		return 0, fmt.Errorf("%d is out of range: use %d to %d", n, f.lo, f.max)
	}
	return n, nil
}

// number is strconv.Atoi for digits alone: no sign, and nothing so long that
// a step could overflow.
func number(s string) (int, error) {
	if s == "" || len(s) > 4 || strings.Trim(s, "0123456789") != "" {
		return 0, errors.New("not a number")
	}
	return strconv.Atoi(s)
}

// searchDays is how far ahead Next looks. The rarest schedule that comes
// round at all wants 29 February on one weekday, which can be 40 years off
// across a century that isn't a leap year.
const searchDays = 41 * 366

// Next is the first time after after that the schedule comes round, in
// after's time zone, or zero if it never does.
//
// When the clocks change, a schedule for certain hours runs once for each
// time it names: at the first valid minute if the time is skipped that day,
// and the first time round if it happens twice. A schedule for every hour
// follows elapsed time instead, so "*/30 * * * *" is always half an hour
// apart.
func (s Schedule) Next(after time.Time) time.Time {
	loc := after.Location()
	y, m, d := after.Date()
	for i := range searchDays {
		// Counted in UTC, where every day exists and is 24 hours long.
		day := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC)
		if !s.onDay(day) {
			continue
		}
		var t time.Time
		if s.hour == everyHour {
			t = s.nextElapsed(day, after, loc)
		} else {
			t = s.nextNamed(day, after, loc)
		}
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func (s Schedule) onDay(day time.Time) bool {
	if s.month&(1<<int(day.Month())) == 0 {
		return false
	}
	dom, dow := s.dom&(1<<day.Day()) != 0, s.dow&(1<<int(day.Weekday())) != 0
	if s.domStar || s.dowStar {
		return dom && dow
	}
	return dom || dow
}

// nextNamed is the first of the times the schedule names on day that comes
// after after, or zero.
func (s Schedule) nextNamed(day, after time.Time, loc *time.Location) time.Time {
	for hs := s.hour; hs != 0; hs &= hs - 1 {
		for ms := s.minute; ms != 0; ms &= ms - 1 {
			wall := day.Add(time.Duration(bits.TrailingZeros64(hs))*time.Hour + time.Duration(bits.TrailingZeros64(ms))*time.Minute)
			if t := onClock(wall, loc); t.After(after) {
				return t
			}
		}
	}
	return time.Time{}
}

// nextElapsed is the first matching minute of day after after, or zero,
// taking every minute that passes in turn.
func (s Schedule) nextElapsed(day, after time.Time, loc *time.Location) time.Time {
	t := onClock(day, loc)
	if !t.After(after) {
		t = after.Truncate(time.Minute).Add(time.Minute)
	}
	for ; wallClock(t).Before(day.AddDate(0, 0, 1)); t = t.Add(time.Minute) {
		if s.minute&(1<<t.Minute()) != 0 {
			return t
		}
	}
	return time.Time{}
}

// wallClock is what a clock on the wall says at t, as a time in UTC, so two
// can be compared as they read.
func wallClock(t time.Time) time.Time {
	_, offset := t.Zone()
	return t.UTC().Add(time.Duration(offset) * time.Second)
}

// onClock is when a clock in loc first says wall, which is given in UTC. If
// it never does, because the clocks went forward over it, it is the moment
// they did.
func onClock(wall time.Time, loc *time.Location) time.Time {
	y, m, d := wall.Date()
	// time.Date doesn't promise which side of a change it gives, so the
	// zones either side of it are tried too.
	t := time.Date(y, m, d, wall.Hour(), wall.Minute(), 0, 0, loc)
	start, end := t.ZoneBounds()
	near := []time.Time{t}
	if !start.IsZero() {
		near = append(near, start.Add(-time.Second))
	}
	if !end.IsZero() {
		near = append(near, end)
	}
	var first time.Time
	for _, n := range near {
		_, offset := n.Zone()
		c := wall.Add(-time.Duration(offset) * time.Second).In(loc)
		if wallClock(c).Equal(wall) && (first.IsZero() || c.Before(first)) {
			first = c
		}
	}
	switch {
	case !first.IsZero():
		return first
	case wallClock(t).After(wall):
		return start
	default:
		return end
	}
}
