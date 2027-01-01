package config

import (
	"fmt"
	"strings"
)

// Tasks is who may have tasks: prompts Outpost's LLM runs against apps'
// tools. See docs/design/tasks.md.
type Tasks struct {
	// Users is "all" (the default) or "admins". Anyone's task reaches only
	// what they can; this is for an LLM the operator pays for by the token.
	Users string `toml:"users"`
}

// Who may have tasks.
const (
	TasksForAll    = "all"
	TasksForAdmins = "admins"
)

// Allows is whether a user, an admin or not, may have tasks.
func (t Tasks) Allows(admin bool) bool { return admin || t.Users != TasksForAdmins }

func (t Tasks) validate() error {
	switch t.Users {
	case "", TasksForAll, TasksForAdmins:
		return nil
	}
	return fmt.Errorf("users = %q: want %q or %q", t.Users, TasksForAll, TasksForAdmins)
}

// render writes [tasks] only when something in it is set, so a file that
// never mentioned it is written as it was.
func (t Tasks) render(b *strings.Builder) {
	if t == (Tasks{}) {
		return
	}
	b.WriteString("\n[tasks]\n")
	b.WriteString("# Who may have tasks, which use the LLM: \"all\" or \"admins\".\n")
	fmt.Fprintf(b, "users = %q\n", t.Users)
}
