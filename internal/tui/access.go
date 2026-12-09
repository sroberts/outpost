package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// AccessOps sets who may open an app, over its manifest's allow. Who may
// now comes with the service list.
type AccessOps interface {
	AccessAllow(service string, allow []string) (string, error)
	AccessEveryone(service string) (string, error)
	AccessReset(service string) (string, error)
}

func (m Model) accessOps() (AccessOps, bool) { x, ok := m.client.(AccessOps); return x, ok }

func hasAccessOps(m Model) bool { _, ok := m.accessOps(); return ok }

func accessActions() []action {
	svcField := text("service", "service", "name")
	// selectedAccess fills in who may open the selected app now.
	selectedAccess := func(m Model) vals {
		v := vals{"service": m.selectedName(), "allow": "everyone"}
		if s, ok := m.selected(); ok && len(s.Allow) > 0 {
			v["allow"] = strings.Join(s.Allow, " ")
		}
		return v
	}
	return []action{
		{id: "access", group: "Access", title: "who can open an app", about: "everyone, or only some people and groups; admins open every app either way",
			// Not optional: like the socket, which wants everyone said, a
			// field cleared by mistake mustn't open the app to all.
			fields:  []formField{svcField, text("allow", "who", "everyone, or usernames and group:<name>, space separated")},
			prefill: selectedAccess, needs: hasAccessOps,
			confirm: func(v vals) string {
				who := strings.TrimSpace(v["allow"])
				if isEveryone(who) {
					return "Let everyone who can sign in open " + v["service"] + "?"
				}
				return "Let only " + who + " open " + v["service"] + "? Anyone else is refused; admins aren't."
			},
			run: func(m Model, v vals) (Model, tea.Cmd) {
				x, _ := m.accessOps()
				who := strings.TrimSpace(v["allow"])
				return busy(m, "applying", do("access", v["service"], func() (string, error) {
					if isEveryone(who) {
						return x.AccessEveryone(v["service"])
					}
					return x.AccessAllow(v["service"], list(who))
				}))
			}, covers: []string{"ipc:AccessAllow", "ipc:AccessEveryone", "cli:access"}},
		{id: "access-reset", group: "Access", title: "who can open it, as the manifest says", about: "drop what was set over the manifest's allow",
			fields: []formField{svcField}, prefill: selectedService, needs: hasAccessOps,
			confirm: func(v vals) string {
				return "Go back to " + v["service"] + "'s manifest for who may open it?"
			},
			run: func(m Model, v vals) (Model, tea.Cmd) {
				x, _ := m.accessOps()
				return busy(m, "applying", do("access", v["service"], func() (string, error) { return x.AccessReset(v["service"]) }))
			}, covers: []string{"ipc:AccessReset"}},
	}
}

// isEveryone reads "everyone" in the access form, however it's written.
// Nothing else, a blank included, means it.
func isEveryone(who string) bool { return strings.EqualFold(strings.TrimSpace(who), "everyone") }
