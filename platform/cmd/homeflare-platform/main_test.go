package main

import (
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/email"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
)

func TestRuntimeDropIn(t *testing.T) {
	tel := &telemetry.Service{Key: []byte("k")}
	cfg := config.Config{Bucket: "s3://homeflare-{app}", TelemetryURL: "http://homeflare:8787/otlp"}
	got := runtimeDropIn(cfg, tel, nil, "tessera")
	for _, want := range []string{
		"[Service]\nEnvironment=HOMEFLARE_APP_BUCKET=s3://homeflare-tessera\n",
		"[Container]\n", "Environment=CELLD_OTEL=http://homeflare:8787/otlp\n", "OTEL_SERVICE_NAME=tessera",
		`"OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer ` + tel.Token("tessera") + `"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("drop-in lacks %q:\n%s", want, got)
		}
	}
	cfg.Bucket, cfg.TelemetryURL = "s3://homeflare-fleet", "off"
	if got := runtimeDropIn(cfg, tel, nil, "tessera"); got != "[Service]\nEnvironment=HOMEFLARE_APP_BUCKET=s3://homeflare-fleet/apps/tessera\n" {
		t.Errorf("shared bucket, telemetry off:\n%s", got)
	}
	cfg.Containers, cfg.ContainersSocket = true, "%t/podman/podman.sock"
	if got := runtimeDropIn(cfg, tel, nil, "diffinery"); !strings.Contains(got, "Volume=%t/podman/podman.sock:/run/homeflare-containers.sock\nEnvironment=DOCKER_HOST=unix:///run/homeflare-containers.sock\n") {
		t.Errorf("containers:\n%s", got)
	}
	cfg.ContainersFenceNetns = "%t/containers/networks/rootless-netns/rootless-netns"
	if got := runtimeDropIn(cfg, tel, nil, "diffinery"); !strings.Contains(got, "Environment=CELLD_FENCE_NETNS=%t/containers/networks/rootless-netns/rootless-netns\nEnvironment=CELLD_FENCE_NODE=homeflare-runtime-diffinery\n") {
		t.Errorf("fence netns:\n%s", got)
	}
	cfg.EdgeIP, cfg.ContainersEdge = "192.168.50.189", true
	if got := runtimeDropIn(cfg, tel, nil, "diffinery"); !strings.Contains(got, "Environment=CELLD_FENCE_DNAT=192.168.50.189:443=homeflare:8444\nEnvironment=CELLD_FENCE_ALLOW=homeflare:8444\n") {
		t.Errorf("container edge:\n%s", got)
	}
	cfg.ContainersEdge = false
	if got := runtimeDropIn(cfg, tel, nil, "diffinery"); strings.Contains(got, "CELLD_FENCE_DNAT") {
		t.Errorf("container edge off:\n%s", got)
	}
	cfg.ContainersFenceNetns = "host"
	if got := runtimeDropIn(cfg, tel, nil, "diffinery"); strings.Contains(got, "CELLD_FENCE_NETNS") || strings.Contains(got, "CELLD_PRIVILEGED") {
		t.Errorf("fence netns host:\n%s", got)
	}
	cfg.PrivilegedContainersSocket, cfg.PrivilegedContainersFenceNetns = "/run/homeflare-ci/podman.sock", "/run/user/1001/containers/networks/rootless-netns/rootless-netns"
	if got := runtimeDropIn(cfg, tel, nil, "diffinery"); !strings.Contains(got, "Volume=/run/homeflare-ci/podman.sock:/run/homeflare-privileged.sock\nEnvironment=CELLD_PRIVILEGED_CONTAINER_HOST=unix:///run/homeflare-privileged.sock\nEnvironment=CELLD_PRIVILEGED_FENCE_NETNS=/run/user/1001/containers/networks/rootless-netns/rootless-netns\n") {
		t.Errorf("privileged containers:\n%s", got)
	}
	cfg.Containers = false
	relay := &email.Relay{Key: []byte("k"), URL: "http://homeflare:8787"}
	got = runtimeDropIn(cfg, tel, relay, "diffinery")
	want := "[Container]\nEnvironment=CELLD_EMAIL_URL=http://homeflare:8787/email/diffinery\nEnvironment=CELLD_EMAIL_TOKEN=" + relay.Token("diffinery") + "\n"
	if !strings.Contains(got, want) {
		t.Errorf("email relay settings:\n%s", got)
	}
}
