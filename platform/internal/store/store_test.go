package store

import (
	"testing"
	"time"
)

func TestPruneExpired(t *testing.T) {
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Minute), now.Add(time.Minute)
	st := State{
		Sessions: []Session{{Hash: "old", ExpiresOn: past}, {Hash: "new", ExpiresOn: future}},
		Tokens: []Token{
			{ID: "b-old", Name: BuildTokenPrefix + "1 (app)", ExpiresOn: &past},
			{ID: "b-new", Name: BuildTokenPrefix + "2 (app)", ExpiresOn: &future},
			{ID: "mine", Name: "CI", ExpiresOn: &past}, // a person's token stays
		},
	}
	sessions, tokens := st.PruneExpired(now)
	if sessions != 1 || tokens != 1 || len(st.Sessions) != 1 || st.Sessions[0].Hash != "new" {
		t.Fatalf("pruned %d sessions, %d tokens: %+v", sessions, tokens, st.Sessions)
	}
	if len(st.Tokens) != 2 || st.Tokens[0].ID != "b-new" || st.Tokens[1].ID != "mine" {
		t.Fatalf("tokens %+v", st.Tokens)
	}
}
