package celld

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// accepted are the top-level Wrangler keys celld v0.6.x accepts; any other key
// stops `celld deploy`.
var accepted = set(
	"$schema", "name", "main", "no_bundle",
	"compatibility_date", "compatibility_flags",
	"durable_objects", "migrations",
	"assets", "services", "triggers", "vars",
	"d1_databases", "kv_namespaces", "queues", "workflows", "r2_buckets",
	"worker_loaders",
	"define", "rules",
)

// containerKeys are what celld takes in a `containers` entry.
var containerKeys = set("class_name", "image", "name", "instance_type", "max_instances", "runtime")

// containerRollout are Cloudflare's rollout settings: celld places a
// container with its object, so they don't apply.
var containerRollout = set("rollout_active_grace_period", "rollout_step_percentage", "rollout_kind")

// handled are keys Homeflare implements itself and removes before deploying.
var handled = set("route", "routes", "version_metadata", "env")

// ignored don't change behaviour on Homeflare; they're dropped with a warning.
var ignored = set(
	"account_id", "workers_dev", "preview_urls", "observability", "logpush",
	"upload_source_maps", "minify", "keep_vars", "keep_names", "placement",
	"limits", "tail_consumers", "build", "dev", "send_metrics", "alias",
	"base_dir", "find_additional_modules", "preserve_file_names", "tsconfig",
	"usage_model", "first_party_worker", "unsafe",
)

// unsupported bindings need Cloudflare's network; deploys using them fail.
var unsupported = map[string]string{
	"ai":                        "Workers AI",
	"vectorize":                 "Vectorize",
	"hyperdrive":                "Hyperdrive",
	"browser":                   "Browser Rendering",
	"analytics_engine_datasets": "Workers Analytics Engine",
	"dispatch_namespaces":       "Workers for Platforms",
	"mtls_certificates":         "mTLS certificates",
	"images":                    "Images",
	"media":                     "Media Transformations",
	"pipelines":                 "Pipelines",
	"secrets_store_secrets":     "Secrets Store",
	"unsafe_hello_world":        "unsafe bindings",
}

// Options for Convert.
type Options struct {
	Name      string            // overrides the config's name (the Homeflare app name)
	Secrets   map[string]string // merged into vars
	VersionID string            // version_metadata's id
	// VersionTag and VersionTime are version_metadata's tag and timestamp
	// (with a celld that has the binding).
	VersionTag  string
	VersionTime time.Time
	Crons       *[]string      // replaces triggers.crons when set
	Vars        map[string]any // override the config's vars
	// QueueConsumers replace the config's queues.consumers entries for the
	// same queue (consumers registered through the Queues API).
	QueueConsumers []map[string]any
	// ContainerApps are `containers` entries from Wrangler's container
	// applications (images in Homeflare's registry); they replace the
	// config's entry for the same class.
	ContainerApps []map[string]any
	// Media says runtimes have a media service (CELLD_MEDIA_URL, from
	// HOMEFLARE_MEDIA=on), so a `media` binding is passed to celld. It needs a
	// celld with the media binding (jason-s13r/celld).
	Media bool
	// Email says runtimes have an email relay (CELLD_EMAIL_URL, from
	// HOMEFLARE_EMAIL=cloudflare), so `send_email` bindings are passed to
	// celld. It needs a celld with the send-email feature.
	Email bool
	// Containers says runtimes have a container engine (HOMEFLARE_CONTAINERS
	// =on), so a `containers` key is passed to celld.
	Containers bool
	// Features are what the celld deploying this supports beyond upstream
	// (`celld --version`'s homeflare: line).
	Features Features
	// JSONVars keeps vars that aren't strings as JSON values, and passes
	// version_metadata as a var holding {id, tag, timestamp}: for runtimes
	// whose vars take any JSON (workerd).
	JSONVars bool
}

// Converted is a celld-ready config plus what Homeflare must handle itself.
type Converted struct {
	Config   map[string]any
	Routes   []wrangler.Route
	Warnings []string
}

// Convert turns a Wrangler config (with any --env already applied) into one
// celld accepts.
func Convert(cfg wrangler.Config, opt Options) (Converted, error) {
	out := Converted{Config: map[string]any{}, Routes: cfg.Routes()}

	var bad []string
	for _, k := range sortedKeys(cfg.Raw) {
		v := cfg.Raw[k]
		switch {
		case accepted[k]:
			out.Config[k] = v
		case handled[k]:
			// applied below or by the edge
		case k == "secrets_store_secrets" && opt.Features["secrets-store"]:
			// Read at run time from Homeflare's Secrets Store (workerd pools).
			out.Config[k] = v
		case k == "images" && opt.Features["images"]:
			// Done by homeflare-media (workerd pools).
			out.Config[k] = v
		case k == "images" && opt.Features["ai"]: // a workerd pool, without the service
			bad = append(bad, `"images" (Images needs HOMEFLARE_MEDIA=on in homeflare.env, then install.sh)`)
		case k == "images":
			bad = append(bad, `"images" (Images runs on homeflare-media, in workerd pools: convert the Worker to workerd)`)
		case k == "browser" && opt.Features["browser"]:
			// Run by homeflare-browser (workerd pools).
			out.Config[k] = v
		case k == "browser" && opt.Features["ai"]: // a workerd pool, without the service
			bad = append(bad, `"browser" (Browser Rendering needs HOMEFLARE_BROWSER=on in homeflare.env, then install.sh)`)
		case k == "browser":
			bad = append(bad, `"browser" (Browser Rendering runs on homeflare-browser, in workerd pools: convert the Worker to workerd)`)
		case k == "ai" && opt.Features["ai"]:
			// Run by Homeflare's AI gateway (workerd pools).
			out.Config[k] = v
		case k == "ai":
			bad = append(bad, `"ai" (Workers AI runs on Homeflare's AI gateway, in workerd pools: convert the Worker to workerd)`)
		case k == "media" && opt.Media && opt.Features["media"]:
			out.Config[k] = v
		case k == "media" && opt.Media:
			bad = append(bad, `"media" (Media Transformations needs a celld built with the media binding: HOMEFLARE_CELLD_SOURCE)`)
		case k == "media":
			bad = append(bad, `"media" (Media Transformations needs HOMEFLARE_MEDIA=on and a celld built with the media binding)`)
		case k == "containers" && opt.Containers:
			list, warnings, err := convertContainers(v)
			if err != nil {
				bad = append(bad, fmt.Sprintf(`"containers" (%v)`, err))
				continue
			}
			out.Config[k] = list
			out.Warnings = append(out.Warnings, warnings...)
		case k == "containers":
			bad = append(bad, `"containers" (Containers need HOMEFLARE_CONTAINERS=on, which gives the runtimes a container engine)`)
		case k == "ratelimits" && opt.Features["ratelimits"]:
			out.Config[k] = v
		case k == "ratelimits":
			bad = append(bad, `"ratelimits" (Rate Limiting needs a celld built with the ratelimits binding: HOMEFLARE_CELLD_SOURCE)`)
		case k == "send_email" && opt.Email && opt.Features["send-email"]:
			out.Config[k] = v
		case k == "send_email" && opt.Email:
			bad = append(bad, `"send_email" (Email Sending needs a celld built with the send_email binding: HOMEFLARE_CELLD_SOURCE)`)
		case k == "send_email":
			bad = append(bad, `"send_email" (Email Sending needs HOMEFLARE_EMAIL=cloudflare, which relays it to Cloudflare Email Sending)`)
		case ignored[k]:
			out.Warnings = append(out.Warnings, fmt.Sprintf("%q is ignored on Homeflare", k))
		default:
			if product, ok := unsupported[k]; ok {
				bad = append(bad, fmt.Sprintf("%q (%s needs Cloudflare's network)", k, product))
			} else {
				bad = append(bad, fmt.Sprintf("%q (not supported by the celld runtime)", k))
			}
		}
	}
	if len(bad) > 0 {
		return Converted{}, fmt.Errorf("unsupported config: %s", strings.Join(bad, ", "))
	}

	if opt.Name != "" {
		out.Config["name"] = opt.Name
	}
	if name, _ := out.Config["name"].(string); !wrangler.ValidName(name) {
		return Converted{}, fmt.Errorf("invalid Worker name %q", name)
	}

	if opt.Crons != nil {
		triggers, _ := out.Config["triggers"].(map[string]any)
		merged := map[string]any{}
		for k, v := range triggers {
			merged[k] = v
		}
		merged["crons"] = *opt.Crons
		out.Config["triggers"] = merged
	}

	if len(opt.ContainerApps) > 0 {
		if !opt.Containers {
			return Converted{}, fmt.Errorf(`the Worker has container applications, but containers are off (HOMEFLARE_CONTAINERS=on)`)
		}
		byClass := map[string]bool{}
		for _, c := range opt.ContainerApps {
			byClass[fmt.Sprint(c["class_name"])] = true
		}
		var list []any
		if existing, ok := out.Config["containers"].([]any); ok {
			for _, c := range existing {
				if m, ok := c.(map[string]any); ok && byClass[fmt.Sprint(m["class_name"])] {
					continue
				}
				list = append(list, c)
			}
		}
		for _, c := range opt.ContainerApps {
			list = append(list, c)
		}
		out.Config["containers"] = list
	}

	if len(opt.QueueConsumers) > 0 {
		queues := map[string]any{}
		if q, ok := out.Config["queues"].(map[string]any); ok {
			for k, v := range q {
				queues[k] = v
			}
		}
		byQueue := map[string]bool{}
		for _, c := range opt.QueueConsumers {
			if name, _ := c["queue"].(string); name != "" {
				byQueue[name] = true
			}
		}
		var consumers []any
		if list, ok := queues["consumers"].([]any); ok {
			for _, c := range list {
				if m, ok := c.(map[string]any); ok && byQueue[fmt.Sprint(m["queue"])] {
					continue
				}
				consumers = append(consumers, c)
			}
		}
		for _, c := range opt.QueueConsumers {
			consumers = append(consumers, c)
		}
		queues["consumers"] = consumers
		out.Config["queues"] = queues
	}

	vars := map[string]any{}
	if existing, ok := out.Config["vars"].(map[string]any); ok {
		for k, v := range existing {
			vars[k] = v
		}
	}
	for k, v := range opt.Vars {
		vars[k] = v
	}
	for k, v := range opt.Secrets {
		if _, clash := vars[k]; clash {
			return Converted{}, fmt.Errorf("secret %q has the same name as a var", k)
		}
		vars[k] = v
	}

	// version_metadata: a celld with the binding gets Cloudflare's {id, tag,
	// timestamp} from Homeflare's own version record. Upstream celld has
	// none, and its vars are strings only, so there the binding holds the
	// version ID itself.
	if vm, ok := cfg.Raw["version_metadata"].(map[string]any); ok {
		binding, _ := vm["binding"].(string)
		if binding == "" {
			return Converted{}, fmt.Errorf("version_metadata needs a binding name")
		}
		if _, clash := vars[binding]; clash {
			return Converted{}, fmt.Errorf("version_metadata binding %q clashes with a var or secret", binding)
		}
		if opt.JSONVars {
			metadata := map[string]any{"id": opt.VersionID, "tag": opt.VersionTag}
			if !opt.VersionTime.IsZero() {
				metadata["timestamp"] = opt.VersionTime.UTC().Format("2006-01-02T15:04:05.000Z")
			}
			vars[binding] = metadata
		} else if opt.Features["version-metadata"] {
			metadata := map[string]any{"binding": binding, "id": opt.VersionID, "tag": opt.VersionTag}
			if !opt.VersionTime.IsZero() {
				metadata["timestamp"] = opt.VersionTime.UTC().Format("2006-01-02T15:04:05.000Z")
			}
			out.Config["version_metadata"] = metadata
		} else {
			vars[binding] = opt.VersionID
			out.Warnings = append(out.Warnings, fmt.Sprintf(
				"version_metadata %q is a string holding the version ID (this celld has no version_metadata binding)", binding))
		}
	}

	// celld only accepts string vars; other JSON values are passed as JSON text.
	for _, k := range sortedKeys(vars) {
		if _, ok := vars[k].(string); ok || opt.JSONVars {
			continue
		}
		b, err := json.Marshal(vars[k])
		if err != nil {
			return Converted{}, fmt.Errorf("var %q: %w", k, err)
		}
		vars[k] = string(b)
		out.Warnings = append(out.Warnings, fmt.Sprintf("var %q isn't a string; it's passed as JSON text (%s)", k, b))
	}

	if len(vars) > 0 {
		out.Config["vars"] = vars
	}
	if len(out.Routes) > 0 {
		out.Warnings = append(out.Warnings, "routes are served by Homeflare's edge, not the runtime")
	}
	return out, nil
}

func set(keys ...string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// convertContainers keeps what celld takes of each `containers` entry.
// image_build_context must be the Dockerfile's own directory, where celld
// builds; the rollout settings are dropped with a warning.
func convertContainers(v any) ([]any, []string, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, nil, fmt.Errorf("must be a list")
	}
	var out []any
	var warnings []string
	for _, raw := range list {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("each entry must be an object")
		}
		class, _ := entry["class_name"].(string)
		kept := map[string]any{}
		for _, k := range sortedKeys(entry) {
			val := entry[k]
			switch {
			case containerKeys[k]:
				if k == "instance_type" {
					if _, ok := val.(string); !ok {
						return nil, nil, fmt.Errorf("%s: a custom instance_type isn't supported; name one of lite, basic, standard-1 to standard-4", class)
					}
				}
				kept[k] = val
			case k == "image_build_context":
				image, _ := entry["image"].(string)
				ctx, _ := val.(string)
				if path.Clean(ctx) != path.Dir(path.Clean(image)) {
					return nil, nil, fmt.Errorf("%s: celld builds in the Dockerfile's own directory (%s), not image_build_context %s", class, path.Dir(image), ctx)
				}
			case containerRollout[k]:
				warnings = append(warnings, fmt.Sprintf("container %s: %q is ignored (celld runs a container beside its object)", class, k))
			default:
				return nil, nil, fmt.Errorf("%s: %q isn't supported by celld", class, k)
			}
		}
		out = append(out, kept)
	}
	return out, warnings, nil
}
