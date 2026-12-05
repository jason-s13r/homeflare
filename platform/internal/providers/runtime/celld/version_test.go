package celld

import "testing"

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"celld 0.6.3\nhomeflare: media\n": "0.6.3",
		"celld 0.6.3":                     "0.6.3",
		"":                                "",
		"something else\n":                "",
	} {
		if got := ParseVersion(in); got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
