package supervisor

import (
	"slices"
	"strings"
	"testing"
)

// fakeAllowExposure is fakeExposure with the portal's allow settings too.
type fakeAllowExposure struct {
	fakeExposure
	allow map[string][]string
}

func (f *fakeAllowExposure) AllowOverride(service string) ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.allow[service]
	return a, ok
}

// The portal's allow wins over the manifest's, including "everyone" over a
// manifest that names people, and status says what the manifest has;
// forgetting it puts the manifest's back.
func TestExposure_PortalSetsAllow(t *testing.T) {
	h := newHarness(t)
	ex := &fakeAllowExposure{allow: map[string][]string{"alpha": {"jo", "group:family"}, "beta": {}}}
	h.sup.exposure = ex
	h.writeManifest("alpha", "")
	h.writeManifest("beta", `allow = ["kim"]`)
	h.writeManifest("gammas", `allow = ["kim"]`)
	h.apply()

	if st := exposureStatus(t, h, "alpha"); !slices.Equal(st.Allow, []string{"jo", "group:family"}) || !st.AllowFromPortal || len(st.ManifestAllow) != 0 {
		t.Errorf("alpha = allow %v, from portal %v, manifest %v", st.Allow, st.AllowFromPortal, st.ManifestAllow)
	}
	if st := exposureStatus(t, h, "beta"); len(st.Allow) != 0 || !st.AllowFromPortal || !slices.Equal(st.ManifestAllow, []string{"kim"}) {
		t.Errorf("beta = allow %v, from portal %v, manifest %v", st.Allow, st.AllowFromPortal, st.ManifestAllow)
	}
	if st := exposureStatus(t, h, "gammas"); !slices.Equal(st.Allow, []string{"kim"}) || st.AllowFromPortal {
		t.Errorf("gammas, which the portal never set = %+v", st)
	}

	ex.mu.Lock()
	ex.allow = nil
	ex.mu.Unlock()
	h.apply()
	if st := exposureStatus(t, h, "beta"); !slices.Equal(st.Allow, []string{"kim"}) || st.AllowFromPortal {
		t.Errorf("beta after a reset = %+v", st)
	}
}

// A setting the manifest's rules refuse is left out and logged, and the
// manifest's allow stands.
func TestExposure_AnAllowThatDoesntApplyIsLeftOut(t *testing.T) {
	h := newHarness(t)
	h.sup.exposure = &fakeAllowExposure{allow: map[string][]string{"alpha": {"Not A Name"}}}
	var logs []string
	h.sup.logf = func(format string, args ...any) { logs = append(logs, format) }
	h.writeManifest("alpha", `allow = ["kim"]`)
	h.apply()
	if st := exposureStatus(t, h, "alpha"); !slices.Equal(st.Allow, []string{"kim"}) || st.AllowFromPortal {
		t.Errorf("alpha took a setting the rules refuse: %+v", st)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "who may open it doesn't apply") {
		t.Errorf("not logged: %v", logs)
	}
}
