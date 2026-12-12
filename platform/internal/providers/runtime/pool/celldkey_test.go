package pool

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// workerdIDFromName is workerd's idFromName (actor-id-impl.c++) for a
// uniqueKey.
func workerdIDFromName(uniqueKey, name string) string {
	key := sha256.Sum256([]byte(uniqueKey))
	m := hmac.New(sha256.New, key[:])
	m.Write([]byte(name))
	first := m.Sum(nil)[:16]
	m = hmac.New(sha256.New, key[:])
	m.Write(first)
	return hex.EncodeToString(append(append([]byte{}, first...), m.Sum(nil)[:16]...))
}

// A converted Worker's objects keep their celld IDs: these are IDs celld
// gave diffinery's objects.
func TestCelldKeyKeepsIDs(t *testing.T) {
	for _, c := range []struct{ class, name, id string }{
		{"RepoDO", "43ba1207e20943fab7711a8004eeb3ac", "ad5b88668d784c5b6f7beebbd0b5daf3500178da57d1c413012708f83aec37f0"},
		{"ProjectDO", "43ba1207e20943fab7711a8004eeb3ac", "820eafce637facdc155f68a332e4733c2f5c05bb8dc3bb2f8118b1a2746a1cd1"},
	} {
		if got := workerdIDFromName(CelldKey("diffinery", c.class), c.name); got != c.id {
			t.Errorf("%s %s: %s, want %s", c.class, c.name, got, c.id)
		}
	}
	a := App{Name: "diffinery", CelldIDs: true}
	if k := a.ClassKey(DOClass{Name: "RepoDO", Key: "RepoDO"}); k != "cells:v1:9:diffinery:RepoDO" {
		t.Errorf("ClassKey = %q", k)
	}
	a.CelldIDs = false
	if k := a.ClassKey(DOClass{Name: "RepoDO", Key: "RepoDO"}); k != "diffinery-RepoDO" {
		t.Errorf("ClassKey = %q", k)
	}
}
