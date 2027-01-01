package config

import (
	"fmt"
	"strings"

	"github.com/sroberts/outpost/internal/backup"
)

// maxKeep bounds each keep_ setting: far past any sensible history, and
// small enough that a typo of an extra digit or two is caught.
const maxKeep = 1000

// Backup is how many archives each service keeps (docs/design/backup.md,
// "Retention"). Pointers, so a home that sets nothing can be told from one
// that sets zero: an existing install prunes nothing until it opts in,
// because the first prune of a home that never had one can remove most of
// what's there.
type Backup struct {
	// KeepLast is how many of the newest archives to keep, whatever their age.
	KeepLast *int `toml:"keep_last" json:"keep_last,omitempty"`
	// KeepWeekly keeps the newest archive of each of this many weeks.
	KeepWeekly *int `toml:"keep_weekly" json:"keep_weekly,omitempty"`
	// KeepMonthly keeps the newest archive of each of this many months.
	KeepMonthly *int `toml:"keep_monthly" json:"keep_monthly,omitempty"`
}

// DefaultBackup is what a new install writes: backup.DefaultPolicy, spelled
// out so it can be read and changed in the file.
func DefaultBackup() Backup {
	p := backup.DefaultPolicy
	return Backup{KeepLast: &p.Last, KeepWeekly: &p.Weekly, KeepMonthly: &p.Monthly}
}

// Retention is the policy each backup prunes by, and whether there is one:
// false when the file sets none of the keep_ settings. One left out of a
// section that sets another takes its default.
func (b Backup) Retention() (backup.Policy, bool) {
	if b.KeepLast == nil && b.KeepWeekly == nil && b.KeepMonthly == nil {
		return backup.Policy{}, false
	}
	p := backup.DefaultPolicy
	if b.KeepLast != nil {
		p.Last = *b.KeepLast
	}
	if b.KeepWeekly != nil {
		p.Weekly = *b.KeepWeekly
	}
	if b.KeepMonthly != nil {
		p.Monthly = *b.KeepMonthly
	}
	return p, true
}

// PrunePolicy is what `outpost backup --prune` goes by: the file's policy, or
// the default when it sets none, since asking to prune is opting in.
func (b Backup) PrunePolicy() backup.Policy {
	if p, ok := b.Retention(); ok {
		return p
	}
	return backup.DefaultPolicy
}

func (b Backup) validate() error {
	for _, k := range []struct {
		name string
		v    *int
		min  int
	}{
		// The newest archive is always kept, so keep_last starts at one: zero
		// would read as "keep none" and not mean it.
		{"keep_last", b.KeepLast, 1},
		{"keep_weekly", b.KeepWeekly, 0},
		{"keep_monthly", b.KeepMonthly, 0},
	} {
		if k.v != nil && (*k.v < k.min || *k.v > maxKeep) {
			return fmt.Errorf("%s = %d: must be between %d and %d", k.name, *k.v, k.min, maxKeep)
		}
	}
	return nil
}

func (b Backup) render(out *strings.Builder) {
	if b == (Backup{}) {
		return
	}
	out.WriteString("\n[backup]\n")
	out.WriteString("# How many of each service's archives to keep. After each backup, older\n")
	out.WriteString("# ones none of these rules keeps are removed. The newest is always kept.\n")
	for _, k := range []struct {
		name, what string
		v          *int
	}{
		{"keep_last", "the newest archives, whatever their age", b.KeepLast},
		{"keep_weekly", "then the newest of each week, for this many weeks", b.KeepWeekly},
		{"keep_monthly", "then the newest of each month, for this many months", b.KeepMonthly},
	} {
		if k.v != nil {
			fmt.Fprintf(out, "%-12s = %d   # %s\n", k.name, *k.v, k.what)
		}
	}
}
