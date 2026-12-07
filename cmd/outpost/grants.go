package main

import (
	"sort"
	"strings"
	"sync"

	"github.com/charmbracelet/log"

	"github.com/sroberts/outpost/internal/ai"
	"github.com/sroberts/outpost/internal/mail"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/secrets"
)

// manifestGrants hands what each manifest declares (its secrets, mail
// sending and AI models) to the stores that decide them, on every apply and
// before any service starts, so an app added with a manifest alone has them
// from its first start. Each store keeps an admin's own decision over the
// manifest's.
type manifestGrants struct {
	secrets *secrets.Store
	ai      *ai.Service
	mail    *mail.Service
	lg      *log.Logger

	mu sync.Mutex
	// said is what was last warned about, so an apply that changes nothing
	// (every manifest edit applies them all) doesn't say it all again.
	said map[string]bool
}

func (m *manifestGrants) apply(services []*manifest.Service) {
	declSecrets := map[string][]string{}
	declAI := map[string][]string{}
	declMail := map[string]bool{}
	var warns []string
	for _, svc := range services {
		if len(svc.Secrets) > 0 {
			declSecrets[svc.Name] = append([]string(nil), svc.Secrets...)
		}
		if svc.Mail.Send {
			declMail[svc.Name] = true
		}
		if svc.AI.LLM {
			declAI[ai.LLM] = append(declAI[ai.LLM], svc.Name)
		}
		if svc.AI.System1 {
			declAI[ai.System1] = append(declAI[ai.System1], svc.Name)
		}
		if keys := svc.UnknownKeys(); len(keys) > 0 {
			sort.Strings(keys)
			warns = append(warns, svc.Name+": ignoring unknown manifest keys "+strings.Join(keys, ", ")+"; check the spelling against the manifest reference")
		}
	}
	for _, apps := range declAI {
		sort.Strings(apps)
	}
	if m.secrets != nil {
		warns = append(warns, m.secrets.SetDeclared(declSecrets)...)
	}
	if m.ai != nil {
		m.ai.SetDeclared(declAI)
	}
	if m.mail != nil {
		m.mail.SetDeclaredSenders(declMail)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	now := map[string]bool{}
	for _, w := range warns {
		now[w] = true
		if !m.said[w] && m.lg != nil {
			m.lg.Warn(w)
		}
	}
	m.said = now
}

// forget drops the admin decisions kept for a service that has been
// removed, so an app added again under its name starts from its manifest.
func (m *manifestGrants) forget(service string) {
	if m.secrets != nil {
		if err := m.secrets.ForgetService(service); err != nil && m.lg != nil {
			m.lg.Error(err.Error())
		}
	}
	if m.ai != nil {
		if err := m.ai.ForgetApp(service); err != nil && m.lg != nil {
			m.lg.Error(err.Error())
		}
	}
	if m.mail != nil {
		if err := m.mail.ResetSend(service, "outpost"); err != nil && m.lg != nil {
			m.lg.Error(err.Error())
		}
	}
}
