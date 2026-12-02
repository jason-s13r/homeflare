package systemdbus

import (
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
)

func TestReadJournal(t *testing.T) {
	in := `{"__REALTIME_TIMESTAMP":"1796243615500123","PRIORITY":"6","MESSAGE":"started"}
{"__REALTIME_TIMESTAMP":"1796243616000000","PRIORITY":"3","MESSAGE":[104,105,255]}
-- No entries --
`
	var got []podman.LogLine
	if err := readJournal(strings.NewReader(in), func(l podman.LogLine) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Time != 1796243615500 || got[0].Stream != "info" || got[0].Text != "started" ||
		got[1].Stream != "error" || got[1].Text != "hi�" || got[2].Text != "-- No entries --" {
		t.Fatalf("%+v", got)
	}
}

func TestCounter(t *testing.T) {
	if counter(uint64(1<<64-1)) != -1 || counter(uint64(42)) != 42 || counter("x") != -1 {
		t.Fatal("counter")
	}
}
