// Package hostinfo finds what's running on the host for the user, to offer
// as Services: Podman containers with their ports, and --user systemd
// services listening on a port.
//
// The platform runs in a container, so it can't see the host's containers
// or sockets itself. It runs Script on the host as a transient --user unit
// (over the same systemd bus it starts runtimes with), which writes podman
// ps and ss output into a directory the platform shares with the host.
package hostinfo

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Script collects the facts into the directory given as $1.
const Script = `set -u
out="$1"
mkdir -p "$out"
podman ps --format json > "$out/containers.json" 2> "$out/podman.err" || true
ss -ltnpH > "$out/sockets.txt" 2> "$out/ss.err" || true
for pid in $(grep -o 'pid=[0-9]*' "$out/sockets.txt" | cut -d= -f2 | sort -u); do
	printf '%s %s\n' "$pid" "$(head -n1 /proc/$pid/cgroup 2>/dev/null)"
done > "$out/cgroups.txt"
echo ok > "$out/status"
`

// Port is one way to reach a candidate.
type Port struct {
	Port     int    `json:"port"`
	Address  string `json:"address"`  // what it listens on, e.g. 0.0.0.0 or 127.0.0.1
	Upstream string `json:"upstream"` // what a Service should point at
	// Loopback means it only listens on 127.0.0.1/::1, which Caddy's
	// container can't reach.
	Loopback bool `json:"loopback,omitempty"`
}

// Candidate is a container or a user service that could become a Service.
type Candidate struct {
	Kind   string `json:"kind"` // container | service
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"` // image, or process name
	Unit   string `json:"unit,omitempty"`   // the systemd unit running it
	Ports  []Port `json:"ports"`
}

// Result is what Discover found, with any problems collecting it.
type Result struct {
	Candidates []Candidate `json:"candidates"`
	Warnings   []string    `json:"warnings"`
}

type podmanPort struct {
	HostIP        string `json:"host_ip"`
	ContainerPort int    `json:"container_port"`
	HostPort      int    `json:"host_port"`
	Range         int    `json:"range"`
	Protocol      string `json:"protocol"`
}

type podmanContainer struct {
	Names    []string          `json:"Names"`
	Image    string            `json:"Image"`
	Ports    []podmanPort      `json:"Ports"`
	Labels   map[string]string `json:"Labels"`
	Networks []string          `json:"Networks"`
	Pod      string            `json:"PodName"`
}

// HomeflareNetwork is the network Caddy shares with containers, where
// they're reachable by name.
const HomeflareNetwork = "homeflare"

func ownContainer(name string) bool { return strings.HasPrefix(name, "homeflare") }

// Parse reads what Script wrote in dir.
func Parse(dir string) Result {
	res := Result{Candidates: []Candidate{}, Warnings: []string{}}
	published := map[int]bool{}

	if b, err := os.ReadFile(filepath.Join(dir, "containers.json")); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		var cs []podmanContainer
		if err := json.Unmarshal(b, &cs); err != nil {
			res.Warnings = append(res.Warnings, "podman ps: "+err.Error())
		}
		for _, c := range cs {
			if len(c.Names) == 0 || ownContainer(c.Names[0]) || ownContainer(c.Pod) {
				continue
			}
			cand := Candidate{Kind: "container", Name: c.Names[0], Detail: c.Image, Unit: c.Labels["PODMAN_SYSTEMD_UNIT"], Ports: []Port{}}
			onHomeflare := false
			for _, n := range c.Networks {
				onHomeflare = onHomeflare || n == HomeflareNetwork
			}
			seen := map[int]bool{}
			for _, p := range c.Ports {
				if p.Protocol != "" && p.Protocol != "tcp" {
					continue
				}
				n := max(p.Range, 1)
				for i := 0; i < n && i < 20; i++ {
					cp, hp := p.ContainerPort+i, p.HostPort+i
					published[hp] = true
					if seen[cp] {
						continue
					}
					seen[cp] = true
					port := Port{Port: hp, Address: orAny(p.HostIP), Upstream: "host.containers.internal:" + strconv.Itoa(hp), Loopback: isLoopback(p.HostIP)}
					if onHomeflare {
						port = Port{Port: cp, Address: HomeflareNetwork, Upstream: c.Names[0] + ":" + strconv.Itoa(cp)}
					}
					cand.Ports = append(cand.Ports, port)
				}
			}
			if len(cand.Ports) > 0 {
				res.Candidates = append(res.Candidates, cand)
			}
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "podman.err")); len(strings.TrimSpace(string(b))) > 0 {
		res.Warnings = append(res.Warnings, "podman: "+firstLine(string(b)))
	}

	units := readCgroups(filepath.Join(dir, "cgroups.txt"))
	services := map[string]*Candidate{}
	if f, err := os.Open(filepath.Join(dir, "sockets.txt")); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			addr, port, procs, ok := parseSocket(sc.Text())
			if !ok || published[port] {
				continue
			}
			for _, p := range procs {
				if skipProcess(p.name) {
					continue
				}
				unit := units[p.pid]
				key, name := unit, strings.TrimSuffix(unit, ".service")
				if unit == "" || !strings.HasSuffix(unit, ".service") {
					key, name = "proc:"+p.name, p.name
				}
				if strings.HasPrefix(name, "homeflare") {
					continue
				}
				c := services[key]
				if c == nil {
					c = &Candidate{Kind: "service", Name: name, Detail: p.name, Ports: []Port{}}
					if strings.HasSuffix(unit, ".service") {
						c.Unit = unit
					}
					services[key] = c
				}
				if !hasPort(c.Ports, port) {
					c.Ports = append(c.Ports, Port{Port: port, Address: addr, Upstream: "host.containers.internal:" + strconv.Itoa(port), Loopback: isLoopback(addr)})
				} else if !isLoopback(addr) {
					// Listening on both loopback and a real address: reachable.
					for i := range c.Ports {
						if c.Ports[i].Port == port {
							c.Ports[i].Loopback, c.Ports[i].Address = false, addr
						}
					}
				}
			}
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ss.err")); len(strings.TrimSpace(string(b))) > 0 {
		res.Warnings = append(res.Warnings, "ss: "+firstLine(string(b)))
	}
	for _, c := range services {
		sort.Slice(c.Ports, func(i, j int) bool { return c.Ports[i].Port < c.Ports[j].Port })
		res.Candidates = append(res.Candidates, *c)
	}
	sort.SliceStable(res.Candidates, func(i, j int) bool {
		a, b := res.Candidates[i], res.Candidates[j]
		if a.Kind != b.Kind {
			return a.Kind == "container"
		}
		return a.Name < b.Name
	})
	return res
}

type proc struct {
	name string
	pid  int
}

var procRe = regexp.MustCompile(`\("([^"]*)",pid=(\d+)`)

// parseSocket reads an `ss -ltnpH` line:
// LISTEN 0 4096 0.0.0.0:8096 0.0.0.0:* users:(("jellyfin",pid=1234,fd=3))
func parseSocket(line string) (addr string, port int, procs []proc, ok bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "LISTEN" {
		return "", 0, nil, false
	}
	local := f[3]
	i := strings.LastIndex(local, ":")
	if i < 0 {
		return "", 0, nil, false
	}
	port, err := strconv.Atoi(local[i+1:])
	if err != nil {
		return "", 0, nil, false
	}
	addr = strings.Trim(local[:i], "[]")
	if j := strings.Index(addr, "%"); j >= 0 { // 127.0.0.53%lo
		addr = addr[:j]
	}
	for _, m := range procRe.FindAllStringSubmatch(line, -1) {
		pid, _ := strconv.Atoi(m[2])
		procs = append(procs, proc{m[1], pid})
	}
	return orAny(addr), port, procs, true
}

// readCgroups maps pids to their systemd unit: the last *.service (or
// *.scope) in "0::/user.slice/user-1000.slice/user@1000.service/app.slice/jellyfin.service".
func readCgroups(path string) map[int]string {
	out := map[int]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		pidS, cg, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidS)
		if err != nil {
			continue
		}
		_, path, _ := strings.Cut(cg, "::")
		parts := strings.Split(path, "/")
		for k := len(parts) - 1; k >= 0; k-- {
			p := parts[k]
			if strings.HasSuffix(p, ".service") && !strings.HasPrefix(p, "user@") || strings.HasSuffix(p, ".scope") {
				out[pid] = p
				break
			}
		}
	}
	return out
}

// Container plumbing, not things to expose.
func skipProcess(name string) bool {
	switch name {
	case "rootlessport", "rootlessport-ch", "pasta", "pasta.avx2", "slirp4netns", "conmon", "systemd-resolve", "aardvark-dns":
		return true
	}
	return false
}

func hasPort(ps []Port, n int) bool {
	for _, p := range ps {
		if p.Port == n {
			return true
		}
	}
	return false
}

func isLoopback(addr string) bool {
	return strings.HasPrefix(addr, "127.") || addr == "::1" || addr == "localhost"
}

func orAny(addr string) string {
	if addr == "" || addr == "*" || addr == "::" {
		return "0.0.0.0"
	}
	return addr
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// Discoverer runs Script on the host and parses the result.
type Discoverer interface {
	Discover(ctx context.Context) (Result, error)
}

func cleanup(dir string) { _ = os.RemoveAll(dir) }

var errNoStatus = fmt.Errorf("the discovery script didn't finish")
