// Command homeflare-platform is Homeflare's control plane: the
// Cloudflare-compatible API plus Homeflare's own routes.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/aigw"
	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/api/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/api/homeflare"
	"github.com/jason-s13r/homeflare/platform/internal/appmetrics"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/builds"
	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/convert"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/diskusage"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/email"
	"github.com/jason-s13r/homeflare/platform/internal/localdns"
	"github.com/jason-s13r/homeflare/platform/internal/mcp"
	dnscf "github.com/jason-s13r/homeflare/platform/internal/providers/dns/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/providers/ingress/cloudflared"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy/caddy"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/celld"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/pool"
	"github.com/jason-s13r/homeflare/platform/internal/providers/s3"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
	"github.com/jason-s13r/homeflare/platform/internal/registry"
	"github.com/jason-s13r/homeflare/platform/internal/resources"
	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
	"github.com/jason-s13r/homeflare/platform/internal/usage"
	"github.com/jason-s13r/homeflare/platform/internal/version"
	"github.com/jason-s13r/homeflare/platform/internal/workers"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("homeflare-platform", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	log.Info("homeflare", "version", version.Version)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "state.json"))
	if err != nil {
		return err
	}
	if err := bootstrap(st, cfg, log); err != nil {
		return err
	}

	logKey := sha256.Sum256([]byte("homeflare-telemetry:" + cfg.SecretKey))
	tel := &telemetry.Service{
		Dir: filepath.Join(cfg.DataDir, "logs"), Retention: cfg.LogRetention, Key: logKey[:],
		Now: time.Now, Log: log,
		AppForHost: func(host string) string { return appForHost(st, cfg.Domain, host) },
		CronsFor: func(app string) []string {
			var out []string
			st.View(func(s store.State) {
				if a := s.FindApp(app); a != nil && a.Crons != nil {
					out = *a.Crons
				}
			})
			return out
		},
	}

	relay, err := newEmailRelay(cfg, log)
	if err != nil {
		return err
	}

	// The user's Podman socket: service upstreams, process views, and
	// joining runtimes' networks.
	var pm *podman.Client
	if sock := getenv("HOMEFLARE_PODMAN_SOCKET", "/run/podman/podman.sock"); sock != "" {
		if _, err := os.Stat(sock); err == nil {
			pm = podman.New(sock)
		}
	}

	// runtimeOf names the app's runtime ("celld" or "pool").
	runtimeOf := func(app string) string {
		name := "celld"
		st.View(func(s store.State) {
			if a := s.FindApp(app); a != nil {
				name = a.RuntimeName()
			}
		})
		return name
	}
	var units celld.Units
	if dir := os.Getenv("HOMEFLARE_QUADLET_DIR"); dir != "" {
		su := celld.SystemdUnits{QuadletDir: dir, DropIn: func(app string) string {
			return runtimeDropIn(cfg, tel, relay, app)
		}}
		if pm != nil {
			su.Join = func(ctx context.Context, app string) error {
				_, err := joinRuntimeNetwork(ctx, pm, celld.Network(app))
				return err
			}
			su.Leave = func(ctx context.Context, app string) error { return leaveRuntimeNetwork(ctx, pm, celld.Network(app)) }
		} else {
			log.Warn("no Podman socket: runtimes' networks won't be joined to the homeflare pod")
		}
		units = su
	} else {
		log.Warn("HOMEFLARE_QUADLET_DIR not set: deploys won't start runtimes")
	}
	cipher, err := secrets.New(cfg.SecretKey)
	if err != nil {
		return fmt.Errorf("HOMEFLARE_SECRET_KEY: %w", err)
	}
	rt := &celld.Runtime{Bin: cfg.CelldBin, BucketFor: cfg.AppBucket, Units: units, Store: s3.FromEnv(), PerAppBucket: cfg.BucketPerApp(), Email: relay != nil,
		// Each app's door key: from the platform's secret, so it survives
		// restarts without being stored.
		DoorKey: func(app string) string {
			m := hmac.New(sha256.New, []byte(cfg.SecretKey))
			m.Write([]byte("homeflare-door:" + app))
			return hex.EncodeToString(m.Sum(nil))
		},
	}
	if os.Getenv("HOMEFLARE_CELLD_METER") != "off" && cfg.TelemetryURL != "" && cfg.TelemetryURL != "off" { // HOMEFLARE_CELLD_METER=off turns it off
		// celld doesn't meter D1, KV and R2: each app's wrapper counts them
		// and posts here (see usageApp below).
		rt.Meter = func(app string) (string, string) {
			return strings.TrimSuffix(cfg.TelemetryURL, "/") + "/usage-app/" + url.PathEscape(app), tel.Token(usageAppSubject(app))
		}
	}
	if pm != nil {
		rt.RemoveCache = func(ctx context.Context, app string) error { return pm.RemoveVolume(ctx, "homeflare-runtime-"+app) }
	}
	if cfg.Containers {
		// celld deploy builds container images with a Podman CLI on the
		// user's socket and saves them to the fleet bucket; each runtime
		// loads them into the engine on HOMEFLARE_CONTAINERS_SOCKET.
		rt.Containers = true
		rt.DeployEnv = []string{"CELLD_DOCKER=" + cfg.ContainerBuilder, "CONTAINER_HOST=unix://" + cfg.BuildSocket}
		log.Info("Workers can run containers", "engine", cfg.ContainersSocket)
	}
	reg, err := newRegistry(cfg, st)
	if err != nil {
		return err
	}
	if reg != nil {
		// celld deploy pulls Wrangler's images from the registry with this.
		authFile := filepath.Join(cfg.DataDir, "registry-auth.json")
		if err := reg.AuthFile(authFile); err != nil {
			return fmt.Errorf("registry auth file: %w", err)
		}
		rt.DeployEnv = append(rt.DeployEnv, "REGISTRY_AUTH_FILE="+authFile)
		log.Info("container registry", "host", reg.Host, "upstream", reg.Upstream.String())
	}
	if cfg.BucketPerApp() {
		rt.Buckets = s3.FromEnv()
		log.Info("each app has its own fleet bucket", "pattern", cfg.Bucket)
	}
	// workerd pools: Workers grouped into clusters, each with its own
	// bucket, network and instances (homeflare-pool-<pool>-<n>).
	pools := newPools(cfg, st, tel, pm, relay)
	if cfg.Containers && reg != nil {
		pools.Containers = poolContainers(cfg, reg, pm, log)
	}
	router := &runtime.Router{
		DefaultName: "celld", Default: rt,
		Others: map[string]runtime.Runtime{store.PoolRuntime: pools},
		Of:     runtimeOf,
	}
	deps := &api.Deps{
		Pools:     pools,
		CelldDoor: rt,
		Usage:     &usage.Store{Dir: filepath.Join(cfg.DataDir, "usage"), Now: time.Now},
		Config:    cfg,
		Store:     st,
		Log:       log,
		Now:       time.Now,
		Runtime:   router,
		Telemetry: tel,
		AI:        &aigw.Gateway{Store: st, Cipher: cipher, Log: log, Now: time.Now},
		Deploy: &deploy.Service{
			Store: st, Runtime: router, Cipher: cipher, Log: log, Now: time.Now, NewAppRuntime: cfg.NewAppRuntime,
			BuildDir: filepath.Join(cfg.DataDir, "builds"), Pools: pools,
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	edgeSvc, err := newEdge(cfg, st, units != nil, log)
	if err != nil {
		return err
	}
	// Homeflare's resolver: CoreDNS answers its names on the LAN and the
	// tailnet from files the platform writes (HOMEFLARE_DNS=on).
	if dir := os.Getenv("HOMEFLARE_DNS_DIR"); dir != "" && os.Getenv("HOMEFLARE_DNS") == "on" {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			log.Warn("HOMEFLARE_DNS_DIR isn't a directory: the resolver is off", "dir", dir)
		} else {
			ldns := &localdns.Service{
				Dir: dir, Domain: cfg.Domain, Store: st, Log: log,
				LookupHost: os.Getenv("HOMEFLARE_DNS_LOOKUP_HOST"),
				Networks: []localdns.Network{
					{Name: localdns.LAN, IP: cfg.EdgeIP, Port: atoiDefault(os.Getenv("HOMEFLARE_DNS_LAN_PORT"), 5300)},
					{Name: localdns.Tailnet, IP: os.Getenv("HOMEFLARE_TAILSCALE_IP"), Port: atoiDefault(os.Getenv("HOMEFLARE_DNS_TAILNET_PORT"), 5301)},
				},
			}
			if units != nil {
				ldns.Reloader = caddy.SystemdReloader{Unit: "homeflare-dns.service"}
			}
			deps.LocalDNS = ldns
			if edgeSvc != nil {
				edgeSvc.LocalDNS = ldns
			} else if err := ldns.Write(ctx); err != nil {
				log.Warn("write DNS config", "err", err)
			}
			log.Info("resolver on", "dir", dir, "lan", cfg.EdgeIP, "tailnet", os.Getenv("HOMEFLARE_TAILSCALE_IP"))
		}
	}
	if edgeSvc != nil {
		deps.Edge = edgeSvc
		deps.Deploy.Edge = edgeSvc
		edgeSvc.Apply(ctx)
	}

	assetKey := sha256.Sum256([]byte("homeflare-assets:" + cfg.SecretKey))
	deps.Workers = &workers.Builder{
		Assets: &workers.Assets{Dir: filepath.Join(cfg.DataDir, "assets"), Key: assetKey[:], Now: time.Now},
		Now:    time.Now,
	}

	if b, err := newBuilds(cfg, st, cipher, units != nil, log); err != nil {
		return err
	} else if b != nil {
		deps.Builds = b
		go b.Run(ctx)
	}

	deps.Podman = pm

	// Converting a celld Worker into a workerd pool: exports with celld's
	// CLI here, imports in a builder container on the builds volume.
	if pm != nil && units != nil && os.Getenv("HOMEFLARE_BUILDS") != "off" && os.Getenv("HOMEFLARE_BUILDS") != "local" {
		conv := &convert.Service{
			Store: st, Deploy: deps.Deploy, CelldBin: cfg.CelldBin, BucketFor: cfg.AppBucket,
			CelldR2: rt, PoolR2: pools.Storage(), S3: s3.FromEnv(),
			Podman: pm, Image: getenv("HOMEFLARE_BUILDER_IMAGE", "localhost/homeflare-builder:latest"),
			Volume: "homeflare-builds", Dir: getenv("HOMEFLARE_BUILDS_DIR", "/builds"), Network: "homeflare",
			APIURL: getenv("HOMEFLARE_CONVERT_API_URL", "http://homeflare:8787"), Now: time.Now, Log: log,
		}
		deps.Convert = conv
		// Undo a conversion a restart cut off.
		go conv.Recover(ctx)
	}

	// Resource use of containers, user units and the machine, sampled
	// every 10s; the last hour in memory, minute rollups on disk.
	deps.Resources = &resources.Sampler{
		Podman: deps.Podman, Units: os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "",
		Dir: filepath.Join(cfg.DataDir, "resources"), Retention: cfg.LogRetention,
		ProcDir: getenv("HOMEFLARE_HOST_PROC", "/proc"), Log: log,
	}
	go deps.Resources.Run(ctx)
	// Prometheus endpoints the user gave processes, scraped every 30s.
	deps.AppMetrics = &appmetrics.Scraper{Log: log, Targets: func() map[string]string {
		out := map[string]string{}
		st.View(func(s store.State) {
			for k, u := range s.AppMetrics {
				out[k] = u
			}
		})
		return out
	}}
	go deps.AppMetrics.Run(ctx)
	// Disks, images, volumes, buckets and the platform's data, every 10 minutes.
	deps.DiskUsage = &diskusage.Collector{Podman: deps.Podman, DataDir: cfg.DataDir, Log: log}
	if cli := s3.FromEnv(); cli != nil && cli.Endpoint != "" {
		deps.DiskUsage.S3 = cli
	}
	go deps.DiskUsage.Run(ctx)
	// Unit journals: journalctl runs on the host and writes to a FIFO in a
	// directory shared with this container.
	if dir := getenv("HOMEFLARE_RUNTIME_SHARE", "/run/homeflare-host"); dir != "" {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			systemdbus.FIFODir = dir
			systemdbus.HostFIFODir = getenv("HOMEFLARE_HOST_RUNTIME", dir)
		}
	}

	go pruneExpired(ctx, st, log)
	go tel.Run(ctx)
	if ln, err := net.Listen("tcp", cfg.AccessLogListen); err != nil {
		log.Warn("can't receive Caddy's access log: requests won't show in Worker logs", "addr", cfg.AccessLogListen, "err", err)
	} else {
		go tel.ServeAccessLog(ctx, ln)
	}
	if units != nil && pm != nil {
		go rejoinRuntimeNetworks(ctx, pm, log)
	}
	if units != nil {
		// Give existing runtimes their settings (restarts them once on a change).
		// A Worker in a pool owns nothing itself: what it brought in is the
		// pool's (as for one moved into a pool before the move did that).
		_ = st.Update(func(s *store.State) error {
			for _, a := range s.Apps {
				if a.Runtime == store.PoolRuntime && a.Pool != "" {
					s.MoveIntoPool(a.Name, a.Pool)
				}
			}
			return nil
		})
		go func() {
			var apps []string
			poolsInUse := map[string]bool{}
			st.View(func(s store.State) {
				for _, a := range s.Apps {
					if _, ok := a.Current(); ok && !a.Stopped {
						if a.Runtime == store.PoolRuntime {
							poolsInUse[a.Pool] = true
						} else {
							apps = append(apps, a.Name)
						}
					}
				}
			})
			for _, app := range apps {
				if err := units.Ensure(ctx, app); err != nil {
					log.Warn("update runtime settings", "app", app, "err", err)
				}
			}
			// Pools: their configs and units up to date, their instances
			// running (and restarted once if either changed).
			for p := range poolsInUse {
				if err := pools.EnsurePool(ctx, p); err != nil {
					log.Warn("start pool", "pool", p, "err", err)
				}
			}
		}()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	// celld's OpenTelemetry export; each app's runtime has its own token.
	mux.HandleFunc("POST /otlp/v1/logs", tel.HandleOTLP)
	mux.HandleFunc("POST /otlp/v1/traces", tel.HandleOTLP)
	// Workers in workerd pools report through their pool's tail Worker.
	mux.HandleFunc("POST /otlp/tail/{app}", tel.HandleTail)
	// Their Secrets Store bindings read a secret's value now (with the
	// app's token, and only one the app binds).
	mux.HandleFunc("GET /runtime/secrets-store/{app}/{store}/{name}", func(w http.ResponseWriter, r *http.Request) {
		app, storeID, name := r.PathValue("app"), r.PathValue("store"), r.PathValue("name")
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if subtle.ConstantTimeCompare([]byte(token), []byte(tel.Token(app))) != 1 {
			http.Error(w, "bad token for "+app, http.StatusUnauthorized)
			return
		}
		var bound bool
		var sealed []byte
		st.View(func(s store.State) {
			if a := s.FindApp(app); a != nil {
				for _, b := range a.Bindings {
					bound = bound || (b["type"] == "secrets_store_secret" && b["store_id"] == storeID && b["secret_name"] == name)
				}
			}
			if sec := s.FindStoreSecret(storeID, name); sec != nil {
				sealed = sec.Value.Ciphertext
			}
		})
		switch {
		case !bound:
			http.Error(w, app+" doesn't bind the secret "+name+" of store "+storeID, http.StatusForbidden)
			return
		case sealed == nil:
			http.Error(w, "the secret "+name+" isn't in store "+storeID, http.StatusNotFound)
			return
		}
		v, err := cipher.Open(store.SecretStoreSealKey(storeID), name, sealed)
		if err != nil {
			http.Error(w, "the secret can't be read", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(v))
	})
	// Their ai bindings run on the AI gateway (with the app's token, for a
	// Worker that binds ai).
	mux.Handle("/runtime/ai/", deps.AI.Runtime(tel.Token))
	// ... and their pool's meter sink posts usage counts.
	mux.Handle("POST /otlp/usage/{pool}", usage.Ingest{
		Store: deps.Usage,
		Token: func(p string) string { return tel.Token(pool.UsageSubject(p)) },
		InPool: func(p, app string) bool {
			in := false
			st.View(func(s store.State) {
				a := s.FindApp(app)
				in = a != nil && a.Runtime == store.PoolRuntime && a.Pool == p
			})
			return in
		},
	})
	// ... and a celld app's wrapper posts its own (the pool: the app).
	mux.Handle("POST /otlp/usage-app/{pool}", usage.Ingest{
		Store: deps.Usage,
		Token: func(app string) string { return tel.Token(usageAppSubject(app)) },
		InPool: func(p, app string) bool {
			in := false
			st.View(func(s store.State) {
				a := s.FindApp(app)
				in = a != nil && p == app && a.Runtime != store.PoolRuntime
			})
			return in
		},
	})
	if reg != nil {
		// Caddy sends registry.<domain> here.
		mux.Handle("/v2/", reg)
		deps.Registry = reg
	}
	if relay != nil {
		// send_email bindings: each runtime posts with its own token.
		relay.Register(mux)
		deps.Email = relay
	}
	cloudflare.Register(mux, deps)
	homeflare.Register(mux, deps)
	// MCP server, at mcp.<domain> (and a public hostname if one is set).
	(&mcp.Server{Store: st, API: mux, Log: log, Now: time.Now, Version: version.Version}).Register(mux)
	if cfg.DashboardDir != "" {
		dash := dashboard(cfg.DashboardDir)
		mux.Handle("/", dash)
		if cfg.Domain != "" {
			// /mcp is also the Dashboard's MCP server page: on the
			// Dashboard's own host it's the page, not the endpoint.
			mux.Handle("dash."+cfg.Domain+"/mcp", dash)
		}
		log.Info("serving dashboard", "dir", cfg.DashboardDir)
	}

	// R2's S3 API answers on <account>.r2.<domain>; everything else is mux's.
	s3 := cloudflare.NewS3(deps, filepath.Join(cfg.DataDir, "s3-uploads"))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s3.Host(r.Host) {
			s3.ServeHTTP(w, r)
			return
		}
		if !hostAllows(cfg.Domain, deps.Edge, r) {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// Deploys bundle and upload code, so writes get a generous timeout.
		WriteTimeout: 10 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", cfg.Listen, "domain", cfg.Domain)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// newBuilds sets up git builds. Installed (the runtimes are systemd units, and
// the platform has the Podman socket), each build is a one-off container of
// the homeflare-builder image, removed once it's done; otherwise
// HOMEFLARE_BUILD_SCRIPT runs deploy/builder/build.sh directly.
// HOMEFLARE_BUILDS=off turns them off.
func newBuilds(cfg config.Config, st *store.Store, cipher *secrets.Cipher, systemd bool, log *slog.Logger) (*builds.Service, error) {
	mode := os.Getenv("HOMEFLARE_BUILDS")
	if mode == "" {
		switch {
		case os.Getenv("HOMEFLARE_BUILD_SCRIPT") != "":
			mode = "local"
		case systemd:
			mode = "podman"
		default:
			mode = "off"
		}
	}
	dur := func(key string, def time.Duration) (time.Duration, error) {
		v := os.Getenv(key)
		if v == "" {
			return def, nil
		}
		if v == "off" || v == "0" {
			return 0, nil
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", key, err)
		}
		return d, nil
	}
	poll, err := dur("HOMEFLARE_BUILD_POLL", 2*time.Minute)
	if err != nil {
		return nil, err
	}
	timeout, err := dur("HOMEFLARE_BUILD_TIMEOUT", 20*time.Minute)
	if err != nil || timeout <= 0 {
		return nil, fmt.Errorf("HOMEFLARE_BUILD_TIMEOUT: %v", err)
	}
	svc := &builds.Service{
		Store: st, Cipher: cipher, Log: log, Now: time.Now,
		PollEvery: poll, Timeout: timeout, Keep: 30,
		HTTP: &http.Client{Timeout: 30 * time.Second},
	}
	switch mode {
	case "off":
		log.Info("git builds are off")
		return nil, nil
	case "local":
		script := getenv("HOMEFLARE_BUILD_SCRIPT", "deploy/builder/build.sh")
		svc.Runner = builds.LocalRunner{Script: script}
		svc.Dir = getenv("HOMEFLARE_BUILDS_DIR", filepath.Join(cfg.DataDir, "git-builds"))
		_, port, _ := net.SplitHostPort(cfg.Listen)
		svc.APIURL = getenv("HOMEFLARE_BUILD_API_URL", "http://127.0.0.1:"+port+"/client/v4")
	case "podman", "systemd": // systemd: its name when builds were transient units
		dir := getenv("HOMEFLARE_BUILDS_DIR", "/builds")
		sock := getenv("HOMEFLARE_PODMAN_SOCKET", "/run/podman/podman.sock")
		if _, err := os.Stat(sock); err != nil {
			return nil, fmt.Errorf("git builds need the Podman socket (HOMEFLARE_PODMAN_SOCKET): %w", err)
		}
		memory, err := byteSize(os.Getenv("HOMEFLARE_BUILD_MEMORY"))
		if err != nil {
			return nil, fmt.Errorf("HOMEFLARE_BUILD_MEMORY: %w", err)
		}
		svc.Runner = builds.PodmanRunner{
			Podman: podman.New(sock), Image: getenv("HOMEFLARE_BUILDER_IMAGE", "localhost/homeflare-builder:latest"),
			Volume: "homeflare-builds", MountAt: dir, Cache: "homeflare-build-cache", Network: "homeflare",
			Memory: memory,
		}
		svc.Dir = dir
		svc.APIURL = getenv("HOMEFLARE_BUILD_API_URL", "http://homeflare:8787/client/v4")
	default:
		return nil, fmt.Errorf("HOMEFLARE_BUILDS=%q: use podman, local or off", mode)
	}
	if err := os.MkdirAll(svc.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("builds directory: %w", err)
	}
	log.Info("git builds", "runner", mode, "dir", svc.Dir, "poll", poll)
	return svc, nil
}

// newRegistry fronts homeflare-registry when Workers can run containers.
func newRegistry(cfg config.Config, st *store.Store) (*registry.Service, error) {
	if !cfg.Containers {
		return nil, nil
	}
	up, err := url.Parse(getenv("HOMEFLARE_REGISTRY_UPSTREAM", "http://homeflare-registry:5000"))
	if err != nil {
		return nil, fmt.Errorf("HOMEFLARE_REGISTRY_UPSTREAM: %w", err)
	}
	key := sha256.Sum256([]byte("homeflare-registry:" + cfg.SecretKey))
	return &registry.Service{
		Upstream: up, Host: getenv("HOMEFLARE_REGISTRY_HOST", "registry."+cfg.Domain),
		Key: key[:], Store: st, Now: time.Now,
	}, nil
}

// newEmailRelay sets up the send_email relay to Cloudflare Email Sending
// when HOMEFLARE_EMAIL=cloudflare.
func newEmailRelay(cfg config.Config, log *slog.Logger) (*email.Relay, error) {
	if cfg.Email != "cloudflare" {
		return nil, nil
	}
	account := cfg.EmailAccountID
	if account == "" && cfg.TunnelToken != "" {
		if t, err := cloudflared.FromToken(cfg.TunnelToken, ""); err == nil {
			account = t.AccountID
		}
	}
	if account == "" {
		return nil, fmt.Errorf("HOMEFLARE_EMAIL=cloudflare needs the sending account: set CF_ACCOUNT_ID (or TUNNEL_TOKEN)")
	}
	if cfg.EmailAPIToken == "" {
		return nil, fmt.Errorf("HOMEFLARE_EMAIL=cloudflare needs CF_EMAIL_API_TOKEN (or CF_API_TOKEN) with Email Sending Write")
	}
	key := sha256.Sum256([]byte("homeflare-email:" + cfg.SecretKey))
	log.Info("send_email bindings relay to Cloudflare Email Sending", "account", account)
	return &email.Relay{
		AccountID: account, APIToken: cfg.EmailAPIToken, API: cfg.CloudflareAPI,
		Key: key[:], URL: cfg.PlatformURL, Log: log,
	}, nil
}

// byteSize reads a size as Podman's --memory takes it: a number of bytes, or
// with b, k, m or g (4g). Empty is 0, no limit.
func byteSize(v string) (int64, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return 0, nil
	}
	mult := int64(1)
	switch v[len(v)-1] {
	case 'k':
		mult = 1 << 10
	case 'm':
		mult = 1 << 20
	case 'g':
		mult = 1 << 30
	}
	if mult > 1 || v[len(v)-1] == 'b' {
		v = v[:len(v)-1]
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a size like 4g", v)
	}
	return n * mult, nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// runtimeDropIn is the app runtime's own Quadlet settings: its fleet bucket
// (the template's Exec reads HOMEFLARE_APP_BUCKET), and telemetry: celld
// sends its traces and console output to the platform, flushing every second
// so logs and `wrangler tail` are close to live.
func runtimeDropIn(cfg config.Config, tel *telemetry.Service, relay *email.Relay, app string) string {
	out := "[Service]\nEnvironment=HOMEFLARE_APP_BUCKET=" + cfg.AppBucket(app) + "\n"
	var container string
	if cfg.Containers {
		// The container engine celld starts the Worker's containers on.
		// SELinux would otherwise block the socket.
		container += "Volume=" + cfg.ContainersSocket + ":/run/homeflare-containers.sock\n" +
			"Environment=DOCKER_HOST=unix:///run/homeflare-containers.sock\n" +
			"SecurityLabelDisable=true\n"
		// celld's fence (nftables rules on its container bridges) runs in a
		// container of its own; under rootless Podman the bridges live in
		// the rootless network namespace, so the fence joins that one.
		if ns := cfg.ContainersFenceNetns; ns != "" && ns != "host" {
			// The runtime reaches its containers' ports across Podman's
			// network isolation; the fence marks its own connections.
			container += "Environment=CELLD_FENCE_NETNS=" + ns + "\n" +
				"Environment=CELLD_FENCE_NODE=homeflare-runtime-" + app + "\n"
		}
		// Privileged classes run on another user's Podman, fenced in that
		// user's rootless-netns; celld refuses them without it.
		if cfg.PrivilegedContainersSocket != "" {
			container += "Volume=" + cfg.PrivilegedContainersSocket + ":/run/homeflare-privileged.sock\n" +
				"Environment=CELLD_PRIVILEGED_CONTAINER_HOST=unix:///run/homeflare-privileged.sock\n" +
				"Environment=CELLD_PRIVILEGED_FENCE_NETNS=" + cfg.PrivilegedContainersFenceNetns + "\n"
		}
		// A Worker's internal hostnames resolve to the edge's LAN address,
		// which the fence refuses; send containers' HTTPS there to Caddy's
		// Workers-only listener, found by the pod's name on the homeflare
		// network (celld resolves it each time it starts a container).
		if ip := net.ParseIP(cfg.EdgeIP); cfg.ContainersEdge && ip != nil && ip.To4() != nil {
			edge := fmt.Sprintf("homeflare:%d", caddy.ContainerEdgePort)
			container += "Environment=CELLD_FENCE_DNAT=" + ip.String() + ":443=" + edge + "\n" +
				"Environment=CELLD_FENCE_ALLOW=" + edge + "\n"
		}
	}
	if relay != nil {
		env := relay.Env(app)
		container += "Environment=CELLD_EMAIL_URL=" + env["CELLD_EMAIL_URL"] + "\n" +
			"Environment=CELLD_EMAIL_TOKEN=" + env["CELLD_EMAIL_TOKEN"] + "\n"
	}
	if cfg.TelemetryURL == "off" {
		if container != "" {
			out += "\n[Container]\n" + container
		}
		return out
	}
	return out + "\n[Container]\n" + container +
		"Environment=CELLD_OTEL=" + cfg.TelemetryURL + "\n" +
		"Environment=CELLD_OTEL_FLUSH_MS=1000\n" +
		"Environment=OTEL_SERVICE_NAME=" + app + "\n" +
		"Environment=\"OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer " + tel.Token(app) + "\"\n"
}

// newPools is the workerd pool runtime.
func newPools(cfg config.Config, st *store.Store, tel *telemetry.Service, pm *podman.Client, relay *email.Relay) *pool.Runtime {
	pr := &pool.Runtime{
		Root:    filepath.Join(cfg.DataDir, "pools"),
		Volume:  getenv("HOMEFLARE_DATA_VOLUME", "homeflare-platform"),
		Subdir:  "pools",
		Image:   getenv("HOMEFLARE_RUNTIME_IMAGE", "localhost/homeflare-runtime:latest"),
		Workerd: getenv("HOMEFLARE_WORKERD", "/usr/local/bin/workerd"),
		Esbuild: getenv("HOMEFLARE_ESBUILD", "/usr/local/bin/esbuild"),
		S3:      s3.FromEnv(),
		// Instances reach rustfs as the homeflare pod, which joins their network.
		Endpoint: getenv("HOMEFLARE_POOL_S3_ENDPOINT", "http://homeflare:9000"),
		PoolOf: func(app string) string {
			name := ""
			st.View(func(s store.State) {
				if a := s.FindApp(app); a != nil && a.Runtime == store.PoolRuntime {
					name = a.Pool
				}
			})
			return name
		},
		CelldIDs: func(app string) bool {
			keep := false
			st.View(func(s store.State) {
				if a := s.FindApp(app); a != nil {
					keep = a.CelldIDs
				}
			})
			return keep
		},
		Lookup: func(name string) (pool.Info, bool) {
			var info pool.Info
			found := false
			st.View(func(s store.State) {
				p := s.FindPool(name)
				if p == nil {
					return
				}
				found, info.Pool = true, *p
				for _, a := range s.PoolApps(p.Name) {
					if a.Runtime == store.PoolRuntime && !a.Stopped {
						info.Apps = append(info.Apps, a.Name)
					}
				}
				for _, n := range s.KV {
					if n.Pool == p.Name {
						info.KV = append(info.KV, n.ID)
					}
				}
				for _, b := range s.R2 {
					if b.Pool == p.Name {
						info.R2 = append(info.R2, b.Name)
					}
				}
			})
			return info, found
		},
		Hosts: func() []string {
			var out []string
			st.View(func(s store.State) {
				for _, h := range s.Hostnames {
					out = append(out, h.Name)
				}
			})
			return out
		},
	}
	if cfg.TelemetryURL != "off" {
		pr.Telemetry = strings.TrimSuffix(cfg.TelemetryURL, "/") + "/tail"
		pr.Usage = strings.TrimSuffix(cfg.TelemetryURL, "/") + "/usage"
		pr.Token = tel.Token
	}
	if relay != nil {
		pr.Email = relay.Env
	}
	pr.Media = os.Getenv("CELLD_MEDIA_URL")
	pr.Browser = os.Getenv("HOMEFLARE_BROWSER_URL")
	pr.Schedules = func(app string) (out map[string][]string) {
		st.View(func(s store.State) { out = s.WorkflowSchedules(app) })
		return out
	}
	if dir := os.Getenv("HOMEFLARE_QUADLET_DIR"); dir != "" {
		units := pool.SystemdUnits{QuadletDir: dir}
		if pm != nil {
			units.RemoveVolume = pm.RemoveVolume
			units.JoinNetwork = func(ctx context.Context, network string) error {
				_, err := joinRuntimeNetwork(ctx, pm, network)
				return err
			}
			units.LeaveNetwork = func(ctx context.Context, network string) error {
				return leaveRuntimeNetwork(ctx, pm, network)
			}
		}
		pr.Units = units
	}
	return pr
}

// appForHost finds the app a request's Host belongs to: <app>.<domain>, or a
// custom domain.
// appForHost names whose events a request is: a custom domain's Worker, a
// Service ("@<hostname>"), or the Worker whose default domain it is.
func appForHost(st *store.Store, domain, host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	app, found := "", false
	st.View(func(s store.State) {
		if h := s.FindHostname(host); h != nil {
			found, app = true, h.App
			if h.IsService() {
				app = telemetry.ServicePrefix + h.Name
			}
		}
	})
	if found {
		return app
	}
	if name, ok := strings.CutSuffix(host, "."+domain); ok && !strings.Contains(name, ".") {
		return name
	}
	return ""
}

// newEdge sets up custom domains when HOMEFLARE_EDGE_DIR is set. DNS records
// need CF_API_TOKEN; public hostnames also need TUNNEL_TOKEN.
func newEdge(cfg config.Config, st *store.Store, systemd bool, log *slog.Logger) (*edge.Service, error) {
	if cfg.EdgeDir == "" {
		log.Warn("HOMEFLARE_EDGE_DIR not set: custom domains are off")
		return nil, nil
	}
	px := &caddy.Caddy{Dir: cfg.EdgeDir}
	if systemd {
		px.Reloader = caddy.SystemdReloader{}
	}
	svc := &edge.Service{
		Store: st, Proxy: px, Domain: cfg.Domain, EdgeIP: cfg.EdgeIP, Log: log, Now: time.Now,
	}
	// Caddy shares the pod's network, so it reaches the platform on localhost.
	if _, port, err := net.SplitHostPort(cfg.Listen); err == nil {
		svc.Platform = "localhost:" + port
	}
	if cfg.CFAPIToken != "" {
		svc.DNS = &dnscf.Client{Token: cfg.CFAPIToken, BaseURL: cfg.CloudflareAPI}
	}
	if cfg.TunnelToken != "" {
		if cfg.CFAPIToken == "" {
			log.Warn("TUNNEL_TOKEN is set without CF_API_TOKEN: public hostnames need the API token to manage the tunnel's routes")
		} else {
			t, err := cloudflared.FromToken(cfg.TunnelToken, cfg.CFAPIToken)
			if err != nil {
				return nil, err
			}
			t.BaseURL = cfg.CloudflareAPI
			svc.Ingress = t
		}
	}
	log.Info("custom domains on", "dir", cfg.EdgeDir, "dns", svc.DNS != nil, "tunnel", svc.Ingress != nil)
	return svc, nil
}

// bootstrap creates the account on first start and, until the first user
// exists, a one-time setup token printed to the log.
func bootstrap(st *store.Store, cfg config.Config, log *slog.Logger) error {
	var setupSecret string
	err := st.Update(func(s *store.State) error {
		if s.Account.ID == "" {
			s.Account = store.Account{ID: auth.NewID(), Name: cfg.AccountName, CreatedOn: time.Now()}
		}
		if len(s.Users) == 0 {
			setupSecret = auth.NewSecret()
			s.SetupHash = auth.Hash(setupSecret)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if setupSecret != "" {
		log.Info("Homeflare isn't set up yet. Create the first user with this one-time setup token " +
			"(POST /homeflare/v1/setup). A new token is printed on every start until setup is done.")
		log.Info("setup token", "token", setupSecret)
	}
	return nil
}

// dashboard serves the built single-page app: real files as-is, and
// index.html for any other path so client-side routes work on reload.
func dashboard(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := filepath.Clean("/" + r.URL.Path)
		if fi, err := os.Stat(filepath.Join(dir, clean)); err != nil || fi.IsDir() {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(dir, "index.html"))
			return
		}
		if strings.HasPrefix(clean, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n < 65536 {
		return n
	}
	return def
}

// pruneExpired removes expired sessions and leftover build tokens from the
// state file, at start and then hourly, so they don't pile up.
func pruneExpired(ctx context.Context, st *store.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		due := false
		now := time.Now()
		st.View(func(s store.State) { // a copy: counting changes nothing
			sessions, tokens := s.PruneExpired(now)
			due = sessions+tokens > 0
		})
		if due {
			var sessions, tokens int
			err := st.Update(func(s *store.State) error {
				sessions, tokens = s.PruneExpired(now)
				return nil
			})
			if err != nil {
				log.Warn("prune expired sessions and build tokens", "err", err)
			} else {
				log.Info("pruned expired state", "sessions", sessions, "build_tokens", tokens)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// The containers joined to each runtime's own network, by the name the
// runtime reaches them at: the homeflare pod (platform, Caddy, RustFS) and
// the optional media and browser services.
const (
	homeflarePod   = "homeflare"
	mediaContainer = "homeflare-media"
)

// optionalServices are services that run only when they're turned on
// (HOMEFLARE_MEDIA, HOMEFLARE_BROWSER).
var optionalServices = []string{mediaContainer, "homeflare-browser"}

// joinRuntimeNetwork connects the homeflare pod and the media worker (if
// it runs) to a runtime's network, and reports whether it connected any.
func joinRuntimeNetwork(ctx context.Context, pm *podman.Client, network string) (bool, error) {
	runtimeNetworks.Lock()
	defer runtimeNetworks.Unlock()
	infra, err := pm.PodInfra(ctx, homeflarePod)
	if err != nil {
		return false, err
	}
	joined, err := pm.Join(ctx, network, infra, homeflarePod)
	if err != nil {
		return false, err
	}
	// A service that isn't on has no container, which isn't an error.
	for _, c := range optionalServices {
		if ok, err := pm.Join(ctx, network, c, c); err == nil {
			joined = joined || ok
		} else if !strings.Contains(err.Error(), "no such container") && !strings.Contains(err.Error(), "404") {
			return joined, err
		}
	}
	return joined, nil
}

// runtimeNetworks serializes joining and leaving runtime networks: the
// rejoin loop joining between a leave and the network's removal makes
// Podman refuse the removal ("network is being used").
var runtimeNetworks sync.Mutex

// leaveRuntimeNetwork disconnects them from a removed runtime's network and
// removes it.
func leaveRuntimeNetwork(ctx context.Context, pm *podman.Client, network string) error {
	runtimeNetworks.Lock()
	defer runtimeNetworks.Unlock()
	if infra, err := pm.PodInfra(ctx, homeflarePod); err == nil {
		_ = pm.Leave(ctx, network, infra)
	}
	for _, c := range optionalServices {
		_ = pm.Leave(ctx, network, c)
	}
	if err := pm.RemoveNetwork(ctx, network); err != nil && !strings.Contains(err.Error(), "404") {
		return err
	}
	return nil
}

// rejoinRuntimeNetworks keeps the pod and the media worker on every
// runtime's network: Quadlet recreates them on a restart, which drops
// networks joined after they started.
func rejoinRuntimeNetworks(ctx context.Context, pm *podman.Client, log *slog.Logger) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		// The runtimes' networks and the pools' (homeflare-rt-*, homeflare-pool-*).
		var nets []string
		for _, prefix := range []string{celld.Network(""), pool.Network("")} {
			if found, err := pm.Networks(ctx, prefix); err == nil {
				nets = append(nets, found...)
			}
		}
		for _, n := range nets {
			if joined, err := joinRuntimeNetwork(ctx, pm, n); err != nil {
				log.Warn("join runtime network", "network", n, "err", err)
			} else if joined {
				log.Info("joined runtime network", "network", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// poolContainers is the workerd pools' container engine settings
// (HOMEFLARE_CONTAINERS=on): the pool engine relays each instance's workerd
// to the host Podman that celld uses too, fences with this image's nft, and
// admits containers against the machine's container memory budget
// (CELLD_CONTAINER_MEMORY_MB, as celld; unset, 80% of the machine's memory).
func poolContainers(cfg config.Config, reg *registry.Service, pm *podman.Client, log *slog.Logger) *pool.Containers {
	budget := 0
	if v := os.Getenv("CELLD_CONTAINER_MEMORY_MB"); v != "" {
		budget, _ = strconv.Atoi(v)
	} else if pm != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if h, err := pm.Host(ctx); err == nil && h.MemTotal > 0 {
			budget = int(h.MemTotal / (1 << 20) * 8 / 10)
		}
	}
	cred := reg.Credentials(false, 365*24*time.Hour)
	auth, _ := json.Marshal(map[string]string{"username": cred.Username, "password": cred.Password, "serveraddress": reg.Host})
	var privileged []string
	for _, c := range strings.Split(os.Getenv("CELLD_PRIVILEGED_CONTAINER_CLASSES"), ",") {
		if c = strings.TrimSpace(c); c != "" {
			privileged = append(privileged, c)
		}
	}
	// As celld's fence does: a Worker's internal hostname resolves to the
	// edge's LAN address, which the fence refuses; HTTPS there goes to
	// Caddy's Workers-only listener instead.
	edge := ""
	if ip := net.ParseIP(cfg.EdgeIP); cfg.ContainersEdge && ip != nil && ip.To4() != nil {
		edge = fmt.Sprintf("%s:443=homeflare:%d", ip, caddy.ContainerEdgePort)
	}
	log.Info("workerd pools run containers", "budget_mb", budget, "nested_engine_classes", privileged, "edge", edge)
	return &pool.Containers{
		Socket: cfg.ContainersSocket, EngineBin: getenv("HOMEFLARE_POOL_ENGINE", "/usr/local/bin/homeflare-pool-engine"),
		FenceImage:    getenv("HOMEFLARE_FENCE_IMAGE", "localhost/homeflare-platform:latest"),
		RootlessNetns: cfg.ContainersFenceNetns,
		Sidecar:       getenv("HOMEFLARE_CONTAINER_SIDECAR", "docker.io/cloudflare/proxy-everything:main"),
		Registry:      reg.Host, RegistryAuth: base64.URLEncoding.EncodeToString(auth),
		MemoryBudgetMB: budget, Privileged: privileged, EdgeDNAT: edge,
	}
}

// usageAppSubject is what a celld app's usage token is made from.
func usageAppSubject(app string) string { return "usage-app:" + app }

// hostAllows keeps each of the platform's hostnames to its own job, as
// Caddy does in front of it: api.<domain> answers only the API,
// the API's public hostname the API except password sign-in,
// mcp.<domain> (and the MCP server's public hostname) only the MCP endpoint
// and its sign-in, registry.<domain> only the registry, and dash.<domain>
// the Dashboard and the API it calls (same origin, so its session cookie
// stays on dash and never reaches Workers' *.<domain> hosts). Other hosts
// (the runtimes and containers calling the platform directly, the public
// webhook hostname, which Caddy limits) are as before.
func hostAllows(domain string, e *edge.Service, r *http.Request) bool {
	if domain == "" {
		return true
	}
	host, _, _ := strings.Cut(strings.ToLower(r.Host), ":")
	p := r.URL.Path
	api := p == "/client/v4" || strings.HasPrefix(p, "/client/v4/") || strings.HasPrefix(p, "/homeflare/v1/") || p == "/healthz"
	mcp := p == "/mcp" || strings.HasPrefix(p, "/oauth/") || strings.HasPrefix(p, "/.well-known/oauth-")
	registry := p == "/v2" || strings.HasPrefix(p, "/v2/")
	publicMCP, publicAPI := false, false
	if e != nil {
		if m := e.MCP(); m.Enabled && strings.EqualFold(m.Host.Name, host) {
			publicMCP = true
		}
		if a := e.API(); a.Enabled && strings.EqualFold(a.Host.Name, host) {
			publicAPI = true
		}
	}
	switch {
	case host == "api."+domain:
		return api
	case publicAPI:
		// API tokens only: no password sign-in from the internet.
		return api && p != "/homeflare/v1/login"
	case host == "mcp."+domain || publicMCP:
		return mcp
	case host == "registry."+domain:
		return registry || p == "/healthz"
	case host == "dash."+domain:
		return (p == "/mcp" || !mcp) && !registry
	}
	return true
}
