package podman

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func frame(stream byte, s string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

func TestDemux(t *testing.T) {
	in := append(append(frame(1, "out1 "), frame(2, "err")...), frame(1, "out2")...)
	var out, errOut bytes.Buffer
	if err := demux(bytes.NewReader(in), &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "out1 out2" || errOut.String() != "err" {
		t.Fatalf("%q %q", out.String(), errOut.String())
	}
	if err := demux(bytes.NewReader(in[:5]), &out, &errOut); err == nil {
		t.Fatal("truncated header accepted")
	}
}
