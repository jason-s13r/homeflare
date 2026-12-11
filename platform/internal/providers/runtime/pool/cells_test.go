package pool

import "testing"

// The folder names workerd's cluster storage gives namespaces, as seen in a
// pool's bucket.
func TestNamespaceHash(t *testing.T) {
	for key, want := range map[string]string{
		"pooltest-Counter": "1TK5qcPo-fO0_0VgWiJIbQ",
		"tessera-GameRoom": "XYMWK3bhF52xhCyqR1gI2Q",
	} {
		if got := NamespaceHash(key); got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
}
