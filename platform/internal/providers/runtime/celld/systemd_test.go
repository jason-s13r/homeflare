package celld

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteDropIn(t *testing.T) {
	dir := t.TempDir()
	body := "[Container]\nEnvironment=A=1\n"
	u := SystemdUnits{QuadletDir: dir, DropIn: func(string) string { return body }}
	path := filepath.Join(dir, "homeflare-runtime@tessera.container.d", "10-homeflare.conf")

	if changed, err := u.writeDropIn("tessera"); !changed || err != nil {
		t.Fatalf("first write: %v %v", changed, err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(b), body) {
		t.Fatalf("content: %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if changed, _ := u.writeDropIn("tessera"); changed {
		t.Fatal("unchanged content reported as changed")
	}
	body = ""
	if changed, _ := u.writeDropIn("tessera"); !changed {
		t.Fatal("removal not reported")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("drop-in not removed")
	}
}
