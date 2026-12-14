// Package store keeps the platform's state.
//
// v1 is a single JSON file written atomically, which is plenty for one
// installation with a handful of users, tokens and apps. The State type is the
// boundary: a SQLite-backed store can replace this without touching callers.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type State struct {
	Account   Account       `json:"account"`
	Users     []User        `json:"users"`
	Tokens    []Token       `json:"tokens"`
	Apps      []App         `json:"apps"`
	Hostnames []Hostname    `json:"hostnames,omitempty"`
	D1        []D1Database  `json:"d1_databases,omitempty"`
	R2        []R2Bucket    `json:"r2_buckets,omitempty"`
	KV        []KVNamespace `json:"kv_namespaces,omitempty"`
	Queues    []Queue       `json:"queues,omitempty"`
	Workflows []Workflow    `json:"workflows,omitempty"`
	// ContainerApps are Wrangler's container applications: an image for a
	// Durable Object class of a Worker.
	ContainerApps []ContainerApp `json:"container_apps,omitempty"`
	// SecretStores and StoreSecrets are the Secrets Store: account-wide
	// secrets that Workers bind by store and name.
	SecretStores []SecretStore `json:"secret_stores,omitempty"`
	StoreSecrets []StoreSecret `json:"store_secrets,omitempty"`
	Sessions     []Session     `json:"sessions,omitempty"`
	SetupHash    string        `json:"setup_hash,omitempty"`
	// Builds are git builds, newest last, the latest few per app.
	Builds []Build `json:"builds,omitempty"`
	// GitAccounts are connected GitHub, Forgejo/Gitea and GitLab accounts.
	GitAccounts []GitAccount `json:"git_accounts,omitempty"`
	// Rules are redirects and path routes, in front of hostnames.
	Rules []Rule `json:"rules,omitempty"`
	// Webhooks is the public hostname for git webhooks, if one is set.
	Webhooks *WebhookEndpoint `json:"webhooks,omitempty"`
	// MCP is the public hostname for the MCP server, if one is set (it's
	// always at mcp.<domain> on the LAN).
	MCP *WebhookEndpoint `json:"mcp,omitempty"`
	// API is the API's public hostname: through the tunnel, it passes only
	// /client/v4 and /homeflare/v1, for API tokens.
	API *WebhookEndpoint `json:"api,omitempty"`
	// S3Host is the DNS record for R2's S3 API, *.r2.<domain> (internal).
	S3Host *Hostname `json:"s3_host,omitempty"`
	// OAuthClients and OAuthGrants are MCP clients (such as Claude) that
	// registered themselves, and the sign-ins they hold.
	OAuthClients []OAuthClient `json:"oauth_clients,omitempty"`
	OAuthGrants  []OAuthGrant  `json:"oauth_grants,omitempty"`
	// DNS is the local resolver's settings and extra records.
	DNS *DNSSettings `json:"dns,omitempty"`
	// AI is the AI gateway: the model providers Workers' ai bindings reach.
	AI *AISettings `json:"ai,omitempty"`
	// AppMetrics are the Prometheus endpoints scraped for processes, by
	// process key (container:<name>, unit:<name>).
	AppMetrics map[string]string `json:"app_metrics,omitempty"`
	// Pools are groups of Workers that share a runtime, its storage (D1, KV,
	// R2) and its isolation: what the Cloudflare API calls an account.
	Pools []Pool `json:"pools,omitempty"`
	// Views are saved Logs filters and custom charts, each a user's own.
	Views []SavedView `json:"views,omitempty"`
}

// SavedView is a named Logs filter or chart: the page it's on and the query
// string that sets it up.
type SavedView struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Kind      string    `json:"kind"` // filter | chart
	Page      string    `json:"page"` // where it shows: logs, home, worker:<name>, service:<host>
	Name      string    `json:"name"`
	Query     string    `json:"query"`
	CreatedOn time.Time `json:"created_on"`
}

// Pool is a group of Workers on one runtime: on workerd, one cluster (its
// own bucket, cluster key, network and instances) serving every Worker in
// it. The Cloudflare API names it as an account (ID is its account_id).
type Pool struct {
	ID        string    `json:"id"`   // 32 hex characters, as a Cloudflare account id
	Name      string    `json:"name"` // DNS-label: the bucket, network and units are named after it
	Runtime   string    `json:"runtime"`
	Instances int       `json:"instances,omitempty"` // workerd instances; 0 means 1
	CreatedOn time.Time `json:"created_on"`
	// Bucket is the pool's own bucket; AccessKey is a key limited to it
	// (its secret is in the platform's data directory, not here).
	Bucket    string `json:"bucket,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	// Limits are the pool's caps per instance (container cgroups).
	MemoryMB  int `json:"memory_mb,omitempty"`
	CPUWeight int `json:"cpu_weight,omitempty"`
	// Generation is bumped by every change the instances must restart for
	// (a deploy, a new route); Served is the one they last restarted on.
	Generation int `json:"generation,omitempty"`
	Served     int `json:"served,omitempty"`
}

// InstanceCount is how many workerd instances the pool runs.
func (p Pool) InstanceCount() int {
	if p.Instances < 1 {
		return 1
	}
	return p.Instances
}

// PoolRuntime is the runtime name of apps in a pool.
const PoolRuntime = "pool"

// FindPool finds a pool by name or id.
func (st *State) FindPool(nameOrID string) *Pool {
	for i := range st.Pools {
		if st.Pools[i].Name == nameOrID || st.Pools[i].ID == nameOrID {
			return &st.Pools[i]
		}
	}
	return nil
}

// PoolApps are the apps in the pool, in name order.
func (st *State) PoolApps(pool string) []App {
	var out []App
	for _, a := range st.Apps {
		if a.Pool == pool && !a.Archived {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DNSSettings configure the CoreDNS resolver Homeflare runs for the LAN and
// the tailnet.
type DNSSettings struct {
	Upstreams  []string    `json:"upstreams,omitempty"` // default 1.1.1.1 and 1.0.0.1
	LogQueries bool        `json:"log_queries,omitempty"`
	Zones      []DNSZone   `json:"zones,omitempty"` // besides Homeflare's own domain
	Records    []DNSRecord `json:"records,omitempty"`
}

// AISettings are the AI gateway's providers and model names.
type AISettings struct {
	Providers []AIProvider `json:"providers,omitempty"`
	// Models name models for Workers: env.AI.run(name) runs the provider's
	// model. Names nothing matches go to Default, as DefaultModel if set.
	Models       []AIModel `json:"models,omitempty"`
	Default      string    `json:"default,omitempty"`
	DefaultModel string    `json:"default_model,omitempty"`
}

// AIProvider is a model provider the gateway calls. Its ID also prefixes
// model names: env.AI.run("<id>/<model>").
type AIProvider struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // openai (any compatible API), ollama, anthropic, cloudflare
	BaseURL   string    `json:"base_url,omitempty"`
	AccountID string    `json:"account_id,omitempty"` // cloudflare
	Key       *Secret   `json:"key,omitempty"`        // sealed with AIKeySealApp
	CreatedOn time.Time `json:"created_on"`
}

// AIKeySealApp is the name provider keys are sealed under (with the
// provider's ID).
const AIKeySealApp = "ai-provider"

// AIModel is a model name Workers use, run as the provider's Model.
type AIModel struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Task is text-generation (empty), text-embeddings, text-to-image or
	// speech-recognition.
	Task string `json:"task,omitempty"`
}

// FindAIProvider finds the provider id, or nil.
func (a *AISettings) FindAIProvider(id string) *AIProvider {
	if a == nil {
		return nil
	}
	for i := range a.Providers {
		if a.Providers[i].ID == id {
			return &a.Providers[i]
		}
	}
	return nil
}

// DNSZone is a domain the resolver answers for. Names in it without a
// record are looked up publicly, unless Local: then they don't exist.
type DNSZone struct {
	Name      string    `json:"name"`
	Local     bool      `json:"local,omitempty"`
	Comment   string    `json:"comment,omitempty"`
	CreatedOn time.Time `json:"created_on"`
}

// DNSRecord is an extra answer the resolver gives. Value "@" means
// Homeflare's own address on the network the query came in on.
type DNSRecord struct {
	ID        string    `json:"id"`
	Zone      string    `json:"zone"`
	Name      string    `json:"name"` // a name in Zone, or *.name for everything under it
	Type      string    `json:"type"` // A | AAAA | TXT
	Value     string    `json:"value"`
	TTL       int       `json:"ttl,omitempty"`     // seconds, default 60
	Network   string    `json:"network,omitempty"` // "" (all) | lan | tailnet
	Comment   string    `json:"comment,omitempty"`
	CreatedOn time.Time `json:"created_on"`
}

// WebhookEndpoint is a public hostname, through the tunnel, that passes
// only some of the platform's requests: git webhooks, or the MCP server.
// Host.App is empty.
type WebhookEndpoint struct {
	Enabled bool     `json:"enabled"`
	Host    Hostname `json:"host"`
}

// OAuthClient is an MCP client registered by OAuth dynamic client
// registration (a public client: PKCE, no secret).
type OAuthClient struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RedirectURIs []string  `json:"redirect_uris"`
	CreatedOn    time.Time `json:"created_on"`
}

// OAuthGrant is a sign-in a client holds: its refresh token (hashed) and
// the API token it was last given. Deleting that token ends the grant.
type OAuthGrant struct {
	ID       string `json:"id"`
	Hash     string `json:"hash"`
	ClientID string `json:"client_id"`
	UserID   string `json:"user_id"`
	TokenID  string `json:"token_id"`
	Scope    string `json:"scope"`
	// Policies are what the sign-in allowed, given to each token it issues
	// (none: from Scope, as sign-ins before they could be chosen).
	Policies  []Policy  `json:"policies,omitempty"`
	CreatedOn time.Time `json:"created_on"`
	ExpiresOn time.Time `json:"expires_on"`
}

// GitConfig connects an app to a git repository (Settings → Build in
// Cloudflare's dashboard).
type GitConfig struct {
	Repo          string `json:"repo"`   // https clone URL
	Branch        string `json:"branch"` // production branch
	RootDir       string `json:"root_dir,omitempty"`
	BuildCommand  string `json:"build_command,omitempty"`
	DeployCommand string `json:"deploy_command,omitempty"` // default "npx wrangler deploy"
	// OutputDir, relative to RootDir, is deployed as a static-assets Worker
	// (no Wrangler config needed) when there's no DeployCommand.
	OutputDir string            `json:"output_dir,omitempty"`
	Vars      map[string]string `json:"vars,omitempty"` // build variables
	Poll      bool              `json:"poll"`           // check the branch every few minutes
	// Token is "user:token" or a bare token for private repos (sealed).
	Token *Secret `json:"token,omitempty"`
	// AccountID is the git account the repository was picked from; its
	// token is used when Token isn't set.
	AccountID string `json:"account_id,omitempty"`
	// Webhook is the push webhook Homeflare created on the git host through
	// the account, and the URL it sends to.
	WebhookID  string `json:"webhook_id,omitempty"`
	WebhookURL string `json:"webhook_url,omitempty"`
	// WebhookSecret signs push webhooks (sealed).
	WebhookSecret Secret `json:"webhook_secret"`
	// UserID is the user whose deploy tokens builds get.
	UserID     string    `json:"user_id"`
	ModifiedOn time.Time `json:"modified_on"`
}

// GitAccount is a git host account Homeflare lists repositories from and
// clones with.
type GitAccount struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"` // github | forgejo | gitlab
	BaseURL   string    `json:"base_url"` // https://github.com, https://git.example.com
	Login     string    `json:"login"`    // the token's user
	Token     Secret    `json:"token"`    // sealed
	CreatedOn time.Time `json:"created_on"`
}

// Build is one git build: clone, install, build command, deploy command.
type Build struct {
	ID         string     `json:"id"`
	App        string     `json:"app"`
	Trigger    string     `json:"trigger"` // push | poll | manual
	Branch     string     `json:"branch"`
	Commit     string     `json:"commit,omitempty"`
	Author     string     `json:"author,omitempty"`
	Message    string     `json:"message,omitempty"`
	Status     string     `json:"status"` // queued | running | success | failure | canceled
	CreatedOn  time.Time  `json:"created_on"`
	StartedOn  *time.Time `json:"started_on,omitempty"`
	FinishedOn *time.Time `json:"finished_on,omitempty"`
	Deployment string     `json:"deployment,omitempty"`
	Error      string     `json:"error,omitempty"`
	TokenID    string     `json:"token_id,omitempty"` // the deploy token, deleted when the build ends
}

// GitRef ties a deployment to the git build that made it.
type GitRef struct {
	Build   string `json:"build"`
	Branch  string `json:"branch"`
	Commit  string `json:"commit"`
	Message string `json:"message,omitempty"`
}

type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedOn time.Time `json:"created_on"`
}

type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	Email        string    `json:"email,omitempty"`
	PasswordHash string    `json:"password_hash,omitempty"`
	CreatedOn    time.Time `json:"created_on"`
}

// Hostname is a custom domain routed to an app.
type Hostname struct {
	// Issues are the statuses set on a service's issues, as on an App's.
	Issues     map[string]IssueState `json:"issues,omitempty"`
	ID         string                `json:"id"`
	Name       string                `json:"name"` // e.g. worker-0001.example.com
	App        string                `json:"app"`
	Exposure   string                `json:"exposure"` // internal | public
	Source     string                `json:"source"`   // route (from a Wrangler config) | manual
	CreatedOn  time.Time             `json:"created_on"`
	ModifiedOn time.Time             `json:"modified_on"`
	// DNS record Homeflare created for this hostname, if any.
	ZoneID      string `json:"zone_id,omitempty"`
	ZoneName    string `json:"zone_name,omitempty"`
	DNSRecordID string `json:"dns_record_id,omitempty"`
	// Status of the last edge apply: active, or error with Error set.
	// Note explains anything left for the user (e.g. DNS to add by hand).
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Note   string `json:"note,omitempty"`
	// Warning is a problem Homeflare can't fix itself, such as a public name
	// that Cloudflare's Universal SSL certificate won't cover.
	Warning string `json:"warning,omitempty"`

	// A Service is a hostname for something that isn't a Worker: App is
	// empty and requests go to Upstream (host:port), over https when
	// UpstreamTLS is set (TLSInsecure skips verifying its certificate).
	Upstream    string `json:"upstream,omitempty"`
	UpstreamTLS bool   `json:"upstream_tls,omitempty"`
	TLSInsecure bool   `json:"tls_insecure,omitempty"`
	Description string `json:"description,omitempty"`
	// Process is what runs the service on this machine, for its output and
	// resource use: "container:<name>" or "unit:<name>.service". Empty
	// means Homeflare works it out from the upstream where it can.
	Process string `json:"process,omitempty"`
}

// IsService reports whether the hostname points at an upstream rather than a Worker.
func (h Hostname) IsService() bool { return h.Upstream != "" }

// Rule acts on requests to a hostname Homeflare serves whose path matches,
// before they reach the hostname's Worker or Service: a redirect, or sending
// them to another Worker or address. Rules run in Order.
type Rule struct {
	ID          string    `json:"id"`
	Host        string    `json:"host"`
	Path        string    `json:"path"`               // a Caddy path pattern, e.g. /blog/* (default /*)
	Action      string    `json:"action"`             // redirect | worker | upstream
	Target      string    `json:"target"`             // URL, Worker name, or host:port
	Status      int       `json:"status,omitempty"`   // redirects: 301, 302, 307 or 308
	KeepURI     bool      `json:"keep_uri,omitempty"` // redirects: append the request's path and query
	UpstreamTLS bool      `json:"upstream_tls,omitempty"`
	TLSInsecure bool      `json:"tls_insecure,omitempty"`
	Enabled     bool      `json:"enabled"`
	Description string    `json:"description,omitempty"`
	Order       int       `json:"order"`
	CreatedOn   time.Time `json:"created_on"`
}

// FindHostname returns a pointer into st.Hostnames, or nil.
func (st *State) FindHostname(name string) *Hostname {
	for i := range st.Hostnames {
		if st.Hostnames[i].Name == name {
			return &st.Hostnames[i]
		}
	}
	return nil
}

// Session is a Dashboard login. Only the hash of the session ID is stored.
type Session struct {
	Hash      string    `json:"hash"`
	UserID    string    `json:"user_id"`
	CreatedOn time.Time `json:"created_on"`
	ExpiresOn time.Time `json:"expires_on"`
}

type Token struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Name       string     `json:"name"`
	Hash       string     `json:"hash"`
	Status     string     `json:"status"` // active | disabled
	Policies   []Policy   `json:"policies"`
	IssuedOn   time.Time  `json:"issued_on"`
	ModifiedOn time.Time  `json:"modified_on"`
	ExpiresOn  *time.Time `json:"expires_on,omitempty"`
	LastUsedOn *time.Time `json:"last_used_on,omitempty"`
}

type Policy struct {
	ID               string            `json:"id"`
	Effect           string            `json:"effect"` // allow | deny
	Resources        map[string]string `json:"resources"`
	PermissionGroups []PermissionRef   `json:"permission_groups"`
}

type PermissionRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type App struct {
	Name string `json:"name"`
	// CelldIDs: converted from celld, its Durable Object classes keep
	// celld's namespace keys in workerd, so objects keep their IDs. Set once,
	// for good: the key also places the objects' data.
	CelldIDs    bool              `json:"celld_ids,omitempty"`
	CreatedOn   time.Time         `json:"created_on"`
	ModifiedOn  time.Time         `json:"modified_on"`
	Deployments []Deployment      `json:"deployments"`
	Secrets     map[string]Secret `json:"secrets,omitempty"`

	// Set by script uploads (wrangler deploy). Bindings are the last upload's
	// bindings as Cloudflare's API describes them, with ids resolved, so
	// "inherit" bindings and Wrangler's settings lookups work.
	Bindings []map[string]any `json:"bindings,omitempty"`
	// Issues are the statuses set on the app's issues (telemetry groups the
	// issues themselves from its logs), by issue id. An issue without one
	// is active.
	Issues map[string]IssueState `json:"issues,omitempty"`
	// NoDefaultDomain turns off <app>.<domain> (Wrangler's workers_dev:
	// false, sent as the script's subdomain setting). Custom domains stay.
	NoDefaultDomain bool `json:"no_default_domain,omitempty"`
	// Vars are the app's plain_text/json bindings, kept for keep_vars.
	Vars map[string]Var `json:"vars,omitempty"`
	// Migrations are the Durable Object migrations applied so far, in
	// Wrangler's config form ({"tag": ..., "new_sqlite_classes": [...]}).
	Migrations []map[string]any `json:"migrations,omitempty"`
	// Assets is the last upload's static assets: path -> content hash.
	Assets       map[string]string `json:"assets,omitempty"`
	AssetsConfig map[string]any    `json:"assets_config,omitempty"`
	// Crons set through the schedules API (`wrangler deploy` triggers). When
	// set, they replace the crons in the build's config.
	Crons *[]string  `json:"crons,omitempty"`
	Git   *GitConfig `json:"git,omitempty"`
	// Stopped Workers keep their deployments but don't run; deploys don't
	// start them.
	Stopped bool `json:"stopped,omitempty"`
	// Archived Workers have no runtime unit and their domains are offline;
	// their fleet data, deployments and settings stay for Unarchive.
	Archived bool `json:"archived,omitempty"`
	// Runtime runs the Worker: "" or "celld" (the default), or "pool" (a
	// workerd pool, Pool). Each keeps its own data, so switching
	// starts with empty storage.
	Runtime string `json:"runtime,omitempty"`
	// Pool is the pool the app runs in when Runtime is "pool".
	Pool string `json:"pool,omitempty"`
}

// RuntimeName is the app's runtime, "celld" when unset.
func (a App) RuntimeName() string {
	if a.Runtime == "" {
		return "celld"
	}
	return a.Runtime
}

// MigrationTag is the tag of the last applied Durable Object migration.
func (a App) MigrationTag() string {
	if n := len(a.Migrations); n > 0 {
		if t, ok := a.Migrations[n-1]["tag"].(string); ok {
			return t
		}
	}
	return ""
}

// Var is a Worker variable: plain_text (Text) or json (JSON).
type Var struct {
	Type string          `json:"type"`
	Text string          `json:"text,omitempty"`
	JSON json.RawMessage `json:"json,omitempty"`
}

// D1Database is a D1 database. On celld its data lives in the fleet of the
// one app that binds it (App, set on that app's first deploy).
type D1Database struct {
	UUID      string    `json:"uuid"`
	Name      string    `json:"name"`
	App       string    `json:"app,omitempty"`
	CreatedOn time.Time `json:"created_on"`
	// Holder is the holding Worker that keeps the data while no Worker
	// binds the database (queries and migrations before the first deploy).
	Holder string `json:"holder,omitempty"`
	// Pool is the pool that holds it, when it lives in a workerd pool;
	// any app of the pool can bind it.
	Pool string `json:"pool,omitempty"`
}

// R2Bucket is an R2 bucket name. On celld its objects live in the fleet of
// the app that binds it.
type R2Bucket struct {
	Name      string    `json:"name"`
	App       string    `json:"app,omitempty"`
	CreatedOn time.Time `json:"created_on"`
	// Pool is the pool that holds it, when it lives in a workerd pool;
	// any app of the pool can bind it.
	Pool string `json:"pool,omitempty"`
}

// KVNamespace is a KV namespace. On celld it's a cell in the fleet of the app
// that binds it, identified by the binding's id.
type KVNamespace struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	App       string    `json:"app,omitempty"`
	CreatedOn time.Time `json:"created_on"`
	// Pool is the pool that holds it, when it lives in a workerd pool;
	// any app of the pool can bind it.
	Pool string `json:"pool,omitempty"`
}

// Queue is a Cloudflare Queues queue. On celld it's a cell in the fleet of
// the app that produces to or consumes it, so one Worker owns it.
type Queue struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	App  string `json:"app,omitempty"`
	// Pool is the workerd pool whose account made it, if one did.
	Pool       string         `json:"pool,omitempty"`
	Consumer   *QueueConsumer `json:"consumer,omitempty"` // celld allows one per queue
	CreatedOn  time.Time      `json:"created_on"`
	ModifiedOn time.Time      `json:"modified_on"`
}

// QueueConsumer is a Worker that receives a queue's batches. Settings use
// Cloudflare's API names; unset ones take celld's defaults.
type QueueConsumer struct {
	ID              string    `json:"id"`
	Script          string    `json:"script"`
	BatchSize       *int      `json:"batch_size,omitempty"`
	MaxRetries      *int      `json:"max_retries,omitempty"`
	MaxWaitTimeMs   *int      `json:"max_wait_time_ms,omitempty"`
	MaxConcurrency  *int      `json:"max_concurrency,omitempty"`
	RetryDelay      *int      `json:"retry_delay,omitempty"`
	DeadLetterQueue string    `json:"dead_letter_queue,omitempty"`
	CreatedOn       time.Time `json:"created_on"`
}

// WranglerConfig is the consumer as a Wrangler queues.consumers entry.
func (c QueueConsumer) WranglerConfig(queue string) map[string]any {
	out := map[string]any{"queue": queue}
	set := func(k string, v *int) {
		if v != nil {
			out[k] = *v
		}
	}
	set("max_batch_size", c.BatchSize)
	set("max_retries", c.MaxRetries)
	set("max_concurrency", c.MaxConcurrency)
	set("retry_delay", c.RetryDelay)
	if c.MaxWaitTimeMs != nil {
		out["max_batch_timeout"] = (*c.MaxWaitTimeMs + 999) / 1000
	}
	if c.DeadLetterQueue != "" {
		out["dead_letter_queue"] = c.DeadLetterQueue
	}
	return out
}

func (s *State) FindQueue(name string) *Queue {
	for i := range s.Queues {
		if s.Queues[i].Name == name {
			return &s.Queues[i]
		}
	}
	return nil
}

func (s *State) FindQueueID(id string) *Queue {
	for i := range s.Queues {
		if s.Queues[i].ID == id {
			return &s.Queues[i]
		}
	}
	return nil
}

// QueueConsumers returns the Wrangler consumer entries for app's queues.
func (s *State) QueueConsumers(app string) []map[string]any {
	var out []map[string]any
	for _, q := range s.Queues {
		if q.Consumer != nil && q.Consumer.Script == app {
			out = append(out, q.Consumer.WranglerConfig(q.Name))
		}
	}
	return out
}

// Workflow is a Cloudflare Workflow. On celld its instances are cells in the
// fleet of the Worker that defines its class, so one Worker owns it.
// Wrangler registers it after each upload; the Worker's config carries the
// binding that celld runs.
type Workflow struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	App        string    `json:"app"`
	ClassName  string    `json:"class_name"`
	VersionID  string    `json:"version_id"`
	CreatedOn  time.Time `json:"created_on"`
	ModifiedOn time.Time `json:"modified_on"`
	// Schedules are cron expressions that each start an instance (workerd
	// pools only).
	Schedules []string `json:"schedules,omitempty"`
}

// WorkflowSchedules are app's Workflows' schedules, by Workflow name.
func (s *State) WorkflowSchedules(app string) map[string][]string {
	var out map[string][]string
	for _, w := range s.Workflows {
		if w.App == app && len(w.Schedules) > 0 {
			if out == nil {
				out = map[string][]string{}
			}
			out[w.Name] = append([]string(nil), w.Schedules...)
		}
	}
	return out
}

// ContainerApp is a Cloudflare container application (`wrangler deploy` with
// `containers`): the image a Worker's Durable Object class runs. Its
// entry goes into the Worker's celld config as a `containers` entry.
type ContainerApp struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	App          string    `json:"app"`
	Class        string    `json:"class"`
	NamespaceID  string    `json:"namespace_id"`
	Image        string    `json:"image"`
	InstanceType string    `json:"instance_type,omitempty"`
	MaxInstances int       `json:"max_instances,omitempty"`
	Version      int       `json:"version"`
	CreatedOn    time.Time `json:"created_on"`
	ModifiedOn   time.Time `json:"modified_on"`
}

// ContainerEntries are the celld `containers` entries for app's applications.
func (s *State) ContainerEntries(app string) []map[string]any {
	var out []map[string]any
	for _, c := range s.ContainerApps {
		if c.App != app {
			continue
		}
		e := map[string]any{"class_name": c.Class, "image": c.Image}
		if c.InstanceType != "" {
			e["instance_type"] = c.InstanceType
		}
		if c.MaxInstances > 0 {
			e["max_instances"] = c.MaxInstances
		}
		out = append(out, e)
	}
	return out
}

func (s *State) FindWorkflow(name string) *Workflow {
	for i := range s.Workflows {
		if s.Workflows[i].Name == name {
			return &s.Workflows[i]
		}
	}
	return nil
}

func (s *State) FindKV(id string) *KVNamespace {
	for i := range s.KV {
		if s.KV[i].ID == id {
			return &s.KV[i]
		}
	}
	return nil
}

func (s *State) FindD1(idOrName string) *D1Database {
	for i := range s.D1 {
		if s.D1[i].UUID == idOrName || s.D1[i].Name == idOrName {
			return &s.D1[i]
		}
	}
	return nil
}

func (s *State) FindR2(name string) *R2Bucket {
	for i := range s.R2 {
		if s.R2[i].Name == name {
			return &s.R2[i]
		}
	}
	return nil
}

// Secret is an encrypted Worker secret (AES-GCM, see package secrets).
type Secret struct {
	Ciphertext []byte    `json:"ciphertext"`
	ModifiedOn time.Time `json:"modified_on"`
}

// Current is the active deployment, if any.
func (a App) Current() (Deployment, bool) {
	if n := len(a.Deployments); n > 0 {
		return a.Deployments[n-1], true
	}
	return Deployment{}, false
}

// FindApp returns a pointer into st.Apps, or nil.
func (st *State) FindApp(name string) *App {
	for i := range st.Apps {
		if st.Apps[i].Name == name {
			return &st.Apps[i]
		}
	}
	return nil
}

type Deployment struct {
	ID             string    `json:"id"`              // Homeflare deployment ID (also exposed via version_metadata)
	Build          string    `json:"build"`           // stored project upload this deployment ran from
	RuntimeVersion string    `json:"runtime_version"` // the runtime's own version ID
	CreatedOn      time.Time `json:"created_on"`
	Env            string    `json:"env,omitempty"`
	Source         string    `json:"source,omitempty"` // "upload", "secrets", "rollback", later "git:<sha>"
	Warnings       []string  `json:"warnings,omitempty"`
	Git            *GitRef   `json:"git,omitempty"`
	// Tag and Message are the version's annotations from Wrangler
	// (--tag, --message), as Cloudflare keeps them.
	Tag     string `json:"tag,omitempty"`
	Message string `json:"message,omitempty"`
}

// Store serialises access to State and persists every change.
type Store struct {
	mu    sync.RWMutex
	path  string
	state State
}

// Open loads the state file, creating an empty state if it doesn't exist.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(b, &s.state); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return s, nil
}

// View runs fn with a read-only copy of the state.
func (s *Store) View(fn func(State)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(clone(s.state))
}

// Update runs fn on a copy of the state and persists it if fn succeeds.
// If fn or the write fails, the in-memory state is unchanged.
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := clone(s.state)
	if err := fn(&next); err != nil {
		return err
	}
	if err := s.write(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Store) write(st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// clone deep-copies the state through JSON; the state is small.
func clone(st State) State {
	b, err := json.Marshal(st)
	if err != nil {
		panic(err)
	}
	var out State
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

// BuildTokenPrefix names the short-lived tokens git builds deploy with.
const BuildTokenPrefix = "Build "

// PruneExpired drops what can no longer be used: Dashboard sessions past
// their expiry, and build tokens past theirs (a build removes its own token
// when it ends; these are left over from a crash). People's own API tokens
// stay, expired or not: they're theirs to see and revoke. It reports how
// many of each it removed.
func (st *State) PruneExpired(now time.Time) (sessions, tokens int) {
	n := len(st.Sessions)
	st.Sessions = slices.DeleteFunc(st.Sessions, func(s Session) bool { return !now.Before(s.ExpiresOn) })
	sessions = n - len(st.Sessions)
	n = len(st.Tokens)
	st.Tokens = slices.DeleteFunc(st.Tokens, func(t Token) bool {
		return strings.HasPrefix(t.Name, BuildTokenPrefix) && t.ExpiresOn != nil && now.After(*t.ExpiresOn)
	})
	tokens = n - len(st.Tokens)
	return sessions, tokens
}

// IssueState is what was decided about one of an app's issues.
type IssueState struct {
	Status string    `json:"status"` // resolved | ignored
	At     time.Time `json:"at"`     // when; a resolved issue seen after this is active again
}

// ResourceRef names a D1 database (by UUID), R2 bucket or KV namespace.
type ResourceRef struct{ Kind, ID string }

// MoveIntoPool makes the app's own D1 databases, R2 buckets and KV
// namespaces the pool's, as a Worker that moves into a pool brings them, and
// returns what it moved.
func (st *State) MoveIntoPool(app, pool string) []ResourceRef {
	var moved []ResourceRef
	for i := range st.D1 {
		if st.D1[i].App == app && st.D1[i].Pool == "" {
			st.D1[i].App, st.D1[i].Pool = "", pool
			moved = append(moved, ResourceRef{"d1", st.D1[i].UUID})
		}
	}
	for i := range st.R2 {
		if st.R2[i].App == app && st.R2[i].Pool == "" {
			st.R2[i].App, st.R2[i].Pool = "", pool
			moved = append(moved, ResourceRef{"r2", st.R2[i].Name})
		}
	}
	for i := range st.KV {
		if st.KV[i].App == app && st.KV[i].Pool == "" {
			st.KV[i].App, st.KV[i].Pool = "", pool
			moved = append(moved, ResourceRef{"kv", st.KV[i].ID})
		}
	}
	return moved
}

// ReturnToApp undoes MoveIntoPool.
func (st *State) ReturnToApp(app string, moved []ResourceRef) {
	for _, r := range moved {
		switch r.Kind {
		case "d1":
			if d := st.FindD1(r.ID); d != nil {
				d.App, d.Pool = app, ""
			}
		case "r2":
			if b := st.FindR2(r.ID); b != nil {
				b.App, b.Pool = app, ""
			}
		case "kv":
			if n := st.FindKV(r.ID); n != nil {
				n.App, n.Pool = app, ""
			}
		}
	}
}

// SecretStore is a Secrets Store store.
type SecretStore struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	CreatedOn  time.Time `json:"created"`
	ModifiedOn time.Time `json:"modified"`
}

// StoreSecret is a secret in a store. Its value is sealed (store id and
// name bind it) and never read back over the API, only by a Worker that
// binds it.
type StoreSecret struct {
	ID         string    `json:"id"`
	StoreID    string    `json:"store_id"`
	Name       string    `json:"name"`
	Value      Secret    `json:"value"`
	Scopes     []string  `json:"scopes,omitempty"`
	Comment    string    `json:"comment,omitempty"`
	CreatedOn  time.Time `json:"created"`
	ModifiedOn time.Time `json:"modified"`
}

// SealKey is what a store secret's value is sealed under.
func SecretStoreSealKey(storeID string) string { return "secrets-store:" + storeID }

// FindStoreSecret finds the secret named name in the store id.
func (s *State) FindStoreSecret(storeID, name string) *StoreSecret {
	for i := range s.StoreSecrets {
		if s.StoreSecrets[i].StoreID == storeID && s.StoreSecrets[i].Name == name {
			return &s.StoreSecrets[i]
		}
	}
	return nil
}

// FleetAccountID is the account id of a Worker's celld pool: stable, derived from its
// name, so it needs no record.
func FleetAccountID(app string) string {
	sum := sha256.Sum256([]byte("homeflare-fleet:" + app))
	return hex.EncodeToString(sum[:16])
}

// DONamespaceID is the id of the Durable Object namespace of a Worker's
// class: one per (Worker, class).
func DONamespaceID(app, class string) string {
	sum := sha256.Sum256([]byte("homeflare-do:" + app + ":" + class))
	return hex.EncodeToString(sum[:16])
}
