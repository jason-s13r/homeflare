package safepath

import "testing"

func TestName(t *testing.T) {
	for s, want := range map[string]bool{
		"default": true, "palm-staging": true, "20261217T080000": true, "a.b": true, "abc_1": true,
		"": false, ".": false, "..": false, ".hidden": false, "a/b": false, `a\b`: false, "../x": false, "a b": false,
	} {
		if Name(s) != want {
			t.Errorf("%q: got %v", s, !want)
		}
	}
	if _, err := Join("/x", "apps", ".."); err == nil {
		t.Error("Join allowed ..")
	}
	if p, err := Join("/x", "apps", "hello"); err != nil || p != "/x/apps/hello" {
		t.Errorf("Join = %q, %v", p, err)
	}
}
