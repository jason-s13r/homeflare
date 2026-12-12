package deploy

import (
	"path/filepath"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func TestConvertTakesItsDeadLetterQueues(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *store.State) error {
		s.Apps = append(s.Apps, store.App{Name: "w"})
		s.Queues = append(s.Queues,
			store.Queue{ID: "1", Name: "work", App: "w", Consumer: &store.QueueConsumer{Script: "w", DeadLetterQueue: "work-dlq"}},
			store.Queue{ID: "2", Name: "work-dlq"},
			store.Queue{ID: "3", Name: "other-dlq"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: st}
	if err := s.ConvertPoolRecord("w"); err != nil {
		t.Fatal(err)
	}
	st.View(func(s store.State) {
		if got := s.FindQueue("work-dlq").App; got != "w" {
			t.Fatalf("work-dlq owner = %q, want w", got)
		}
		if got := s.FindQueue("other-dlq").App; got != "" {
			t.Fatalf("other-dlq owner = %q, want none", got)
		}
		if p := s.FindPool("w"); p == nil || p.ID != store.FleetAccountID("w") {
			t.Fatalf("pool = %+v", p)
		}
	})
}
