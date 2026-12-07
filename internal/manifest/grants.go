package manifest

import (
	"fmt"
	"regexp"
)

// Grants are what the operator gives a service from what Outpost holds: the
// shared secrets it is started with, whether it may send mail as the
// account, and the AI models it may use. A manifest declares them so an app
// added with a manifest alone works from its first start. They are the
// defaults: an admin's decision in the portal or the CLI about one of them
// is kept and wins over the manifest. A publisher's outpost.toml, read by
// `outpost add`, can't declare any of them.

// MailGrant is what a service may do with the account's mail. Reading its
// own mail needs no grant.
type MailGrant struct {
	// Send lets it send mail as the account.
	Send bool `toml:"send"`
}

// AIGrant is which of the AI models a service may use, on top of every app
// config.toml or the portal already gives them to.
type AIGrant struct {
	LLM     bool `toml:"llm"`
	System1 bool `toml:"system1"`
}

// secretNameRE is internal/secrets' rule for a secret's name, kept here so
// the manifest package needn't import the store.
var secretNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (s *Service) validateGrants() []error {
	var errs []error
	seen := map[string]bool{}
	for _, name := range s.Secrets {
		if !secretNameRE.MatchString(name) {
			errs = append(errs, fmt.Errorf("secrets: %q isn't a secret name: lower-case letters, digits, '.', '_' and '-', up to 64", name))
			continue
		}
		if seen[name] {
			errs = append(errs, fmt.Errorf("secrets: %q is listed twice", name))
		}
		seen[name] = true
	}
	return errs
}
