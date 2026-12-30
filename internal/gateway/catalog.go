package gateway

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sroberts/outpost/internal/auth"
)

// searchFrom is how many apps the catalog lists before it offers a filter.
const searchFrom = 13

// allowed reports whether u may open the app. Admins reach everything; an
// empty allow list means every user.
func allowed(u auth.User, rt route) bool {
	if u.Admin || len(rt.Allow) == 0 {
		return true
	}
	for _, a := range rt.Allow {
		if group, ok := strings.CutPrefix(a, "group:"); ok {
			for _, g := range u.Groups {
				if g == group {
					return true
				}
			}
		} else if a == u.Username {
			return true
		}
	}
	return false
}

// warnUnknownAllow logs, once each, allow entries that name nobody. A
// manifest may be written before its users exist, so this is a warning, not
// a refusal. Callers hold g.routes.mu.
func (g *Gateway) warnUnknownAllow(service string, allow []string) {
	if len(allow) == 0 {
		return
	}
	var users []auth.User
	for _, a := range allow {
		key := "allow:" + service + ":" + a
		if g.routes.skipped[key] {
			continue
		}
		if users == nil {
			var err error
			if users, err = g.auth.ListUsers(); err != nil {
				return
			}
		}
		if !namesSomeone(a, users) {
			g.routes.skipped[key] = true
			g.lg("service", service).Warnf("gateway: %s: allow names %q, which matches no user or group yet", service, a)
		}
	}
}

func namesSomeone(entry string, users []auth.User) bool {
	group, isGroup := strings.CutPrefix(entry, "group:")
	for _, u := range users {
		if !isGroup && u.Username == entry {
			return true
		}
		for _, g := range u.Groups {
			if isGroup && g == group {
				return true
			}
		}
	}
	return false
}

// Station states, in the order the catalog lists them.
const (
	stateUp       = "up"
	stateStarting = "starting"
	stateDown     = "down"
	stateStopped  = "stopped" // stopped on purpose: not running, but nothing is wrong
)

// station is one app as the catalog draws it.
type station struct {
	Name        string // the service name, for the access check and commands
	Title       string // what to call it
	Description string
	URL         string
	Addr        string // the address without a scheme, for reading
	State       string
	Label       string // the state in words
	Reason      string // why it isn't up, in words
	Command     string // what an admin runs to look closer
	Hidden      bool
	// Looping is an app down in a crash loop: the supervisor is still
	// trying it, so it may come back, but slowly enough not to watch closely.
	Looping bool
	// Public is whether the internet reaches the app's public paths or its
	// MCP endpoint now, through Funnel. Only an admin is shown it.
	Public bool
	Usage  *usageView // nil when there's nothing measured to show
	// PublicWhat says which of them, for the badge's title.
	PublicWhat string
	// GatewayOnly is whether the app has no tailnet node of its own, by
	// its manifest's visibility. Only an admin is shown it.
	GatewayOnly bool
	// Overdue is why the app's scheduled backups look like they aren't
	// happening. Only an admin is shown it.
	Overdue string

	// For an admin, when the portal can control apps.
	Quick  *appAction  // the one step that brings it back, outside the menu
	Acts   []appAction // the Manage menu
	Busy   string      // what's under way instead, in words
	Done   string      // how the last action went, in words
	Failed bool
	Alert  bool // a failure new enough to announce

	// Settings are what an admin sets for this app alone, under its menu.
	Settings *appSettings
}

// stations lists the apps u may open, running first.
func (g *Gateway) stations(u auth.User) []station {
	var out []station
	for _, rt := range g.routes.all() {
		if !allowed(u, rt) || (rt.Hidden && !u.Admin) {
			continue
		}
		origin := g.appOrigin(rt.Name)
		st := station{
			Name:        rt.Name,
			Title:       rt.Title,
			Description: rt.Description,
			URL:         origin + "/",
			Addr:        strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://"),
			Hidden:      rt.Hidden,
			Public:      u.Admin && (rt.Funnel || rt.MCPFunnel) && rt.FunnelState == "on",
			GatewayOnly: u.Admin && rt.GatewayOnly,
		}
		if u.Admin {
			st.Overdue = rt.BackupOverdue
		}
		if st.Public {
			st.PublicWhat = publicWhat(rt)
		}
		if st.Title == "" {
			st.Title = titleCase(rt.Name)
		}
		st.State, st.Label, st.Reason = g.describe(rt)
		st.Looping = g.crashLooping(rt)
		// Stopped on purpose, there's nothing to look closer at.
		if st.State != stateUp && st.State != stateStopped && u.Admin {
			st.Command = "outpost status " + rt.Name
		}
		st.Usage = g.usageOf(rt.Name, st.Title)
		// The sampler only notices every half minute; until then the row
		// would show an app with no process still using a CPU and memory.
		if st.Usage != nil && st.State != stateUp {
			st.Usage.dropLive()
		}
		out = append(out, st)
	}
	rank := map[string]int{stateUp: 0, stateStarting: 1, stateDown: 2, stateStopped: 3}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].State] != rank[out[j].State] {
			return rank[out[i].State] < rank[out[j].State]
		}
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	return out
}

// describe turns the supervisor's account of a service into a state and the
// words for it. Backoff detail stays in `outpost status`; the catalog says
// only what someone deciding whether to tap needs, which includes how many
// times an app restarting has crashed.
func (g *Gateway) describe(rt route) (state, label, reason string) {
	switch {
	case rt.Status == "running":
		return stateUp, "Running", ""
	case rt.Status == "starting":
		return stateStarting, "Starting", "Starting up"
	case rt.Desired == "stopped":
		return stateStopped, "Stopped", "Stopped on purpose"
	case rt.Halted && rt.RestartCount == 0:
		// Halted on its first exit, by a restart policy that doesn't restart
		// it: there were no repeated crashes to count. After a daemon restart
		// the status reads stopped either way, so only a failure still on
		// record is called a crash.
		if rt.Status == "failed" {
			return stateDown, "Down", "Crashed, and isn't set to restart"
		}
		return stateDown, "Down", "Stopped, and isn't set to restart"
	case rt.Halted:
		return stateDown, "Down", fmt.Sprintf("Stopped after %s", crashes(rt.RestartCount))
	case !rt.NextAttempt.IsZero() && rt.NextAttempt.After(g.now()):
		// A count past the first crash is what tells a crash loop from a
		// one-off, so the portal says it rather than leaving it to the CLI.
		crashed := "Crashed"
		if rt.RestartCount > 1 {
			crashed = fmt.Sprintf("Crashed %d times", rt.RestartCount)
		}
		// Past a few crashes in a row it isn't coming up, whatever the
		// supervisor tries next: it's down, and counted with the down (#173).
		state, label := stateStarting, "Restarting"
		if rt.RestartCount >= crashLoopAt {
			state, label = stateDown, "Down"
		}
		wait := rt.NextAttempt.Sub(g.now()).Round(time.Second)
		if wait < time.Second {
			return state, label, crashed + "; trying again now"
		}
		return state, label, fmt.Sprintf("%s; trying again in %s", crashed, wait)
	case rt.Status == "unhealthy":
		return stateDown, "Down", "Not answering its health check"
	case rt.Status == "failed":
		return stateDown, "Down", "Crashed"
	default:
		return stateDown, "Down", "Not running"
	}
}

// crashLoopAt is how many crashes in a row make a restarting app a crash
// loop, shown as down.
const crashLoopAt = 3

// crashLooping is whether describe calls rt down for crashing in a loop,
// with the supervisor still set to try it again.
func (g *Gateway) crashLooping(rt route) bool {
	return rt.Status != "running" && rt.Status != "starting" && rt.Desired != "stopped" && !rt.Halted &&
		rt.RestartCount >= crashLoopAt && !rt.NextAttempt.IsZero() && rt.NextAttempt.After(g.now())
}

func crashes(n int) string {
	if n == 1 {
		return "1 crash"
	}
	return fmt.Sprintf("%d crashes", n)
}

// counts is the stations by state, for the line under the portal's name.
type counts struct {
	Up, Starting, Down, Stopped int
}

func tally(sts []station) counts {
	var c counts
	for _, s := range sts {
		switch s.State {
		case stateUp:
			c.Up++
		case stateStarting:
			c.Starting++
		case stateStopped:
			c.Stopped++
		default:
			c.Down++
		}
	}
	return c
}

// denied is the page for someone signed in who may not open an app: a plain
// answer, not a redirect back into a login that would only end here again.
func (g *Gateway) denied(w http.ResponseWriter, r *http.Request, rt route, u auth.User) {
	noteRefused(r, "not allowed")
	g.activity.failed(EventDenied, fmt.Sprintf("for %s to %s", u.Username, rt.Name), false)
	title := rt.Title
	if title == "" {
		title = rt.Name
	}
	g.render(w, r, http.StatusForbidden, "message", pageData{
		Title:    "No access to " + title,
		Message:  "Your account can't open " + title + ". Whoever runs this Outpost can add you to its allow list.",
		Link:     g.portalOrigin + "/",
		LinkText: "Back to apps",
	})
}

// portalLink is the catalog's address, for links home from app hosts.
func (g *Gateway) portalLink() string { return g.portalOrigin + "/" }

// signedOutURL is where a logout lands: the sign-in page, saying so.
func (g *Gateway) signedOutURL() string {
	return g.portalOrigin + "/login?" + url.Values{"out": {"1"}}.Encode()
}

// titleCase is the catalog's name for an app whose manifest gives no title:
// its service name with each word capitalised and the separators read as
// spaces, so "tasking" shows as "Tasking" and "home-assistant" as "Home
// Assistant". Only the first letter of each word changes, so "yarr2" or
// "iOS" stay as written apart from that.
func titleCase(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	if len(words) == 0 {
		return name
	}
	for i, w := range words {
		r, size := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(r)) + w[size:]
	}
	return strings.Join(words, " ")
}

// publicWhat is the badge's title: what of an app the internet reaches.
func publicWhat(rt route) string {
	const mcp = "its MCP endpoint, for internet access tokens"
	switch {
	case rt.Funnel && rt.MCPFunnel:
		return "The internet reaches its public paths and " + mcp + ", through Funnel"
	case rt.MCPFunnel:
		return "The internet reaches " + mcp + ", through Funnel"
	}
	return "The internet reaches its public paths, through Funnel"
}
