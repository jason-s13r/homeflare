package homeflare

import "testing"

func TestRedactArgs(t *testing.T) {
	got := redactArgs("/usr/bin/podman run --env SMTP_PASSWORD=hunter2 -e TOKEN=abc --env EMPTY= --pod money img")
	want := "/usr/bin/podman run --env SMTP_PASSWORD=… -e TOKEN=… --env EMPTY=… --pod money img"
	if got != want {
		t.Errorf("redactArgs = %q", got)
	}
}
