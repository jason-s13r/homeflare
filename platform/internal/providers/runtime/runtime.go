// Package runtime defines what the platform needs from a Workers runtime.
// celld is the first implementation (runtime/celld).
package runtime

import (
	"context"

	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// DeployRequest is one deployment of an app.
type DeployRequest struct {
	App        string            // app name; also the fleet prefix and hostname label
	ProjectDir string            // checked-out/uploaded Wrangler project
	Env        string            // optional Wrangler environment
	Secrets    map[string]string // merged into the Worker's environment
	VersionID  string            // Homeflare's deployment ID, exposed to version_metadata
	Crons      *[]string         // replaces the config's cron triggers when set
	Vars       map[string]any    // set on the app (Dashboard/API); override the config's vars
}

// DeployResult describes a successful deployment.
type DeployResult struct {
	RuntimeVersion string           // the runtime's own version ID
	Routes         []wrangler.Route // routes/custom domains the edge should apply
	Warnings       []string         // config keys ignored, etc.
}

// AppStatus is the runtime state of one app on this node.
type AppStatus struct {
	App    string `json:"app"`
	Active bool   `json:"active"`
	State  string `json:"state"` // e.g. "active", "inactive", "failed"
}

// Runtime deploys apps and keeps their runtime processes running.
type Runtime interface {
	Deploy(ctx context.Context, req DeployRequest) (DeployResult, error)
	// Ensure makes sure the app's runtime is installed and running on this node.
	Ensure(ctx context.Context, app string) error
	Status(ctx context.Context, app string) (AppStatus, error)
	// D1Execute runs SQL against a D1 database the deployed project (req)
	// declares, and returns the result rows of every statement in order.
	D1Execute(ctx context.Context, req DeployRequest, database, sql string) ([]map[string]any, error)
}
