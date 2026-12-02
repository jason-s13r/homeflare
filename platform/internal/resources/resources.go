// Package resources samples the CPU, memory, network and disk use of the
// user's containers (through Podman), user service units (through systemd)
// and the machine itself, and keeps a history of them.
package resources

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
)

// Kinds of process.
const (
	Container = "container"
	Unit      = "unit"
	Host      = "host"
)

// Key names a process: "container:<name>", "unit:<unit>" or "host".
func Key(kind, name string) string {
	if kind == Host {
		return Host
	}
	return kind + ":" + name
}

// Sample is a process's use over one sampling interval. Values a source
// doesn't track are -1.
type Sample struct {
	T        int64   `json:"t"`   // unix milliseconds, end of the interval
	CPU      float64 `json:"cpu"` // percent of one CPU core
	Mem      int64   `json:"mem"` // bytes
	MemLimit int64   `json:"mem_limit"`
	NetRx    float64 `json:"net_rx"` // bytes per second
	NetTx    float64 `json:"net_tx"`
	DiskR    float64 `json:"disk_r"`
	DiskW    float64 `json:"disk_w"`
	PIDs     int64   `json:"pids"`
	// Rollups (minute files and Query buckets) also keep the peaks.
	CPUMax float64 `json:"cpu_max,omitempty"`
	MemMax int64   `json:"mem_max,omitempty"`
}

type counters struct {
	t                            time.Time
	cpu, rx, tx, rd, wr          int64
	mem, memLimit, pids, cpuBusy int64
	cpuTotal, cpus               int64 // host: all jiffies, and how many CPUs
}

// Sampler reads the counters every Interval.
type Sampler struct {
	Podman    *podman.Client // nil: no containers
	Units     bool           // sample the user's service units over the bus
	Dir       string         // minute rollups, <Dir>/<key>/<day>.jsonl
	Retention time.Duration
	Interval  time.Duration // default 10s
	ProcDir   string        // the host's /proc (a container sees the host's /proc/stat and /proc/meminfo)
	Log       *slog.Logger
	Now       func() time.Time

	mu      sync.Mutex
	prev    map[string]counters
	recent  map[string][]Sample // the last hour, oldest first
	minute  map[string][]Sample // samples of the current minute
	minT    int64
	units   []string
	unitsAt time.Time
	errs    map[string]string // why a source isn't sampled
}

const keepRecent = time.Hour

func (s *Sampler) init() {
	if s.prev == nil {
		s.prev, s.recent, s.minute, s.errs = map[string]counters{}, map[string][]Sample{}, map[string][]Sample{}, map[string]string{}
	}
	if s.Interval <= 0 {
		s.Interval = 10 * time.Second
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.ProcDir == "" {
		s.ProcDir = "/proc"
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
}

// Run samples until ctx is done.
func (s *Sampler) Run(ctx context.Context) {
	s.mu.Lock()
	s.init()
	s.mu.Unlock()
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	sweep := time.NewTicker(time.Hour)
	defer sweep.Stop()
	s.sweep()
	for {
		s.SampleOnce(ctx)
		select {
		case <-ctx.Done():
			s.flushMinute(s.Now().UnixMilli() + 60_000)
			return
		case <-sweep.C:
			s.sweep()
		case <-t.C:
		}
	}
}

// SampleOnce reads every source once.
func (s *Sampler) SampleOnce(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, s.Interval)
	defer cancel()
	s.mu.Lock()
	s.init()
	s.mu.Unlock()
	now := s.Now()

	readings := map[string]counters{}
	if s.Podman != nil {
		if stats, err := s.Podman.Stats(ctx); err != nil {
			s.setErr(Container, err.Error())
		} else {
			s.setErr(Container, "")
			for _, st := range stats {
				readings[Key(Container, st.Name)] = counters{t: now, cpu: int64(st.CPUNanos), mem: int64(st.MemBytes), memLimit: int64(st.MemLimit),
					rx: int64(st.NetRx), tx: int64(st.NetTx), rd: int64(st.BlockRead), wr: int64(st.BlockWrite), pids: int64(st.PIDs)}
			}
		}
	}
	if s.Units {
		if units, err := s.unitList(ctx, now); err != nil {
			s.setErr(Unit, err.Error())
		} else if stats, err := systemdbus.UnitStatsOf(ctx, units); err != nil {
			s.setErr(Unit, err.Error())
		} else {
			s.setErr(Unit, "")
			for _, st := range stats {
				if !st.Active {
					continue
				}
				readings[Key(Unit, st.Unit)] = counters{t: now, cpu: st.CPUNanos, mem: st.MemBytes, memLimit: st.MemLimit,
					rx: st.NetRx, tx: st.NetTx, rd: st.BlockRead, wr: st.BlockWrite, pids: st.Tasks}
			}
		}
	}
	if c, err := readHost(s.ProcDir); err == nil {
		c.t = now
		readings[Host] = c
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ms := now.UnixMilli()
	if s.minT == 0 {
		s.minT = ms / 60_000 * 60_000
	}
	if ms/60_000*60_000 != s.minT {
		s.flushMinuteLocked()
		s.minT = ms / 60_000 * 60_000
	}
	for key, c := range readings {
		p, ok := s.prev[key]
		s.prev[key] = c
		if !ok {
			continue
		}
		smp, ok := rate(key, p, c)
		if !ok {
			continue
		}
		smp.T = ms
		r := append(s.recent[key], smp)
		cut := 0
		for cut < len(r) && r[cut].T < ms-keepRecent.Milliseconds() {
			cut++
		}
		s.recent[key] = r[cut:]
		s.minute[key] = append(s.minute[key], smp)
	}
	for key := range s.prev {
		if _, ok := readings[key]; !ok {
			delete(s.prev, key) // stopped: its next start begins counting afresh
		}
	}
}

// rate turns two readings into a sample. ok is false when a counter went
// backwards (the process restarted between them).
func rate(key string, p, c counters) (Sample, bool) {
	dt := c.t.Sub(p.t).Seconds()
	if dt <= 0 {
		return Sample{}, false
	}
	per := func(a, b int64) float64 {
		if a < 0 || b < 0 {
			return -1
		}
		return float64(b-a) / dt
	}
	if c.cpu < p.cpu || (c.rx >= 0 && c.rx < p.rx) || (c.rd >= 0 && c.rd < p.rd) {
		return Sample{}, false
	}
	smp := Sample{Mem: c.mem, MemLimit: c.memLimit, NetRx: per(p.rx, c.rx), NetTx: per(p.tx, c.tx),
		DiskR: per(p.rd, c.rd), DiskW: per(p.wr, c.wr), PIDs: c.pids}
	if key == Host {
		// /proc/stat jiffies: busy over total, as a share of every core.
		if total := c.cpuTotal - p.cpuTotal; total > 0 {
			smp.CPU = float64(c.cpuBusy-p.cpuBusy) / float64(total) * 100 * float64(c.cpus)
		}
	} else if c.cpu < 0 {
		smp.CPU = -1
	} else {
		smp.CPU = float64(c.cpu-p.cpu) / 1e9 / dt * 100
	}
	smp.CPU = round(smp.CPU, 2)
	smp.NetRx, smp.NetTx, smp.DiskR, smp.DiskW = round(smp.NetRx, 0), round(smp.NetTx, 0), round(smp.DiskR, 0), round(smp.DiskW, 0)
	return smp, true
}

// readHost reads the machine's CPU and memory. Its CPU is in percent of one
// core like the rest (a busy 8-core machine is 800%).
func readHost(proc string) (counters, error) {
	var c counters
	f, err := os.Open(filepath.Join(proc, "stat"))
	if err != nil {
		return c, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	cpus := int64(0)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 {
			continue
		}
		if fields[0] == "cpu" {
			for i, v := range fields[1:] {
				n, _ := strconv.ParseInt(v, 10, 64)
				if i >= 8 { // guest time is already in user
					break
				}
				c.cpuTotal += n
				if i != 3 && i != 4 { // idle, iowait
					c.cpuBusy += n
				}
			}
		} else if strings.HasPrefix(fields[0], "cpu") {
			cpus++
		}
	}
	c.cpus, c.pids = max(cpus, 1), -1
	c.cpu, c.rx, c.tx, c.rd, c.wr = 0, -1, -1, -1, -1
	mem, err := os.ReadFile(filepath.Join(proc, "meminfo"))
	if err != nil {
		return c, err
	}
	var total, avail int64
	for _, l := range strings.Split(string(mem), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = n * 1024
		case "MemAvailable:":
			avail = n * 1024
		}
	}
	c.mem, c.memLimit = total-avail, total
	return c, nil
}

func (s *Sampler) unitList(ctx context.Context, now time.Time) ([]string, error) {
	s.mu.Lock()
	if now.Sub(s.unitsAt) < time.Minute {
		u := s.units
		s.mu.Unlock()
		return u, nil
	}
	s.mu.Unlock()
	list, err := systemdbus.UserServices(ctx)
	if err != nil {
		return nil, err
	}
	units := make([]string, 0, len(list))
	for _, u := range list {
		units = append(units, u.Unit)
	}
	s.mu.Lock()
	s.units, s.unitsAt = units, now
	s.mu.Unlock()
	return units, nil
}

func (s *Sampler) setErr(kind, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if msg == "" {
		delete(s.errs, kind)
	} else {
		s.errs[kind] = msg
	}
}

// Errors reports sources that couldn't be read at the last sample.
func (s *Sampler) Errors() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.errs {
		out[k] = v
	}
	return out
}

// Latest returns each process's most recent sample from the last two
// intervals (older ones have stopped).
func (s *Sampler) Latest() map[string]Sample {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	out := map[string]Sample{}
	cut := s.Now().Add(-2*s.Interval - time.Second).UnixMilli()
	for k, r := range s.recent {
		if len(r) > 0 && r[len(r)-1].T >= cut {
			out[k] = r[len(r)-1]
		}
	}
	return out
}

func (s *Sampler) flushMinute(next int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushMinuteLocked()
	s.minT = next / 60_000 * 60_000
}

// flushMinuteLocked writes the current minute's average and peaks per key.
func (s *Sampler) flushMinuteLocked() {
	if s.Dir == "" {
		s.minute = map[string][]Sample{}
		return
	}
	day := time.UnixMilli(s.minT).UTC().Format("2006-01-02")
	for key, list := range s.minute {
		if len(list) == 0 || !validKey(key) {
			continue
		}
		roll := rollup(list)
		roll.T = s.minT
		dir := filepath.Join(s.Dir, fileKey(key))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			s.Log.Warn("resources", "err", err)
			continue
		}
		f, err := os.OpenFile(filepath.Join(dir, day+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			s.Log.Warn("resources", "err", err)
			continue
		}
		b, _ := json.Marshal(roll)
		_, _ = f.Write(append(b, '\n'))
		f.Close()
	}
	s.minute = map[string][]Sample{}
}

// rollup averages samples, keeping the peaks. Untracked values stay -1.
func rollup(list []Sample) Sample {
	var out Sample
	avg := func(get func(Sample) float64) float64 {
		var sum float64
		for _, x := range list {
			v := get(x)
			if v < 0 {
				return -1
			}
			sum += v
		}
		return sum / float64(len(list))
	}
	out.CPU = round(avg(func(x Sample) float64 { return x.CPU }), 2)
	out.Mem = int64(avg(func(x Sample) float64 { return float64(x.Mem) }))
	out.NetRx = round(avg(func(x Sample) float64 { return x.NetRx }), 0)
	out.NetTx = round(avg(func(x Sample) float64 { return x.NetTx }), 0)
	out.DiskR = round(avg(func(x Sample) float64 { return x.DiskR }), 0)
	out.DiskW = round(avg(func(x Sample) float64 { return x.DiskW }), 0)
	last := list[len(list)-1]
	out.MemLimit, out.PIDs = last.MemLimit, last.PIDs
	if len(list) == 1 && last.CPUMax == 0 && last.MemMax == 0 {
		return out // a single sample is its own peak
	}
	out.CPUMax, out.MemMax = -1, -1
	for _, x := range list {
		out.CPUMax = max(out.CPUMax, x.CPU, x.CPUMax)
		out.MemMax = max(out.MemMax, x.Mem, x.MemMax)
	}
	return out
}

// Query returns key's samples between since and until (unix ms), in
// buckets of step milliseconds. The last hour comes from memory at the
// sampling interval; older ranges from the minute files.
func (s *Sampler) Query(key string, since, until, step int64) ([]Sample, error) {
	if !validKey(key) {
		return nil, errors.New("invalid process")
	}
	s.mu.Lock()
	s.init()
	recent := append([]Sample(nil), s.recent[key]...)
	pending := append([]Sample(nil), s.minute[key]...)
	minT := s.minT
	hourAgo := s.Now().Add(-keepRecent).UnixMilli()
	s.mu.Unlock()

	var src []Sample
	if step < 60_000 && since >= hourAgo {
		// Before what's in memory (the platform restarted), use the
		// minute rollups.
		// Minutes overlapping the first sample in memory are left out.
		from := until
		if len(recent) > 0 {
			from = recent[0].T / 60_000 * 60_000
		}
		if from > since {
			src = s.readMinutes(key, since, from-1)
		}
		src = append(src, recent...)
	} else {
		src = s.readMinutes(key, since, until)
		if len(pending) > 0 {
			p := rollup(pending)
			p.T = minT
			src = append(src, p)
		}
	}
	if step <= 0 {
		step = 60_000
	}
	buckets := map[int64][]Sample{}
	for _, x := range src {
		if x.T < since || x.T > until {
			continue
		}
		b := since + (x.T-since)/step*step
		buckets[b] = append(buckets[b], x)
	}
	out := make([]Sample, 0, len(buckets))
	for t, list := range buckets {
		r := rollup(list)
		r.T = t
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out, nil
}

func (s *Sampler) readMinutes(key string, since, until int64) []Sample {
	if s.Dir == "" {
		return nil
	}
	var out []Sample
	from := time.UnixMilli(since).UTC().Truncate(24 * time.Hour)
	for d := from; d.UnixMilli() <= until; d = d.Add(24 * time.Hour) {
		f, err := os.Open(filepath.Join(s.Dir, fileKey(key), d.Format("2006-01-02")+".jsonl"))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var x Sample
			if json.Unmarshal(sc.Bytes(), &x) == nil && x.T >= since && x.T <= until {
				out = append(out, x)
			}
		}
		f.Close()
	}
	return out
}

func (s *Sampler) sweep() {
	if s.Dir == "" || s.Retention <= 0 {
		return
	}
	cutoff := s.Now().Add(-s.Retention).UTC().Format("2006-01-02")
	keys, _ := os.ReadDir(s.Dir)
	for _, k := range keys {
		days, _ := os.ReadDir(filepath.Join(s.Dir, k.Name()))
		for _, d := range days {
			if strings.TrimSuffix(d.Name(), ".jsonl") < cutoff {
				_ = os.Remove(filepath.Join(s.Dir, k.Name(), d.Name()))
			}
		}
	}
}

func validKey(key string) bool {
	if key == Host {
		return true
	}
	kind, name, ok := strings.Cut(key, ":")
	return ok && (kind == Container || kind == Unit) && name != "" && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\\x00") && !strings.Contains(name, "..")
}

// fileKey is key as a directory name.
func fileKey(key string) string { return strings.Replace(key, ":", "_", 1) }

func round(f float64, places int) float64 {
	if f < 0 {
		return f
	}
	p := 1.0
	for range places {
		p *= 10
	}
	return float64(int64(f*p+0.5)) / p
}
