// Command homeflare-platform is Homeflare's control plane: the
// Cloudflare-compatible API plus Homeflare's own routes.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/api/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/api/homeflare"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/celld"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("homeflare-platform", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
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

	var units celld.Units
	if dir := os.Getenv("HOMEFLARE_QUADLET_DIR"); dir != "" {
		units = celld.SystemdUnits{QuadletDir: dir}
	} else {
		log.Warn("HOMEFLARE_QUADLET_DIR not set: deploys won't start runtimes")
	}
	deps := &api.Deps{
		Config: cfg,
		Store:  st,
		Log:    log,
		Now:    time.Now,
		Runtime: &celld.Runtime{
			Bin:       cfg.CelldBin,
			BucketFor: cfg.AppBucket,
			Units:     units,
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	cloudflare.Register(mux, deps)
	homeflare.Register(mux, deps)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		// Deploys bundle and upload code, so writes get a generous timeout.
		WriteTimeout: 10 * time.Minute,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
