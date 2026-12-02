package telemetry

import "testing"

func TestValidApp(t *testing.T) {
	for app, want := range map[string]bool{
		"hello":                    true,
		"@jellyfin.homeflare.test": true,
		"":                         false,
		"@":                        false,
		"a.b":                      false,
		"../x":                     false,
		"@..":                      false,
		"@a/b":                     false,
		"@.hidden":                 false,
	} {
		if got := validApp(app); got != want {
			t.Errorf("validApp(%q) = %v, want %v", app, got, want)
		}
	}
}
