package gateway

import (
	"fmt"
	"slices"
	"strings"

	"github.com/sroberts/outpost/internal/auth"
)

// panelAccess is "Who can open this" under an app's menu.
const panelAccess = "access"

// accessRow is who may open one app, for its Manage menu.
type accessRow struct {
	// Everyone says any signed-in person may; otherwise Options that are
	// Checked may, and admins.
	Everyone bool
	Options  []accessOption
	// Words is who, in a few words, for the menu's summary.
	Words string
	// FromPortal says it was set here, over what the manifest says, in
	// Manifest.
	FromPortal bool
	Manifest   string
}

// accessOption is a person or group that can be ticked.
type accessOption struct {
	Value, Label string
	Group        bool
	Checked      bool
	// Note says why an entry is odd: it names nobody here, or an admin,
	// who opens every app anyway. It's kept so saving doesn't drop it.
	Note string
}

// people is who's here, read once for every app's menu.
type people struct {
	users  []auth.User
	groups []string
}

func (g *Gateway) readPeople() people {
	users, err := g.auth.ListUsers()
	if err != nil {
		g.lg("err", err).Warnf("gateway: list people for the apps' menus: %v", err)
		return people{}
	}
	var groups []string
	for _, u := range users {
		for _, gr := range u.Groups {
			if !slices.Contains(groups, gr) {
				groups = append(groups, gr)
			}
		}
	}
	slices.Sort(groups)
	return people{users: users, groups: groups}
}

// accessRowFor is who may open rt, with everyone here offered.
func accessRowFor(rt route, ps people) *accessRow {
	row := &accessRow{Everyone: len(rt.Allow) == 0, FromPortal: rt.AllowFromPortal}
	in := map[string]bool{}
	for _, a := range rt.Allow {
		in[a] = true
	}
	offered := map[string]bool{}
	for _, gr := range ps.groups {
		v := "group:" + gr
		offered[v] = true
		row.Options = append(row.Options, accessOption{Value: v, Label: "The " + gr + " group", Group: true, Checked: in[v]})
	}
	admins := map[string]bool{}
	for _, u := range ps.users {
		if u.Admin {
			admins[u.Username] = true
			continue
		}
		offered[u.Username] = true
		row.Options = append(row.Options, accessOption{Value: u.Username, Label: displayName(u), Checked: in[u.Username]})
	}
	// What the list has that isn't offered above stays, ticked, so saving
	// keeps it: a manifest may name someone before they're added.
	for _, a := range rt.Allow {
		if offered[a] {
			continue
		}
		o := accessOption{Value: a, Label: a, Checked: true, Note: "nobody here by that name yet"}
		if gr, ok := strings.CutPrefix(a, "group:"); ok {
			o.Label, o.Group, o.Note = "The "+gr+" group", true, "nobody here is in it yet"
		} else if admins[a] {
			o.Note = "an admin, who opens every app anyway"
		}
		row.Options = append(row.Options, o)
	}
	row.Words = allowWords(rt.Allow, ps)
	if rt.AllowFromPortal {
		row.Manifest = "Set here, over the manifest, which lets " + allowWords(rt.ManifestAllow, ps) + " open it."
	}
	return row
}

// allowWords says who an allow list lets in, briefly.
func allowWords(allow []string, ps people) string {
	if len(allow) == 0 {
		return "everyone"
	}
	if len(allow) > 2 {
		return fmt.Sprintf("%d people and groups", len(allow))
	}
	names := map[string]string{}
	for _, u := range ps.users {
		names[u.Username] = displayName(u)
	}
	var out []string
	for _, a := range allow {
		if gr, ok := strings.CutPrefix(a, "group:"); ok {
			out = append(out, "the "+gr+" group")
		} else {
			out = append(out, firstNonEmpty(names[a], a))
		}
	}
	return strings.Join(out, " and ")
}

// readAllow reads the access form: everyone, or the people and groups
// ticked. Ticking nobody is refused rather than read as everyone, which is
// what an empty allow list means.
func readAllow(who string, ticked []string) ([]string, error) {
	switch who {
	case "everyone":
		return nil, nil
	case "some":
		var out []string
		for _, t := range ticked {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("tick at least one person or group, or choose everyone")
		}
		return out, nil
	}
	return nil, fmt.Errorf("choose everyone, or only the people and groups ticked")
}

func describeAllow(allow []string, app string) string {
	if len(allow) == 0 {
		return "let everyone open " + app
	}
	return "let only " + strings.Join(allow, ", ") + " open " + app
}
