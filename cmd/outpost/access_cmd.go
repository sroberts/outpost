package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/sroberts/outpost/internal/ipc"
	"github.com/sroberts/outpost/internal/supervisor"
)

const accessUsage = `usage:
  outpost access <service>                  who may open it, and whether that's the manifest's
  outpost access <service> --allow A...     only these: usernames and group:<name> (repeatable)
  outpost access <service> --everyone       everyone who can sign in
  outpost access <service> --reset          go back to the manifest's allow
Admins open every app either way.`

// cmdAccess sets who may open an app, over its manifest's allow, as each
// app's Manage menu in the portal does.
func (a *app) cmdAccess(args []string) error {
	fs := flag.NewFlagSet("access", flag.ContinueOnError)
	fs.SetOutput(a.err)
	var allow repeated
	fs.Var(&allow, "allow", "a username or group:<name> who may open it (repeatable)")
	everyone := fs.Bool("everyone", false, "let everyone who can sign in open it")
	reset := fs.Bool("reset", false, "go back to the manifest's allow")
	service, err := parseServiceCommand(fs, "access", args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(a.out, accessUsage)
			return nil
		}
		return err
	}
	n := 0
	for _, set := range []bool{len(allow) > 0, *everyone, *reset} {
		if set {
			n++
		}
	}
	if n > 1 {
		return errors.New("access: give one of --allow, --everyone and --reset")
	}
	switch {
	case *reset:
		return a.secretDo(func(c *ipc.Client) (string, error) { return c.AccessReset(service) })
	case *everyone:
		return a.secretDo(func(c *ipc.Client) (string, error) { return c.AccessEveryone(service) })
	case len(allow) > 0:
		return a.secretDo(func(c *ipc.Client) (string, error) { return c.AccessAllow(service, allow) })
	}
	c, err := a.daemon()
	if err != nil {
		return err
	}
	st, err := c.Status(service)
	if err != nil {
		return err
	}
	fmt.Fprint(a.out, describeAccess(st))
	return nil
}

// describeAccess says who may open s, and where that comes from.
func describeAccess(s supervisor.ServiceStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-10s%s\n", "opens for", allowList(s.Allow))
	if s.AllowFromPortal {
		fmt.Fprintf(&b, "%-10s%s\n", "set", "on the portal, over the manifest's "+allowList(s.ManifestAllow)+" (--reset to go back)")
	} else {
		fmt.Fprintf(&b, "%-10s%s\n", "set", "by the manifest")
	}
	fmt.Fprintf(&b, "%-10s%s\n", "admins", "open every app either way")
	return b.String()
}

func allowList(allow []string) string {
	if len(allow) == 0 {
		return "everyone"
	}
	return strings.Join(allow, ", ")
}
