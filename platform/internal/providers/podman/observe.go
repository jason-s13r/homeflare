package podman

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Stats is one reading of a running container's resource counters. CPU,
// network and block IO are totals since the container started; the sampler
// turns them into rates.
type Stats struct {
	Name       string
	CPUNanos   uint64
	MemBytes   uint64
	MemLimit   uint64
	NetRx      uint64
	NetTx      uint64
	BlockRead  uint64
	BlockWrite uint64
	PIDs       uint64
}

// Stats reads every running container's counters in one call.
func (c *Client) Stats(ctx context.Context) ([]Stats, error) {
	var raw struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"Error"`
		Stats []struct {
			Name        string  `json:"Name"`
			CPUNano     uint64  `json:"CPUNano"`
			MemUsage    uint64  `json:"MemUsage"`
			MemLimit    uint64  `json:"MemLimit"`
			NetInput    uint64  `json:"NetInput"`
			NetOutput   uint64  `json:"NetOutput"`
			BlockInput  uint64  `json:"BlockInput"`
			BlockOutput uint64  `json:"BlockOutput"`
			PIDs        uint64  `json:"PIDs"`
			CPU         float64 `json:"CPU"`
		} `json:"Stats"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/containers/stats?stream=false", &raw); err != nil {
		return nil, err
	}
	if raw.Error != nil && raw.Error.Message != "" {
		return nil, fmt.Errorf("podman stats: %s", raw.Error.Message)
	}
	out := make([]Stats, 0, len(raw.Stats))
	for _, s := range raw.Stats {
		out = append(out, Stats{
			Name: s.Name, CPUNanos: s.CPUNano, MemBytes: s.MemUsage, MemLimit: s.MemLimit,
			NetRx: s.NetInput, NetTx: s.NetOutput, BlockRead: s.BlockInput, BlockWrite: s.BlockOutput, PIDs: s.PIDs,
		})
	}
	return out, nil
}

// Host is the machine as Podman reports it.
type Host struct {
	Hostname     string `json:"hostname"`
	Distribution string `json:"distribution"`
	Kernel       string `json:"kernel"`
	CPUs         int    `json:"cpus"`
	MemTotal     uint64 `json:"mem_total"`
	MemFree      uint64 `json:"mem_free"`
	// MemAvailable is what can be had without swapping (free plus the
	// page cache the kernel gives back): total minus it is what's in use.
	// From /proc/meminfo; 0 when it can't be read.
	MemAvailable uint64  `json:"mem_available,omitempty"`
	SwapTotal    uint64  `json:"swap_total"`
	SwapFree     uint64  `json:"swap_free"`
	Uptime       string  `json:"uptime"`
	CPUPercent   float64 `json:"cpu_percent"` // busy since boot, as Podman reports it
	Podman       string  `json:"podman_version"`
}

// Host reads the machine's details from Podman's info.
func (c *Client) Host(ctx context.Context) (Host, error) {
	var raw struct {
		Host struct {
			Hostname     string `json:"hostname"`
			Kernel       string `json:"kernel"`
			CPUs         int    `json:"cpus"`
			MemTotal     uint64 `json:"memTotal"`
			MemFree      uint64 `json:"memFree"`
			SwapTotal    uint64 `json:"swapTotal"`
			SwapFree     uint64 `json:"swapFree"`
			Uptime       string `json:"uptime"`
			Distribution struct {
				Distribution string `json:"distribution"`
				Version      string `json:"version"`
				Variant      string `json:"variant"`
			} `json:"distribution"`
			CPUUtilization *struct {
				IdlePercent float64 `json:"idlePercent"`
			} `json:"cpuUtilization"`
		} `json:"host"`
		Version struct {
			Version string `json:"Version"`
		} `json:"version"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/info", &raw); err != nil {
		return Host{}, err
	}
	h := raw.Host
	out := Host{Hostname: h.Hostname, Kernel: h.Kernel, CPUs: h.CPUs, MemTotal: h.MemTotal, MemFree: h.MemFree,
		SwapTotal: h.SwapTotal, SwapFree: h.SwapFree, Uptime: h.Uptime, Podman: raw.Version.Version}
	out.Distribution = strings.TrimSpace(h.Distribution.Distribution + " " + h.Distribution.Version)
	if h.CPUUtilization != nil {
		out.CPUPercent = 100 - h.CPUUtilization.IdlePercent
	}
	return out, nil
}

func (c *Client) getJSON(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://podman"+path, nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("podman socket %s: %w", c.Socket, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("podman: %s %s", res.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(v)
}

// LogLine is one line a process wrote.
type LogLine struct {
	Time   int64  `json:"t"`      // unix milliseconds
	Stream string `json:"stream"` // stdout | stderr (containers), or the journal priority's level for units
	Text   string `json:"text"`
}

// LogOptions narrows a log request.
type LogOptions struct {
	Tail   int       // last n lines (0 with Follow: only new ones)
	Since  time.Time // zero: no limit
	Until  time.Time
	Follow bool
}

// ErrNotFound is returned for a container Podman doesn't have.
var ErrNotFound = fmt.Errorf("no such container")

// Logs streams a container's output to fn, oldest first, until it ends (or,
// with Follow, until ctx is done).
func (c *Client) Logs(ctx context.Context, name string, o LogOptions, fn func(LogLine)) error {
	q := url.Values{"stdout": {"true"}, "stderr": {"true"}, "timestamps": {"true"}}
	if o.Tail > 0 || !o.Follow {
		q.Set("tail", strconv.Itoa(max(o.Tail, 1)))
	} else {
		q.Set("tail", "0")
	}
	if !o.Since.IsZero() {
		q.Set("since", strconv.FormatInt(o.Since.Unix(), 10))
	}
	if !o.Until.IsZero() {
		q.Set("until", strconv.FormatInt(o.Until.Unix(), 10))
	}
	if o.Follow {
		q.Set("follow", "true")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://podman/v4.0.0/libpod/containers/"+url.PathEscape(name)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	hc := *c.http
	hc.Timeout = 0 // following can run for as long as the client watches
	if !o.Follow {
		hc.Timeout = 30 * time.Second
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("podman socket %s: %w", c.Socket, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("podman: %s %s", res.Status, strings.TrimSpace(string(b)))
	}
	return readLogStream(bufio.NewReaderSize(res.Body, 64<<10), fn)
}

// readLogStream reads Podman's log stream: Docker's multiplexed frames (an
// 8-byte header: stream, three zero bytes, big-endian length) for containers
// without a terminal, plain text for ones with one. Each line starts with an
// RFC 3339 timestamp (timestamps=true).
func readLogStream(r *bufio.Reader, fn func(LogLine)) error {
	head, err := r.Peek(8)
	framed := err == nil && head[0] <= 2 && head[1] == 0 && head[2] == 0 && head[3] == 0
	if !framed {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			fn(parseLogLine("stdout", sc.Text()))
		}
		return sc.Err()
	}
	var hdr [8]byte
	partial := map[byte]string{}
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		n := binary.BigEndian.Uint32(hdr[4:])
		if n > 4<<20 {
			return fmt.Errorf("podman logs: frame of %d bytes", n)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil
		}
		stream := "stdout"
		if hdr[0] == 2 {
			stream = "stderr"
		}
		text := partial[hdr[0]] + string(buf)
		lines := strings.Split(text, "\n")
		partial[hdr[0]] = lines[len(lines)-1]
		for _, l := range lines[:len(lines)-1] {
			fn(parseLogLine(stream, l))
		}
	}
}

func parseLogLine(stream, l string) LogLine {
	l = strings.TrimSuffix(l, "\r")
	if i := strings.IndexByte(l, ' '); i > 0 {
		if t, err := time.Parse(time.RFC3339Nano, l[:i]); err == nil {
			return LogLine{Time: t.UnixMilli(), Stream: stream, Text: l[i+1:]}
		}
	}
	return LogLine{Time: time.Now().UnixMilli(), Stream: stream, Text: l}
}

// ImageLabels is an image's labels (org.opencontainers.image.source, ...),
// by name or ID.
func (c *Client) ImageLabels(ctx context.Context, image string) (map[string]string, error) {
	var v struct {
		Labels map[string]string `json:"Labels"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/images/"+url.PathEscape(image)+"/json", &v); err != nil {
		return nil, err
	}
	return v.Labels, nil
}
