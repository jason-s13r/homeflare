package main

import (
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
)

func TestRuntimeDropIn(t *testing.T) {
	tel := &telemetry.Service{Key: []byte("k")}
	cfg := config.Config{Bucket: "s3://homeflare-{app}", TelemetryURL: "http://homeflare:8787/otlp"}
	got := runtimeDropIn(cfg, tel, "tessera")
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
	if got := runtimeDropIn(cfg, tel, "tessera"); got != "[Service]\nEnvironment=HOMEFLARE_APP_BUCKET=s3://homeflare-fleet/apps/tessera\n" {
		t.Errorf("shared bucket, telemetry off:\n%s", got)
	}
}
