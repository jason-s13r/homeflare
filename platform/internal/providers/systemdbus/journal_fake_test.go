package systemdbus

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
)

// fakeManager stands in for the user's systemd on a real dbus-daemon:
// FAKE_SD=1 DBUS_SESSION_BUS_ADDRESS=unix:path=... go test -run FakeSystemd
type fakeManager struct {
	conn    *dbus.Conn
	t       *testing.T
	stopped chan string
	quit    chan struct{}
}

type prop struct {
	Name  string
	Value dbus.Variant
}
type aux struct {
	Name  string
	Props []prop
}

func (m *fakeManager) StartTransientUnit(name, mode string, props []prop, _ []aux) (dbus.ObjectPath, *dbus.Error) {
	var path string
	var argv []string
	for _, p := range props {
		switch p.Name {
		case "StandardOutputFile":
			path = p.Value.Value().(string)
		case "ExecStart":
			v := p.Value.Value().([][]interface{})
			for _, a := range v[0][1].([]string) {
				argv = append(argv, a)
			}
		}
	}
	m.t.Logf("start %s argv=%v path=%s", name, argv, path)
	go func() {
		time.Sleep(50 * time.Millisecond)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			m.t.Error(err)
			return
		}
		defer func() {
			f.Close()
			// A oneshot's start job ends when its process exits.
			_ = m.conn.Emit("/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager.JobRemoved",
				uint32(1), dbus.ObjectPath("/org/freedesktop/systemd1/job/1"), name, "done")
		}()
		n := 3
		if slices.Contains(argv, "--follow") {
			n = 1 << 30
		}
		for i := 0; i < n; i++ {
			select {
			case <-m.quit:
				return
			default:
			}
			if i >= 3 {
				time.Sleep(20 * time.Millisecond)
			}
			fmt.Fprintf(f, `{"__REALTIME_TIMESTAMP":"%d","PRIORITY":"6","MESSAGE":"line %d"}`+"\n", time.Now().UnixMicro(), i)
		}
	}()
	return "/org/freedesktop/systemd1/job/1", nil
}

func (m *fakeManager) StopUnit(name, mode string) (dbus.ObjectPath, *dbus.Error) {
	m.stopped <- name
	close(m.quit)
	return "/org/freedesktop/systemd1/job/2", nil
}

func TestJournalFakeSystemd(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" || os.Getenv("FAKE_SD") == "" {
		t.Skip()
	}
	conn, err := dbus.SessionBus()
	if err != nil {
		t.Fatal(err)
	}
	m := &fakeManager{conn: conn, t: t, stopped: make(chan string, 1), quit: make(chan struct{})}
	conn.Export(m, "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager")
	if r, err := conn.RequestName("org.freedesktop.systemd1", dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(r, err)
	}
	FIFODir = t.TempDir()
	HostFIFODir = FIFODir
	var got []podman.LogLine
	err = Journal(context.Background(), "gitea.service", 3, time.Time{}, false, func(l podman.LogLine) { got = append(got, l) })
	if err != nil || len(got) != 3 || got[2].Text != "line 2" {
		t.Fatalf("%v %+v", err, got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	got = nil
	go func() {
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()
	if err := Journal(ctx, "gitea.service", 0, time.Time{}, true, func(l podman.LogLine) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-m.stopped:
		if !strings.HasPrefix(name, "homeflare-journal-") || len(got) < 5 {
			t.Fatalf("stopped %s after %d lines", name, len(got))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("journalctl not stopped")
	}
}
