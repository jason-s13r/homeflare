package main

import (
	"bytes"
	"testing"
)

// frame is a masked client frame.
func frame(op byte, payload []byte) []byte {
	b := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		b = append(b, 0x80|byte(n))
	case n < 1<<16:
		b = append(b, 0x80|126, byte(n>>8), byte(n))
	default:
		b = append(b, 0x80|127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	return append(append(b, 1, 2, 3, 4), payload...)
}

func TestCloseWatcher(t *testing.T) {
	var out bytes.Buffer
	closed := 0
	c := &closeWatcher{w: &out, onClose: func() { closed++ }}
	// Text frames of each length form, a payload holding 0x88 bytes, then
	// a close, written a byte at a time.
	stream := append(append(append(frame(1, bytes.Repeat([]byte{0x88}, 10)), frame(1, bytes.Repeat([]byte{0x88}, 300))...),
		frame(2, bytes.Repeat([]byte{0x88}, 70000))...), frame(8, []byte{3, 232})...)
	for i := range stream {
		_, _ = c.Write(stream[i : i+1])
	}
	if closed != 1 || !bytes.Equal(out.Bytes(), stream) {
		t.Fatalf("closed %d, passed %d of %d bytes", closed, out.Len(), len(stream))
	}
	closed = 0
	_, _ = c.Write(frame(1, []byte("x")))
	if closed != 0 {
		t.Error("a text frame counted as a close")
	}
}
