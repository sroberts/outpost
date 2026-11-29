package applog

import "testing"

func TestEscape(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"plain text, café, 日本", "plain text, café, 日本"},
		{"a\tb", "a\tb"},
		{"GET /x\x1b]52;c;ZXZpbA==\x07", `GET /x\x1b]52;c;ZXZpbA==\x07`},
		{"\x1b[2J\x1b[Hfake", `\x1b[2J\x1b[Hfake`},
		{"line\nnext\r", `line\nnext\r`},
		{"c1 \u009b31m", `c1 \x9b31m`},
		{"bad \x9b byte", `bad \x9b byte`},
		{"del \x7f", `del \x7f`},
		{"evil\u202etxt.exe", `evil\u202etxt.exe`},
		{"� stays", "� stays"},
	} {
		if got := Escape(c.in); got != c.want {
			t.Errorf("Escape(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// An access log entry is a request as a client sent it; read back, its path
// must not reach a terminal as an escape.
func TestParseAccess_PathEscapedWhenPrinted(t *testing.T) {
	r := ParseAccess(`{"time":"2026-11-28T10:00:00Z","method":"GET","host":"tasking.tail.ts.net","path":"/x\u001b]0;pwned\u0007","status":404}`)
	if got := Escape(r.Message); got != `GET tasking.tail.ts.net/x\x1b]0;pwned\x07 404` {
		t.Errorf("message printed as %q", got)
	}
}
