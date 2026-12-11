package pool

import (
	"slices"
	"testing"
)

// Crons from the project ([]any) and the stored schedules ([]string).
func TestAppFromConfigCrons(t *testing.T) {
	for _, crons := range []any{[]any{"* * * * *"}, []string{"* * * * *"}} {
		a, err := appFromConfig("x", map[string]any{"triggers": map[string]any{"crons": crons}})
		if err != nil || !slices.Equal(a.Crons, []string{"* * * * *"}) {
			t.Errorf("%T: %v %v", crons, a.Crons, err)
		}
	}
}
