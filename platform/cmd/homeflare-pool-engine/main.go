// Command homeflare-pool-engine is a workerd pool instance's container
// engine: a Docker-API proxy in the instance's network namespace, between
// workerd (`containerEngine.localDocker`) and the host's Podman. Stock
// workerd starts each Durable Object's container beside an egress sidecar
// and reaches that sidecar at 127.0.0.1 on a host-published port, which an
// instance on its own Podman network can't reach. This proxy:
//
//   - puts each sidecar on the pool's containers network, publishing
//     nothing, with host.docker.internal the instance's address there;
//   - answers a sidecar's inspect with a port on the instance's 127.0.0.1
//     that it listens on and relays to the sidecar;
//   - answers /networks/bridge with the instance's address as the gateway,
//     so workerd's egress listener binds where the sidecars reach it;
//   - sizes each container by its class's instance type, admits it against
//     the machine's container memory budget, and gives runner classes the
//     permissions a nested engine needs, without --privileged;
//   - adds the registry's pull credential to workerd's pulls from it;
//   - drops MemorySwappiness, which Podman refuses on cgroup v2;
//   - fences, before the first sidecar: the instance's own connections
//     (workerd connects containers' traffic itself) and the containers
//     network's bridge (for containers that skip their sidecar) reach the
//     Internet and the pool, never the LAN.
//
// Settings (environment), written by the platform into the instance's unit:
//
//	HF_ENGINE_UPSTREAM   the host Podman socket (mounted into the instance)
//	HF_ENGINE_LISTEN     the socket workerd uses
//	HF_ENGINE_SESSION    workerd's sessionId: container names are
//	                     workerd-<session>-<app>-<Class>-<id>
//	HF_POOL, HF_INSTANCE the pool and this instance's container name
//	HF_CONTAINERS_NETWORK the pool's containers network
//	HF_CLASSES           JSON file: {"<app>-<Class>": {"instance_type", "privileged"}}
//	HF_MEMORY_BUDGET_MB  what running containers may reserve together; 0: no budget
//	HF_REGISTRY, HF_REGISTRY_AUTH  the registry host and its X-Registry-Auth
//	HF_FENCE_IMAGE       an image with nft
//	HF_ROOTLESS_NETNS    the engine's rootless network namespace (the bridge
//	                     fence's place); empty: a rootful engine, fenced in the host's
//	HF_EDGE_DNAT         <LAN ip>:<port>=<host>:<port>: containers' connections to
//	                     this machine's LAN address go to Caddy's Workers-only
//	                     listener instead (a Worker's internal hostname resolves
//	                     to the LAN, which the fence refuses), as celld's fence
//	                     does; through this engine, since Podman isolates
//	                     networks from each other
//	HF_PRIVATE_PORTS     the instance's own ports (cluster, router, admin),
//	                     which containers may not reach
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ingressPort = "39001"
	ingressKey  = ingressPort + "/tcp"
	label       = "homeflare.pool-engine"
	defaultType = "dev"
	admitWait   = 2 * time.Minute
)

// instanceTypes are Cloudflare's: vCPUs and memory in MiB.
var instanceTypes = map[string]struct {
	cpus float64
	mib  int64
}{
	"lite": {1.0 / 16, 256}, "dev": {1.0 / 16, 256}, "basic": {0.25, 1024},
	"standard-1": {0.5, 4096}, "standard": {0.5, 4096}, "standard-2": {1, 6144},
	"standard-3": {2, 8192}, "standard-4": {4, 12288},
}

// runner is what a class marked privileged gets: enough for an engine and
// bubblewrap inside the container, short of --privileged (host devices stay
// hidden, seccomp stays on, SELinux confines it as a container engine).
var runnerCaps = []string{"NET_ADMIN", "SYS_ADMIN", "NET_RAW", "MKNOD", "AUDIT_WRITE"}
var runnerSecurity = []string{"unmask=/proc/sys:/sys/fs/cgroup", "label=type:container_engine_t"}

type class struct {
	InstanceType string `json:"instance_type"`
	Privileged   bool   `json:"privileged"`
}

type engine struct {
	upstream, session, pool, instance, network string
	classes, registry, registryAuth            string
	fenceImage, rootlessNetns, edgeDNAT        string
	privatePorts                               string
	budget                                     int64 // bytes; 0: none
	api                                        *http.Client

	mu       sync.Mutex
	self     string // the instance's address on the containers network
	subnet   string
	bridge   string            // the containers network's bridge interface
	own      []string          // the instance's networks' subnets
	fenced   string            // the instance fence's rules as last loaded
	bridgeAt string            // the bridge fence's rules as last loaded
	edgeAt   string            // where the edge relay listens: <self>:<port>
	relays   map[string]string // sidecar -> 127.0.0.1 port
	admitted sync.Mutex
}

func main() {
	e := &engine{
		upstream: os.Getenv("HF_ENGINE_UPSTREAM"), session: os.Getenv("HF_ENGINE_SESSION"),
		pool: os.Getenv("HF_POOL"), instance: os.Getenv("HF_INSTANCE"), network: os.Getenv("HF_CONTAINERS_NETWORK"),
		classes: os.Getenv("HF_CLASSES"), registry: os.Getenv("HF_REGISTRY"), registryAuth: os.Getenv("HF_REGISTRY_AUTH"),
		fenceImage: os.Getenv("HF_FENCE_IMAGE"), rootlessNetns: os.Getenv("HF_ROOTLESS_NETNS"),
		edgeDNAT: os.Getenv("HF_EDGE_DNAT"), privatePorts: os.Getenv("HF_PRIVATE_PORTS"),
		relays: map[string]string{},
	}
	if mb, _ := strconv.ParseInt(os.Getenv("HF_MEMORY_BUDGET_MB"), 10, 64); mb > 0 {
		e.budget = mb << 20
	}
	e.api = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", e.upstream)
	}}}
	listen := os.Getenv("HF_ENGINE_LISTEN")
	_ = os.Remove(listen)
	l, err := net.Listen("unix", listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("pool engine for %s on %s (containers network %s)", e.instance, listen, e.network)
	log.Fatal(http.Serve(l, e.proxy()))
}

// call is a request to the host's Podman.
func (e *engine) call(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(ctx, method, "http://podman"+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := e.api.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return b, res.StatusCode, err
}

// learn finds the instance's address and networks, once.
func (e *engine) learn(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.self != "" {
		return nil
	}
	b, code, err := e.call(ctx, "GET", "/containers/"+url.PathEscape(e.instance)+"/json", nil)
	if err != nil || code != 200 {
		return fmt.Errorf("inspect %s: %d %v", e.instance, code, err)
	}
	var c struct {
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress   string
				IPPrefixLen int
			}
		}
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return err
	}
	var own []string
	for name, n := range c.NetworkSettings.Networks {
		if n.IPAddress == "" {
			continue
		}
		_, cidr, err := net.ParseCIDR(fmt.Sprintf("%s/%d", n.IPAddress, n.IPPrefixLen))
		if err != nil {
			continue
		}
		own = append(own, cidr.String())
		if name == e.network {
			e.self, e.subnet = n.IPAddress, cidr.String()
		}
	}
	if e.self == "" {
		return fmt.Errorf("%s isn't on the containers network %s", e.instance, e.network)
	}
	b, code, err = e.call(ctx, "GET", "/v5.0.0/libpod/networks/"+url.PathEscape(e.network)+"/json", nil)
	if err != nil || code != 200 {
		return fmt.Errorf("inspect network %s: %d %v", e.network, code, err)
	}
	var n struct {
		Interface string `json:"network_interface"`
	}
	_ = json.Unmarshal(b, &n)
	e.bridge, e.own = n.Interface, own
	log.Printf("instance %s on %s (bridge %s); fence allows %v", e.self, e.subnet, e.bridge, own)
	return nil
}

const private4 = "10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 100.64.0.0/10"
const private6 = "fc00::/7, fe80::/10"

// fence loads both fences, once per process (the bridge fence again when
// the rootless network namespace is new: its rules go with it).
func (e *engine) fence(ctx context.Context) error {
	if err := e.learn(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	table := "homeflare_pool_" + regexp.MustCompile(`[^a-zA-Z0-9_]`).ReplaceAllString(e.pool, "_")
	dnat, allow := "", ""
	if from, relay, err := e.edgeRelay(); err != nil {
		log.Printf("edge redirect off: %v", err)
	} else if from != "" {
		// To this instance's relay, on the same bridge: Podman's isolation
		// drops traffic between networks. The masquerade sends the relay's
		// replies back through here, to be un-NATed.
		fh, fp, _ := net.SplitHostPort(from)
		rh, rp, _ := net.SplitHostPort(relay)
		dnat = fmt.Sprintf(`
  chain bridge_dnat {
    type nat hook prerouting priority dstnat - 10; policy accept;
    iifname %[1]q ip daddr %[2]s tcp dport %[3]s dnat ip to %[4]s
  }
  chain bridge_snat {
    type nat hook postrouting priority srcnat - 10; policy accept;
    oifname %[1]q ip daddr %[5]s tcp dport %[6]s ct status dnat masquerade
  }`, e.bridge, fh, fp, relay, rh, rp)
	}
	bridgeRules := fmt.Sprintf(`table inet %[1]s
delete table inet %[1]s
table inet %[1]s {%[6]s
  chain bridge_input {
    type filter hook input priority -10; policy accept;
    iifname %[2]q ct state established,related accept
    iifname %[2]q meta l4proto { udp, tcp } th dport 53 accept
    iifname %[2]q reject
  }
  chain bridge_forward {
    type filter hook forward priority -10; policy accept;
    iifname %[2]q ct state established,related accept
    iifname %[2]q ip daddr %[3]s accept%[7]s
    iifname %[2]q ip daddr { %[4]s } reject
    iifname %[2]q ip6 daddr { %[5]s } reject
  }
}
`, table, e.bridge, e.subnet, private4, private6, dnat, allow)
	bridgeNS := "host"
	if e.rootlessNetns != "" {
		bridgeNS = "ns:" + e.rootlessNetns
	}
	// The bridge fence: checked every time, since a new rootless network
	// namespace starts without it.
	// Rules that changed (the pod's address, say) load again in any case.
	script := "nft list table inet " + table + " >/dev/null 2>&1 || printf '%s' \"$NFT\" | nft -f -"
	if bridgeRules != e.bridgeAt {
		script = "printf '%s' \"$NFT\" | nft -f -"
	}
	if err := e.nft(ctx, bridgeNS, script, bridgeRules); err != nil {
		return fmt.Errorf("bridge fence: %w", err)
	}
	e.bridgeAt = bridgeRules
	// workerd dials containers' intercepted HTTPS itself, from here: the
	// edge redirect applies to the instance too.
	edgeOut := ""
	if from, to, err := e.edge(); err == nil && from != "" {
		fh, fp, _ := net.SplitHostPort(from)
		th, tp, _ := net.SplitHostPort(to)
		// The route to the LAN chose the source address; the masquerade
		// gives the redirected connection the pool network's, for replies.
		edgeOut = fmt.Sprintf(`
  chain edge_output {
    type nat hook output priority -110; policy accept;
    ip daddr %s tcp dport %s dnat ip to %s
  }
  chain edge_postrouting {
    type nat hook postrouting priority 90; policy accept;
    ip daddr %s tcp dport %s ct status dnat masquerade
  }`, fh, fp, to, th, tp)
	}
	instanceRules := fmt.Sprintf(`table inet homeflare_engine
delete table inet homeflare_engine
table inet homeflare_engine {%[5]s
  chain output {
    type filter hook output priority 0; policy accept;
    ct state established,related accept
    oifname "lo" accept
    ip daddr { %[1]s } accept
    ip daddr { %[2]s } reject
    ip6 daddr { %[3]s } reject
  }%[4]s
}
`, strings.Join(e.own, ", "), private4, private6, e.privateInput(), edgeOut)
	if e.fenced == instanceRules {
		return nil
	}
	if err := e.nft(ctx, "container:"+e.instance, "printf '%s' \"$NFT\" | nft -f -", instanceRules); err != nil {
		return fmt.Errorf("instance fence: %w", err)
	}
	e.fenced = instanceRules
	log.Printf("fenced: the instance and bridge %s reach the Internet and %v only", e.bridge, e.own)
	return nil
}

// nft runs script (with $NFT set to rules) in a one-off container in the
// network namespace mode, as celld loads its fence.
func (e *engine) nft(ctx context.Context, mode, script, rules string) error {
	b, code, err := e.call(ctx, "POST", "/containers/create", map[string]any{
		"Image": e.fenceImage, "Entrypoint": []string{"sh", "-c"}, "Cmd": []string{script},
		"Env":        []string{"NFT=" + rules},
		"Labels":     map[string]string{label + ".fence": e.pool},
		"HostConfig": map[string]any{"NetworkMode": mode, "CapAdd": []string{"NET_ADMIN"}, "AutoRemove": false},
	})
	if err != nil || code != 201 {
		return fmt.Errorf("create: %d %s %v", code, bytes.TrimSpace(b), err)
	}
	var created struct{ Id string }
	_ = json.Unmarshal(b, &created)
	defer e.call(context.Background(), "DELETE", "/containers/"+created.Id+"?force=true", nil)
	if b, code, err = e.call(ctx, "POST", "/containers/"+created.Id+"/start", nil); err != nil || code >= 300 {
		return fmt.Errorf("start: %d %s %v", code, bytes.TrimSpace(b), err)
	}
	b, _, err = e.call(ctx, "POST", "/containers/"+created.Id+"/wait", nil)
	if err != nil {
		return err
	}
	var w struct{ StatusCode int }
	_ = json.Unmarshal(b, &w)
	if w.StatusCode != 0 {
		logs, _, _ := e.call(ctx, "GET", "/containers/"+created.Id+"/logs?stdout=1&stderr=1", nil)
		return fmt.Errorf("nft exited %d: %s", w.StatusCode, strings.TrimSpace(string(bytes.ToValidUTF8(logs, nil))))
	}
	return nil
}

// classOf is the class key (<app>-<Class>) of a container named
// workerd-<session>-<key>-<64 hex>[-proxy].
func (e *engine) classOf(name string) string {
	name = strings.TrimSuffix(strings.TrimPrefix(name, "workerd-"+e.session+"-"), "-proxy")
	if i := strings.LastIndex(name, "-"); i > 0 && len(name)-i-1 == 64 {
		return name[:i]
	}
	return ""
}

func (e *engine) class(key string) class {
	c := class{InstanceType: defaultType}
	b, err := os.ReadFile(e.classes)
	if err != nil {
		return c
	}
	var all map[string]class
	if json.Unmarshal(b, &all) == nil {
		if got, ok := all[key]; ok {
			if got.InstanceType == "" {
				got.InstanceType = defaultType
			}
			c = got
		}
	}
	return c
}

// reserved is the memory running containers of every pool engine hold.
func (e *engine) reserved(ctx context.Context) (int64, error) {
	b, code, err := e.call(ctx, "GET", "/containers/json?filters="+url.QueryEscape(`{"label":["`+label+`"]}`), nil)
	if err != nil || code != 200 {
		return 0, fmt.Errorf("list containers: %d %v", code, err)
	}
	var list []struct{ Id string }
	_ = json.Unmarshal(b, &list)
	var sum int64
	for _, c := range list {
		b, _, err := e.call(ctx, "GET", "/containers/"+c.Id+"/json", nil)
		if err != nil {
			continue
		}
		var i struct{ HostConfig struct{ Memory int64 } }
		_ = json.Unmarshal(b, &i)
		sum += i.HostConfig.Memory
	}
	return sum, nil
}

// admit waits until the container's memory fits the budget.
func (e *engine) admit(ctx context.Context, name string, mem int64) error {
	if e.budget == 0 {
		return nil
	}
	e.admitted.Lock()
	defer e.admitted.Unlock()
	deadline := time.Now().Add(admitWait)
	for {
		used, err := e.reserved(ctx)
		if err != nil {
			return err
		}
		if used+mem <= e.budget {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the machine's container budget (%d MiB) is taken: %d MiB reserved, %s needs %d MiB", e.budget>>20, used>>20, name, mem>>20)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// create rewrites a container's create request.
func (e *engine) create(ctx context.Context, name string, req map[string]any) error {
	hc, _ := req["HostConfig"].(map[string]any)
	if hc == nil {
		hc = map[string]any{}
		req["HostConfig"] = hc
	}
	delete(hc, "MemorySwappiness")
	labels, _ := req["Labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	labels[label] = e.pool
	labels[label+".instance"] = e.instance
	req["Labels"] = labels
	if strings.HasSuffix(name, "-proxy") {
		if err := e.fence(ctx); err != nil {
			return err
		}
		hc["NetworkMode"] = e.network
		hc["PublishAllPorts"] = false
		delete(hc, "PortBindings")
		hc["ExtraHosts"] = []string{"host.docker.internal:" + e.self}
		return nil
	}
	if !strings.HasPrefix(fmt.Sprint(hc["NetworkMode"]), "container:") {
		return nil // not a Durable Object's container (a snapshot helper, say)
	}
	key := e.classOf(name)
	c := e.class(key)
	t, ok := instanceTypes[c.InstanceType]
	if !ok {
		t = instanceTypes[defaultType]
	}
	mem := t.mib << 20
	hc["Memory"] = mem
	hc["MemorySwap"] = mem
	hc["NanoCpus"] = int64(t.cpus * 1e9)
	hc["PidsLimit"] = 8192
	labels[label+".class"] = key
	if c.Privileged {
		hc["CapAdd"] = appendNew(hc["CapAdd"], runnerCaps)
		hc["SecurityOpt"] = appendNew(hc["SecurityOpt"], runnerSecurity)
		// The nested engine's storage, on the host's disk: overlayfs can't
		// stack on the container's own. It goes with the container (v=true
		// on every delete), as celld's does.
		vols, _ := req["Volumes"].(map[string]any)
		if vols == nil {
			vols = map[string]any{}
		}
		vols["/var/lib/docker"] = map[string]any{}
		req["Volumes"] = vols
	}
	return e.admit(ctx, name, mem)
}

func appendNew(v any, add []string) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, fmt.Sprint(x))
		}
	}
	for _, a := range add {
		found := false
		for _, o := range out {
			found = found || o == a
		}
		if !found {
			out = append(out, a)
		}
	}
	return out
}

// relay listens on the instance's 127.0.0.1 and copies to target.
func (e *engine) relay(name, target string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p, ok := e.relays[name]; ok {
		return p
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Printf("relay for %s: %v", name, err)
		return ""
	}
	_, p, _ := net.SplitHostPort(l.Addr().String())
	e.relays[name] = p
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				u, err := net.DialTimeout("tcp", target, 5*time.Second)
				if err != nil {
					return
				}
				defer u.Close()
				go func() { _, _ = io.Copy(u, c); u.(*net.TCPConn).CloseWrite() }()
				_, _ = io.Copy(c, u)
			}()
		}
	}()
	return p
}

// forget closes a removed sidecar's relay.
func (e *engine) forget(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.relays, name) // its listener stays until exit; ports are cheap
}

var (
	createRE  = regexp.MustCompile(`/containers/create$`)
	inspectRE = regexp.MustCompile(`/containers/([^/]+)/json$`)
	deleteRE  = regexp.MustCompile(`/containers/([^/]+)$`)
	bridgeRE  = regexp.MustCompile(`/networks/bridge$`)
	pullRE    = regexp.MustCompile(`/images/create$`)
)

type refused struct{ error }

func (e *engine) proxy() http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "podman"
			r.Out.Header.Del("Accept-Encoding")
			path := r.In.URL.Path
			switch {
			case r.In.Method == http.MethodPost && pullRE.MatchString(path):
				if e.registry != "" && strings.HasPrefix(r.In.URL.Query().Get("fromImage"), e.registry+"/") {
					r.Out.Header.Set("X-Registry-Auth", e.registryAuth)
				}
			case r.In.Method == http.MethodDelete && deleteRE.MatchString(path):
				e.forget(deleteRE.FindStringSubmatch(path)[1])
				q := r.Out.URL.Query()
				q.Set("v", "true") // a runner's engine storage goes with it
				r.Out.URL.RawQuery = q.Encode()
			}
		},
		ModifyResponse: func(res *http.Response) error {
			path := res.Request.URL.Path
			m := inspectRE.FindStringSubmatch(path)
			sidecar := m != nil && strings.HasSuffix(m[1], "-proxy")
			if res.StatusCode != 200 || res.Request.Method != http.MethodGet || (!sidecar && !bridgeRE.MatchString(path)) {
				return nil
			}
			b, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				return err
			}
			var doc map[string]any
			if json.Unmarshal(b, &doc) == nil {
				if sidecar {
					e.answerSidecar(m[1], doc)
				} else if e.learn(res.Request.Context()) == nil {
					doc["IPAM"] = map[string]any{"Driver": "default", "Config": []any{map[string]any{"Subnet": e.subnet, "Gateway": e.self}}}
				}
				b, _ = json.Marshal(doc)
			}
			res.Body = io.NopCloser(bytes.NewReader(b))
			res.ContentLength = int64(len(b))
			res.Header.Set("Content-Length", strconv.Itoa(len(b)))
			res.Header.Del("Transfer-Encoding")
			return nil
		},
		Transport: e.api.Transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "homeflare pool engine: " + err.Error()})
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && createRE.MatchString(r.URL.Path) {
			if err := e.rewriteCreate(r); err != nil {
				var ref refused
				status := http.StatusInternalServerError
				if errors.As(err, &ref) {
					status = http.StatusServiceUnavailable
				}
				log.Printf("refused %s: %v", r.URL.Query().Get("name"), err)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "homeflare pool engine: " + err.Error()})
				return
			}
		}
		rp.ServeHTTP(w, r)
	})
}

func (e *engine) rewriteCreate(r *http.Request) error {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	var req map[string]any
	if err := json.Unmarshal(b, &req); err != nil {
		return err
	}
	name := r.URL.Query().Get("name")
	if err := e.create(r.Context(), name, req); err != nil {
		if strings.Contains(err.Error(), "budget") {
			return refused{err}
		}
		return err
	}
	b, _ = json.Marshal(req)
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.Header.Set("Content-Length", strconv.Itoa(len(b)))
	return nil
}

// answerSidecar reports the sidecar's ingress as a port on 127.0.0.1 that
// relays to it on the containers network.
func (e *engine) answerSidecar(name string, doc map[string]any) {
	ns, _ := doc["NetworkSettings"].(map[string]any)
	if ns == nil {
		return
	}
	nets, _ := ns["Networks"].(map[string]any)
	n, _ := nets[e.network].(map[string]any)
	ip, _ := n["IPAddress"].(string)
	if ip == "" {
		return
	}
	p := e.relay(name, net.JoinHostPort(ip, ingressPort))
	if p == "" {
		return
	}
	ports, _ := ns["Ports"].(map[string]any)
	if ports == nil {
		ports = map[string]any{}
	}
	ports[ingressKey] = []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": p}}
	ns["Ports"] = ports
}

// privateInput is the instance fence's input chain: containers, on the
// containers network, reach the egress listeners and the edge relay, never
// the instance's own ports (an admin port that runs D1 queries, say).
func (e *engine) privateInput() string {
	var ports []string
	for _, p := range strings.Split(e.privatePorts, ",") {
		if p = strings.TrimSpace(p); p != "" {
			ports = append(ports, p)
		}
	}
	if len(ports) == 0 {
		return ""
	}
	return fmt.Sprintf(`
  chain input {
    type filter hook input priority 0; policy accept;
    iifname "lo" accept
    ip saddr %s tcp dport { %s } reject with tcp reset
  }`, e.subnet, strings.Join(ports, ", "))
}

// edgeRelay starts, once, the relay containers' edge connections are sent
// to, on this instance's address on the containers network: from is the
// LAN address they dial, relay where they're sent.
func (e *engine) edgeRelay() (from, relay string, err error) {
	from, to, err := e.edge()
	if err != nil || from == "" {
		return "", "", err
	}
	if e.edgeAt == "" {
		_, port, _ := net.SplitHostPort(to)
		at := net.JoinHostPort(e.self, port)
		l, err := net.Listen("tcp", at)
		if err != nil {
			return "", "", err
		}
		e.edgeAt = at
		_, target, _ := strings.Cut(e.edgeDNAT, "=")
		go serveRelay(l, target)
	}
	return from, e.edgeAt, nil
}

// serveRelay copies each connection to target, resolved each time (the
// pod's address changes when it restarts).
func serveRelay(l net.Listener, target string) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			u, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				return
			}
			defer u.Close()
			go func() { _, _ = io.Copy(u, c); u.(*net.TCPConn).CloseWrite() }()
			_, _ = io.Copy(c, u)
		}()
	}
}

// edge is HF_EDGE_DNAT with its target resolved: from (the LAN address and
// port) and to (an IPv4 address and port); both empty when it's off.
func (e *engine) edge() (from, to string, err error) {
	if e.edgeDNAT == "" {
		return "", "", nil
	}
	from, target, ok := strings.Cut(e.edgeDNAT, "=")
	if !ok {
		return "", "", fmt.Errorf("HF_EDGE_DNAT %q isn't <ip>:<port>=<host>:<port>", e.edgeDNAT)
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return "", "", err
	}
	if _, _, err := net.SplitHostPort(from); err != nil {
		return "", "", err
	}
	addrs, err := net.LookupIP(host)
	if err != nil {
		return "", "", err
	}
	for _, a := range addrs {
		if a.To4() != nil {
			return from, net.JoinHostPort(a.String(), port), nil
		}
	}
	return "", "", fmt.Errorf("%s has no IPv4 address", host)
}
