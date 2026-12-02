package systemdbus

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sd "github.com/coreos/go-systemd/v22/dbus"
	"github.com/godbus/dbus/v5"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
)

// UnitStats is one reading of a service unit's cgroup counters. Counters
// systemd doesn't track for the unit (its accounting is off) are -1.
type UnitStats struct {
	Unit       string
	Active     bool
	CPUNanos   int64
	MemBytes   int64
	MemLimit   int64
	NetRx      int64 // IPIngressBytes: only with IPAccounting=yes
	NetTx      int64
	BlockRead  int64
	BlockWrite int64
	Tasks      int64
}

// UnitStats reads the counters of each unit, skipping ones systemd doesn't know.
func UnitStatsOf(ctx context.Context, units []string) ([]UnitStats, error) {
	if len(units) == 0 {
		return nil, nil
	}
	conn, err := Connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	out := make([]UnitStats, 0, len(units))
	for _, u := range units {
		props, err := conn.GetUnitTypePropertiesContext(ctx, u, "Service")
		if err != nil {
			continue
		}
		active := false
		if st, err := conn.GetUnitPropertyContext(ctx, u, "ActiveState"); err == nil {
			active = strings.Trim(st.Value.String(), `"`) == "active"
		}
		out = append(out, UnitStats{
			Unit: u, Active: active,
			CPUNanos: counter(props["CPUUsageNSec"]), MemBytes: counter(props["MemoryCurrent"]),
			MemLimit: counter(props["MemoryMax"]), Tasks: counter(props["TasksCurrent"]),
			NetRx: counter(props["IPIngressBytes"]), NetTx: counter(props["IPEgressBytes"]),
			BlockRead: counter(props["IOReadBytes"]), BlockWrite: counter(props["IOWriteBytes"]),
		})
	}
	return out, nil
}

// counter reads a uint64 property; systemd reports "not tracked" as the
// maximum value.
func counter(v any) int64 {
	n, ok := v.(uint64)
	if !ok || n == math.MaxUint64 || n > math.MaxInt64 {
		return -1
	}
	return int64(n)
}

// JournalPath is journalctl on the host. The platform runs in a container,
// so it asks the user's systemd to run journalctl as a transient unit that
// writes to a file in a directory both can see.
var JournalPath = "/usr/bin/journalctl"

// FIFODir is that directory as the platform sees it, and HostFIFODir as the
// host sees it (Quadlet: Volume=%t/homeflare:/run/homeflare-host,
// HOMEFLARE_HOST_RUNTIME=%t/homeflare). Empty means unit journals aren't
// available.
var FIFODir, HostFIFODir string

// ErrNoJournal is returned when Journal has no shared directory to use.
var ErrNoJournal = errors.New("unit logs need the platform's shared runtime directory: run install.sh again")

// Journal streams a user unit's journal to fn, oldest first: the last tail
// lines, then (with follow) new ones until ctx is done.
func Journal(ctx context.Context, unit string, tail int, since time.Time, follow bool, fn func(podman.LogLine)) error {
	if !strings.HasSuffix(unit, ".service") || strings.ContainsAny(unit, "/ \n") {
		return fmt.Errorf("not a service unit: %q", unit)
	}
	if FIFODir == "" || HostFIFODir == "" {
		return ErrNoJournal
	}
	// Not tied to ctx: the connection must outlive it to stop journalctl.
	conn, err := Connect(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	id := "homeflare-journal-" + hex.EncodeToString(b)
	file := filepath.Join(FIFODir, id+".json")
	defer os.Remove(file)

	args := []string{JournalPath, "--user", "--unit=" + unit, "--output=json", "--no-pager", "--quiet", "--lines=" + strconv.Itoa(tail)}
	if !since.IsZero() {
		args = append(args, "--since=@"+strconv.FormatInt(since.Unix(), 10))
	}
	if follow {
		args = append(args, "--follow")
	}
	name := id + ".service"
	// oneshot: the start job finishes when journalctl exits.
	typ := "oneshot"
	if follow {
		typ = "exec"
	}
	props := []sd.Property{
		sd.PropDescription("Homeflare: reading the journal of " + unit),
		sd.PropExecStart(args, false),
		sd.PropType(typ),
		{Name: "StandardOutputFile", Value: dbus.MakeVariant(filepath.Join(HostFIFODir, id+".json"))},
		{Name: "CollectMode", Value: dbus.MakeVariant("inactive-or-failed")},
	}
	if !follow {
		props = append(props, sd.Property{Name: "RuntimeMaxUSec", Value: dbus.MakeVariant(uint64(30 * time.Second / time.Microsecond))})
	}
	job := make(chan string, 1)
	if _, err := conn.StartTransientUnitContext(ctx, name, "replace", props, job); err != nil {
		return fmt.Errorf("start journalctl: %w", err)
	}
	stop := func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.StopUnitContext(c, name, "replace", nil)
	}

	if !follow {
		select {
		case <-job:
		case <-time.After(35 * time.Second):
		case <-ctx.Done():
			stop()
			return ctx.Err()
		}
		f, err := os.Open(file)
		if err != nil {
			return fmt.Errorf("journalctl wrote nothing (is the shared runtime directory mounted?): %w", err)
		}
		defer f.Close()
		return readJournal(f, fn)
	}

	defer stop()
	var f *os.File
	for wait := 0; f == nil; wait++ {
		if f, err = os.Open(file); err == nil {
			break
		}
		if wait > 100 {
			return errors.New("journalctl didn't start (is the shared runtime directory mounted?)")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer f.Close()
	return tailJournal(ctx, f, fn)
}

// tailJournal reads f as journalctl appends to it, until ctx is done.
func tailJournal(ctx context.Context, f *os.File, fn func(podman.LogLine)) error {
	r := bufio.NewReaderSize(f, 64<<10)
	var partial []byte
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			partial = append(partial, line...)
			if partial[len(partial)-1] == '\n' {
				_ = readJournal(bytes.NewReader(partial), fn)
				partial = partial[:0]
			}
		}
		if err == nil {
			continue
		}
		if err != io.EOF {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// readJournal reads journalctl's JSON output, one entry per line. Anything
// else (journalctl's own errors) is passed on as text.
func readJournal(r io.Reader, fn func(podman.LogLine)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var e map[string]json.RawMessage
		if json.Unmarshal(line, &e) != nil {
			fn(podman.LogLine{Time: time.Now().UnixMilli(), Stream: "error", Text: string(line)})
			continue
		}
		var ts, prio string
		_ = json.Unmarshal(e["__REALTIME_TIMESTAMP"], &ts)
		_ = json.Unmarshal(e["PRIORITY"], &prio)
		us, _ := strconv.ParseInt(ts, 10, 64)
		fn(podman.LogLine{Time: us / 1000, Stream: priorityLevel(prio), Text: journalText(e["MESSAGE"])})
	}
	if err := sc.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

// journalText reads MESSAGE: a string, or an array of bytes when it isn't
// valid UTF-8 (or has control characters).
func journalText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var bs []byte
	var ints []int
	if json.Unmarshal(raw, &ints) == nil {
		bs = make([]byte, len(ints))
		for i, n := range ints {
			bs[i] = byte(n)
		}
		return strings.ToValidUTF8(string(bs), "�")
	}
	return ""
}

func priorityLevel(p string) string {
	switch p {
	case "0", "1", "2", "3":
		return "error"
	case "4":
		return "warn"
	case "7":
		return "debug"
	}
	return "info"
}
