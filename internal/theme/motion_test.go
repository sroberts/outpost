package theme

import (
	"strconv"
	"strings"
	"testing"
)

func ms(t *testing.T, v string) float64 {
	t.Helper()
	n, err := strconv.ParseFloat(strings.TrimSuffix(v, "ms"), 64)
	if err != nil || !strings.HasSuffix(v, "ms") {
		t.Fatalf("%q isn't in ms", v)
	}
	return n
}

// Motion is quick, the same by day and by night, and a hover is never slower
// than something entering.
func TestPresets_Motion(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for _, k := range []string{"duration-fast", "duration", "ease"} {
			if th.Light[k] != th.Dark[k] {
				t.Errorf("%s: %s is %q by day and %q by night", name, k, th.Light[k], th.Dark[k])
			}
		}
		fast, slow := ms(t, th.Light["duration-fast"]), ms(t, th.Light["duration"])
		if fast > slow || slow > 300 {
			t.Errorf("%s: duration-fast %v, duration %v; want fast ≤ duration ≤ 300ms", name, fast, slow)
		}
	}
	if d := Default(); d.Dark["duration"] != "200ms" || d.Dark["ease"] != "cubic-bezier(0.16, 1, 0.3, 1)" {
		t.Errorf("night's motion isn't the portal's 0.2s on the station's curve: %s %s", d.Dark["duration"], d.Dark["ease"])
	}
}

// Every stylesheet, in every mode, ends by stilling motion for a viewer who
// asked for less, after the dark block so it wins over that too.
func TestCSS_ReducedMotionComesLast(t *testing.T) {
	for _, mode := range []string{ModeAuto, ModeLight, ModeDark} {
		css := mustResolveMode(t, "paper", mode).CSS()
		i := strings.Index(css, "@media (prefers-reduced-motion: reduce)")
		if i < 0 || strings.LastIndex(css, "@media") != i {
			t.Fatalf("%s: the reduced-motion block isn't last:\n%s", mode, css)
		}
		tail := css[i:]
		for _, k := range []string{"--op-duration-fast: 0ms;", "--op-duration: 0ms;"} {
			if !strings.Contains(tail, k) {
				t.Errorf("%s: reduced motion doesn't set %s", mode, k)
			}
		}
		if strings.Contains(tail, "--op-ease") || strings.Contains(tail, "--op-bg") {
			t.Errorf("%s: reduced motion changes more than durations:\n%s", mode, tail)
		}
	}
}

func TestCheck_Motion(t *testing.T) {
	for _, c := range []struct {
		k  kind
		ok []string
		no []string
	}{
		{kindDuration,
			[]string{"0ms", "120ms", "0.2s", "1.5s"},
			[]string{"0", "200", "-1ms", "2m", "200ms;", "calc(1ms)", "var(--x)"}},
		{kindEase,
			[]string{"linear", "ease", "ease-out", "ease-in-out", "cubic-bezier(0.16, 1, 0.3, 1)", "cubic-bezier(.2,0,0,1)", "cubic-bezier(0.3, -0.5, 0.7, 1.5)"},
			[]string{"", "bounce", "cubic-bezier(1.2, 0, 0, 1)", "cubic-bezier(-0.1, 0, 0, 1)", "cubic-bezier(0, 0, 1)", "steps(4)", "cubic-bezier(0, 0, 0, 1); x: y", "cubic-bezier(0, 0, 0, 1)}", "linear(0, 1)"}},
	} {
		for _, v := range c.ok {
			if err := check(c.k, v); err != nil {
				t.Errorf("%q refused: %v", v, err)
			}
		}
		for _, v := range c.no {
			if err := check(c.k, v); err == nil {
				t.Errorf("%q accepted", v)
			}
		}
	}
}

// An operator can stop all motion for everyone by overriding the durations.
func TestResolve_MotionOff(t *testing.T) {
	off := map[string]string{"duration-fast": "0ms", "duration": "0ms"}
	th, err := Resolve("paper", "", off, off)
	if err != nil {
		t.Fatal(err)
	}
	if th.Light["duration"] != "0ms" || th.Dark["duration-fast"] != "0ms" {
		t.Errorf("light %q, dark %q", th.Light["duration"], th.Dark["duration-fast"])
	}
}
