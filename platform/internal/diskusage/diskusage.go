// Package diskusage measures what's on this machine's disks: the disk the
// containers live on, RustFS's disks and each bucket in it, Podman's
// images, containers and volumes (and which containers use each volume),
// and the platform's own data. Measuring takes seconds, so a Collector
// does it in the background and serves the last snapshot.
package diskusage

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/s3"
)

const (
	// Every is how often a snapshot is taken.
	Every = 10 * time.Minute
	// maxObjects caps the objects counted in a bucket; past it the size is
	// a lower bound.
	maxObjects = 200_000
)

// Disk is a filesystem's space, in bytes.
type Disk struct {
	Path  string `json:"path,omitempty"`
	Total int64  `json:"total"`
	Used  int64  `json:"used"`
	Free  int64  `json:"free"`
}

// Volume is a Podman volume, its size, and the containers it's mounted in.
type Volume struct {
	Name       string   `json:"name"`
	Size       int64    `json:"size"`
	Containers []string `json:"containers"`
}

// Bucket is an S3 bucket's objects and their total size.
type Bucket struct {
	Name    string `json:"name"`
	Objects int    `json:"objects"`
	Size    int64  `json:"size"`
	Partial bool   `json:"partial,omitempty"` // more objects than were counted
	Error   string `json:"error,omitempty"`
}

// Entry is a folder in the platform's data directory.
type Entry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Snapshot is one measurement.
type Snapshot struct {
	At         int64                  `json:"at"` // unix milliseconds
	TookMs     int64                  `json:"took_ms"`
	Disk       *Disk                  `json:"disk,omitempty"`   // the disk Podman's storage is on
	RustFS     *s3.Capacity           `json:"rustfs,omitempty"` // RustFS's disks
	ImagesSize int64                  `json:"images_size"`      // images on disk, shared layers once
	Images     []podman.DiskImage     `json:"images"`           // largest first
	Containers []podman.DiskContainer `json:"containers"`       // largest writable layer first
	Volumes    []Volume               `json:"volumes"`          // largest first
	Buckets    []Bucket               `json:"buckets"`          // largest first
	Data       []Entry                `json:"data"`             // the platform's data directory, largest first
	Errors     map[string]string      `json:"errors,omitempty"` // per part that failed
}

// Collector takes a Snapshot every Every.
type Collector struct {
	Podman  *podman.Client
	S3      *s3.Client
	DataDir string // the platform's data directory (on the same disk as Podman's storage)
	Log     *slog.Logger

	mu      sync.Mutex
	last    *Snapshot
	running bool
}

// Run measures every Every until ctx ends.
func (c *Collector) Run(ctx context.Context) {
	t := time.NewTicker(Every)
	defer t.Stop()
	for {
		c.Measure(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Last returns the latest snapshot, and whether a measurement is running.
func (c *Collector) Last() (*Snapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.running
}

// Measure takes a snapshot now, unless one is being taken.
func (c *Collector) Measure(ctx context.Context) {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return
	}
	c.running = true
	c.mu.Unlock()
	s := c.measure(ctx)
	c.mu.Lock()
	c.last, c.running = s, false
	c.mu.Unlock()
}

func (c *Collector) measure(ctx context.Context) *Snapshot {
	start := time.Now()
	s := &Snapshot{Errors: map[string]string{}, Images: []podman.DiskImage{}, Containers: []podman.DiskContainer{}, Volumes: []Volume{}, Buckets: []Bucket{}, Data: []Entry{}}
	fail := func(part string, err error) {
		s.Errors[part] = err.Error()
		if c.Log != nil {
			c.Log.Warn("disk usage", "part", part, "err", err)
		}
	}
	if c.DataDir != "" {
		if d, err := statfs(c.DataDir); err != nil {
			fail("disk", err)
		} else {
			s.Disk = &d
		}
		s.Data = dirSizes(c.DataDir)
	}
	if c.Podman != nil {
		c.podman(ctx, s, fail)
	}
	if c.S3 != nil {
		if cp, err := c.S3.Capacity(ctx); err == nil {
			s.RustFS = &cp
		}
		c.buckets(ctx, s, fail)
	}
	if len(s.Errors) == 0 {
		s.Errors = nil
	}
	s.At, s.TookMs = time.Now().UnixMilli(), time.Since(start).Milliseconds()
	return s
}

func (c *Collector) podman(ctx context.Context, s *Snapshot, fail func(string, error)) {
	du, err := c.Podman.DiskUsage(ctx)
	if err != nil {
		fail("podman", err)
		return
	}
	s.ImagesSize = du.ImagesSize
	s.Images = du.Images
	sort.Slice(s.Images, func(i, j int) bool { return s.Images[i].UniqueSize > s.Images[j].UniqueSize })
	s.Containers = du.Containers
	sort.Slice(s.Containers, func(i, j int) bool { return s.Containers[i].RWSize > s.Containers[j].RWSize })
	// Which containers mount each volume: Podman's df only counts them.
	users := map[string][]string{}
	if list, err := c.Podman.Containers(ctx); err == nil {
		for _, ct := range list {
			info, err := c.Podman.Inspect(ctx, ct.Name)
			if err != nil {
				continue
			}
			for _, m := range info.Mounts {
				if m.Type == "volume" && m.Name != "" {
					users[m.Name] = append(users[m.Name], ct.Name)
				}
			}
		}
	}
	for _, v := range du.Volumes {
		u := users[v.Name]
		if u == nil {
			u = []string{}
		}
		sort.Strings(u)
		s.Volumes = append(s.Volumes, Volume{Name: v.Name, Size: v.Size, Containers: u})
	}
	sort.Slice(s.Volumes, func(i, j int) bool { return s.Volumes[i].Size > s.Volumes[j].Size })
}

// buckets sizes every bucket by listing it, a page at a time.
func (c *Collector) buckets(ctx context.Context, s *Snapshot, fail func(string, error)) {
	list, err := c.S3.ListBuckets(ctx)
	if err != nil {
		fail("buckets", err)
		return
	}
	for _, b := range list {
		out := Bucket{Name: b.Name}
		token := ""
		for {
			page, err := c.S3.List(ctx, b.Name, "", "", token, 1000)
			if err != nil {
				out.Error = err.Error()
				break
			}
			for _, o := range page.Objects {
				out.Objects++
				out.Size += o.Size
			}
			if page.Next == "" {
				break
			}
			if out.Objects >= maxObjects {
				out.Partial = true
				break
			}
			token = page.Next
		}
		s.Buckets = append(s.Buckets, out)
	}
	sort.Slice(s.Buckets, func(i, j int) bool { return s.Buckets[i].Size > s.Buckets[j].Size })
}

func statfs(path string) (Disk, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Disk{}, err
	}
	bs := int64(st.Bsize)
	// As df counts: used is what's allocated, and the total is used plus
	// what's free to users (blocks reserved for root left out).
	used, free := (int64(st.Blocks)-int64(st.Bfree))*bs, int64(st.Bavail)*bs
	return Disk{Path: path, Total: used + free, Free: free, Used: used}, nil
}

// dirSizes sizes each top-level entry of dir (logs, resources, builds...).
func dirSizes(dir string) []Entry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []Entry{}
	}
	out := []Entry{}
	for _, e := range entries {
		var size int64
		_ = filepath.WalkDir(filepath.Join(dir, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() {
				if fi, err := d.Info(); err == nil {
					size += fi.Size()
				}
			}
			return nil
		})
		out = append(out, Entry{Name: e.Name(), Size: size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}
