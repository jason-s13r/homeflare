package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassOf(t *testing.T) {
	e := &engine{session: "hfpool-default"}
	id := strings.Repeat("ab", 32)
	for name, want := range map[string]string{
		"workerd-hfpool-default-diffinery-RunnerContainer-" + id:            "diffinery-RunnerContainer",
		"workerd-hfpool-default-diffinery-RunnerContainer-" + id + "-proxy": "diffinery-RunnerContainer",
		"workerd-hfpool-default-x-" + id[:10]:                               "",
	} {
		if got := e.classOf(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// An app container gets its class's size and, for a runner, the nested
// engine's permissions; a sidecar is left to the fence path.
func TestCreateSizes(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "classes.json")
	_ = os.WriteFile(f, []byte(`{"app-Runner":{"instance_type":"standard-2","privileged":true},"app-Small":{}}`), 0o644)
	e := &engine{session: "s", pool: "p", instance: "i", classes: f, relays: map[string]string{}}
	id := strings.Repeat("0", 64)
	req := map[string]any{"HostConfig": map[string]any{"NetworkMode": "container:workerd-s-app-Runner-" + id + "-proxy", "MemorySwappiness": 0}}
	if err := e.create(context.Background(), "workerd-s-app-Runner-"+id, req); err != nil {
		t.Fatal(err)
	}
	hc := req["HostConfig"].(map[string]any)
	if hc["Memory"] != int64(6144<<20) || hc["NanoCpus"] != int64(1e9) {
		t.Errorf("size: %v %v", hc["Memory"], hc["NanoCpus"])
	}
	if _, ok := hc["MemorySwappiness"]; ok {
		t.Error("MemorySwappiness kept")
	}
	if caps := hc["CapAdd"].([]string); len(caps) != len(runnerCaps) {
		t.Errorf("caps %v", caps)
	}
	if _, ok := req["Volumes"].(map[string]any)["/var/lib/docker"]; !ok {
		t.Error("no volume for the nested engine")
	}
	req = map[string]any{"HostConfig": map[string]any{"NetworkMode": "container:x"}}
	_ = e.create(context.Background(), "workerd-s-app-Small-"+id, req)
	if hc := req["HostConfig"].(map[string]any); hc["Memory"] != int64(256<<20) || hc["CapAdd"] != nil {
		t.Errorf("default class: %v", hc)
	}
}
