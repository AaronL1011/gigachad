package presence

import "testing"

func TestKeysRoundTripAnyActor(t *testing.T) {
	for _, s := range []string{"0198c3a2-7f00-7000-8000-000000000000", "anonymous", "a.b*c>d e", "ünï=code", ""} {
		enc := sanitize(s)
		for _, c := range enc {
			if c == '.' || c == '*' || c == '>' || c == ' ' {
				t.Fatalf("%q → %q has a separator", s, enc)
			}
		}
		if got := unsanitize(enc); got != s {
			t.Fatalf("%q → %q → %q", s, enc, got)
		}
	}
}
