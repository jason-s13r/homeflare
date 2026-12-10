package workerd

import (
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

func TestParseState(t *testing.T) {
	out := "workerd 2026-12-08\nstore cache 0 0\nstore d1 106764 1\nstore r2 52 0\nstore tessera-GameRoom 140066 4\n"
	st := parseState("tessera", runtime.LocalState{Volume: "v"}, []byte(out))
	if st.Version != "2026-12-08" || len(st.Stores) != 4 {
		t.Fatalf("%+v", st)
	}
	do := st.Stores[3]
	if do.Kind != "durable_object" || do.Class != "GameRoom" || do.Objects != 4 || do.Bytes != 140066 {
		t.Fatalf("%+v", do)
	}
	if st.Stores[1].Kind != "d1" || st.Stores[1].Objects != 1 {
		t.Fatalf("%+v", st.Stores[1])
	}
}
