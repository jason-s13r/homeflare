// Package config loads the platform's settings from the environment
// (the same homeflare.env the rest of the stack uses).
package config

import (
	"fmt"
	"os"
	"strings"
)

type Config struct {
	// Listen is the platform API's listen address.
	Listen string
	// DataDir holds the platform's state file.
	DataDir string
	// Domain is the default Worker domain: apps are served at <app>.<Domain>.
	Domain string
	// Bucket is the fleet bucket base, e.g. s3://homeflare-fleet. Each app's
	// fleet lives under <Bucket>/apps/<app>.
	Bucket string
	// CelldBin is the celld executable used for deploys and operator commands.
	CelldBin string
	// AccountName is shown by /accounts.
	AccountName string
	// SecretKey encrypts Worker secrets at rest (32 bytes, base64).
	SecretKey string
	// DashboardDir holds the built Dashboard, served for non-API paths.
	DashboardDir string
}

func Load() (Config, error) {
	c := Config{
		Listen:       getenv("HOMEFLARE_LISTEN", "0.0.0.0:8787"),
		DataDir:      getenv("HOMEFLARE_DATA_DIR", "/var/lib/homeflare"),
		Domain:       os.Getenv("HOMEFLARE_DOMAIN"),
		Bucket:       strings.TrimRight(os.Getenv("HOMEFLARE_BUCKET"), "/"),
		CelldBin:     getenv("HOMEFLARE_CELLD", "celld"),
		AccountName:  getenv("HOMEFLARE_ACCOUNT_NAME", "Homeflare"),
		SecretKey:    os.Getenv("HOMEFLARE_SECRET_KEY"),
		DashboardDir: os.Getenv("HOMEFLARE_DASHBOARD_DIR"),
	}
	if c.Domain == "" {
		return c, fmt.Errorf("HOMEFLARE_DOMAIN is required")
	}
	if c.Bucket == "" {
		return c, fmt.Errorf("HOMEFLARE_BUCKET is required")
	}
	if c.SecretKey == "" {
		return c, fmt.Errorf("HOMEFLARE_SECRET_KEY is required (32 random bytes, base64; install.sh generates one)")
	}
	return c, nil
}

// AppBucket is the fleet location for one app.
func (c Config) AppBucket(app string) string {
	return c.Bucket + "/apps/" + app
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
