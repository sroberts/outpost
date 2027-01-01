package backup

import (
	"fmt"
	"os"
	"time"
)

// Policy is how many of a service's archives to keep (docs/design/backup.md,
// "Retention"). Each rule picks archives on its own and an archive is kept
// when any rule picks it, as restic's forget does:
//
//   - Last keeps the newest Last archives, whatever their age.
//   - Weekly keeps the newest archive of each of the newest Weekly weeks
//     that have one, and Monthly the same by month. A week or month with no
//     backup isn't counted, so a service backed up only now and then keeps
//     its history rather than losing it to the calendar.
//
// Weeks are ISO weeks and months calendar months, both in UTC, which is
// what archive names are in.
type Policy struct {
	Last    int `json:"last"`
	Weekly  int `json:"weekly"`
	Monthly int `json:"monthly"`
}

// DefaultPolicy is what a new install writes, and what `outpost backup
// --prune` uses when config.toml sets nothing.
var DefaultPolicy = Policy{Last: 7, Weekly: 4, Monthly: 6}

// OutpostPolicy is what the daemon's own archives keep, whatever config.toml
// says for apps: each holds password hashes, keys and secrets as they were,
// including ones since changed or revoked, so old ones are a liability more
// than a history (docs/design/backup.md, "Retention").
var OutpostPolicy = Policy{Last: 7}

func (p Policy) String() string {
	return fmt.Sprintf("the newest %d, then one a week for %d weeks and one a month for %d months", p.Last, p.Weekly, p.Monthly)
}

// Select splits archives into those the policy keeps and those it drops.
// The newest archive is always kept, whatever the policy says, so a service
// is never left with none. Both lists are newest first.
func Select(archives []Archive, p Policy) (keep, drop []Archive) {
	sorted := make([]Archive, len(archives))
	copy(sorted, archives)
	sortNewestFirst(sorted)

	kept := make([]bool, len(sorted))
	if len(sorted) > 0 {
		kept[0] = true
	}
	for i := 0; i < len(sorted) && i < p.Last; i++ {
		kept[i] = true
	}
	byBucket := func(n int, bucket func(time.Time) string) {
		last := ""
		for i := 0; i < len(sorted) && n > 0; i++ {
			// Newest first, so the first archive seen in a bucket is its newest.
			if b := bucket(sorted[i].CreatedAt.UTC()); b != last {
				kept[i] = true
				last = b
				n--
			}
		}
	}
	byBucket(p.Weekly, func(t time.Time) string {
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	})
	byBucket(p.Monthly, func(t time.Time) string { return t.Format("2006-01") })

	for i, a := range sorted {
		if kept[i] {
			keep = append(keep, a)
		} else {
			drop = append(drop, a)
		}
	}
	return keep, drop
}

// Pruned is what Prune did, or would do, to one service's archives.
type Pruned struct {
	Service string    `json:"service"`
	Kept    int       `json:"kept"`
	Removed []Archive `json:"removed,omitempty"`
	// Freed is the bytes the removed archives held.
	Freed int64 `json:"freed"`
}

// Prune removes the archives of service that p doesn't keep. Only files List
// recognises, by the names Create gives them, are ever touched. With dryRun
// nothing is removed and the result says what would have been.
//
// An archive that can't be removed is reported in the error, and the rest
// are still tried; Removed lists only those that went.
func Prune(root, service string, p Policy, dryRun bool) (Pruned, error) {
	archives, err := List(root, service)
	if err != nil {
		return Pruned{Service: service}, err
	}
	keep, drop := Select(archives, p)
	out := Pruned{Service: service, Kept: len(keep)}
	var failed []string
	for _, a := range drop {
		if !dryRun {
			if err := os.Remove(a.Path); err != nil && !os.IsNotExist(err) {
				failed = append(failed, err.Error())
				out.Kept++
				continue
			}
			// The archive is gone, so its sidecar describes nothing. One
			// left behind is harmless, so this isn't counted as a failure.
			_ = os.Remove(SidecarPath(a.Path))
		}
		out.Removed = append(out.Removed, a)
		out.Freed += a.Size
	}
	if len(failed) > 0 {
		return out, fmt.Errorf("couldn't remove %d of %s's older backups: %v", len(failed), service, failed)
	}
	return out, nil
}
