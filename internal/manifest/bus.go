package manifest

import (
	"errors"
	"fmt"
	"strings"
)

// Bus declares which events a service publishes and subscribes to on Outpost's
// event bus. Publishes are relative to outpost.<service>. (for example
// "workout.moved"); Subscribes are full subjects starting with "outpost."
// (for example "outpost.span.proposal.accepted" or "outpost.domestique.>").
type Bus struct {
	Publishes  []string `toml:"publishes"`
	Subscribes []string `toml:"subscribes"`
}

// BusPublishSubjects returns the full NATS subjects this service declared
// under [bus].publishes, prefixed with "outpost.<name>.".
func (s *Service) BusPublishSubjects() []string {
	if len(s.Bus.Publishes) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.Bus.Publishes))
	for _, p := range s.Bus.Publishes {
		out = append(out, "outpost."+s.Name+"."+p)
	}
	return out
}

// BusSubscribeSubjects returns the subjects this service declared under
// [bus].subscribes.
func (s *Service) BusSubscribeSubjects() []string {
	if len(s.Bus.Subscribes) == 0 {
		return nil
	}
	out := make([]string, len(s.Bus.Subscribes))
	copy(out, s.Bus.Subscribes)
	return out
}

func (s *Service) validateBus() []error {
	var errs []error

	// The name becomes the token in outpost.<name>.>, so a dot or wildcard
	// in it would reach into another app's subjects. Only a service that
	// asks for the bus is held to it; the bus leaves any other such name out.
	if len(s.Bus.Publishes) > 0 || len(s.Bus.Subscribes) > 0 {
		if s.Name == "dlq" {
			errs = append(errs, fmt.Errorf("bus: name %q is reserved for the dead-letter queue; rename the service", s.Name))
		} else if !validBusAppName(s.Name) {
			errs = append(errs, fmt.Errorf("bus: name %q can't be a subject token; use only letters, digits, '-' or '_'", s.Name))
		}
	}

	return append(errs, s.Bus.entryErrors()...)
}

// ValidateBus checks a [bus] table's entries on their own, for one that
// isn't in a manifest yet, such as a release's outpost.toml. What depends on
// the service's name is checked once it has one.
func ValidateBus(b Bus) error {
	return errors.Join(b.entryErrors()...)
}

func (b Bus) entryErrors() []error {
	var errs []error
	seenPub := make(map[string]bool, len(b.Publishes))
	for _, p := range b.Publishes {
		if err := validateBusPublish(p); err != nil {
			errs = append(errs, fmt.Errorf("bus.publishes %q: %w", p, err))
			continue
		}
		if seenPub[p] {
			errs = append(errs, fmt.Errorf("bus.publishes %q: duplicate entry", p))
			continue
		}
		seenPub[p] = true
	}

	seenSub := make(map[string]bool, len(b.Subscribes))
	for _, sub := range b.Subscribes {
		if err := validateBusSubscribe(sub); err != nil {
			errs = append(errs, fmt.Errorf("bus.subscribes %q: %w", sub, err))
			continue
		}
		if seenSub[sub] {
			errs = append(errs, fmt.Errorf("bus.subscribes %q: duplicate entry", sub))
			continue
		}
		seenSub[sub] = true
	}

	return errs
}

// validateBusPublish checks a publish suffix like "workout.moved".
func validateBusPublish(entry string) error {
	if entry == "" {
		return fmt.Errorf("must not be empty")
	}
	if strings.HasPrefix(entry, "outpost.") {
		return fmt.Errorf("omit the outpost.<app>. prefix (write %q as <object>.<action>)", entry)
	}
	tokens := strings.Split(entry, ".")
	if len(tokens) < 2 {
		return fmt.Errorf("want <object>.<action>, like workout.moved")
	}
	// outpost.<app>. plus these must fit the event stream's 6-token subjects.
	if len(tokens) > 4 {
		return fmt.Errorf("at most 4 tokens after outpost.<app>. (the event stream stores no longer subjects)")
	}
	for _, tok := range tokens {
		if !validBusToken(tok) {
			return fmt.Errorf("token %q must use only lowercase letters, digits, '-' or '_' (no wildcards)", tok)
		}
	}
	return nil
}

// validateBusSubscribe checks a declared subscription subject like
// "outpost.span.proposal.accepted" or "outpost.domestique.>".
func validateBusSubscribe(sub string) error {
	if sub == "" {
		return fmt.Errorf("must not be empty")
	}
	tokens := strings.Split(sub, ".")
	if len(tokens) < 2 || tokens[0] != "outpost" {
		return fmt.Errorf("must start with \"outpost.\" (for example outpost.span.proposal.accepted)")
	}
	if tokens[1] == "dlq" {
		return fmt.Errorf("outpost.dlq.* is reserved for Outpost's dead-letter queue")
	}
	for i, tok := range tokens[1:] {
		if tok == ">" {
			if i != len(tokens)-2 {
				return fmt.Errorf("wildcard '>' may only be the last token")
			}
			continue
		}
		if tok == "*" {
			continue
		}
		if !validBusToken(tok) {
			return fmt.Errorf("token %q must use only lowercase letters, digits, '-', '_', '*' or trailing '>'", tok)
		}
	}
	return nil
}

func validBusAppName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

func validBusToken(tok string) bool {
	if tok == "" {
		return false
	}
	for _, r := range tok {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}
