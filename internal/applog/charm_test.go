package applog

import "testing"

// charmbracelet/log, which soft-serve and many Go tools use, names its levels
// in four letters: DEBU, INFO, WARN, ERRO, FATA. Outpost's own LevelTags do
// the same, so a line it wrote must read back at its level.
func TestLeadingLevel_FourLetterTags(t *testing.T) {
	for line, want := range map[string]string{
		"2026-11-29 21:02:16 ERRO http.auth: failed to get user": LevelError,
		"2026-11-29 21:02:16 DEBU ssh: connection opened":        LevelDebug,
		"FATA could not open database":                           LevelError,
		"[erro] refused":                                         LevelError,
		"ERROR db locked":                                        LevelError,
		"ERR db locked":                                          LevelError,
		"ERRONEOUS input is fine":                                LevelNone,
	} {
		if got := leadingLevel(line); got != want {
			t.Errorf("leadingLevel(%q) = %q, want %q", line, got, want)
		}
	}
	for level, tag := range LevelTags {
		if got := leadingLevel(tag + " something"); got != level {
			t.Errorf("Outpost's own tag %s reads back as %q, want %q", tag, got, level)
		}
	}
	if got := TrimLevel("2026-11-29 21:02:16 ERRO http: refused"); got != "http: refused" {
		t.Errorf("TrimLevel = %q", got)
	}
}
