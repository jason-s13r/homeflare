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
	// The runtime's own network goes first in its [Container] section.
	if !strings.HasSuffix(string(b), "[Container]\nNetwork=homeflare-rt-tessera.network\nEnvironment=A=1\n") {
		t.Fatalf("content: %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if changed, _ := u.writeDropIn("tessera"); changed {
		t.Fatal("unchanged content reported as changed")
	}
	// With no settings of its own, it still names the network.
	body = ""
	if changed, _ := u.writeDropIn("tessera"); !changed {
		t.Fatal("change not reported")
	}
	if b, _ := os.ReadFile(path); !strings.HasSuffix(string(b), "\n[Container]\nNetwork=homeflare-rt-tessera.network\n") {
		t.Fatalf("content: %q", b)
	}
}

func TestWriteNetwork(t *testing.T) {
	dir := t.TempDir()
	u := SystemdUnits{QuadletDir: dir}
	if changed, err := u.writeNetwork("tessera"); !changed || err != nil {
		t.Fatalf("first write: %v %v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "homeflare-rt-tessera.network"))
	if !strings.Contains(string(b), "[Network]\nNetworkName=homeflare-rt-tessera\n") {
		t.Fatalf("content: %q", b)
	}
	if changed, _ := u.writeNetwork("tessera"); changed {
		t.Fatal("unchanged network reported as changed")
	}
}
