package telemetry

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Issue is a recurring problem in an app's stored events: one exception (by
// name, message and where it was thrown), one failing response, or a
// vulnerability scanner's probes. Status lives with the app, not here.
type Issue struct {
	ID        string `json:"id"`   // stable across restarts: a hash of Kind and Title
	Kind      string `json:"kind"` // exception | status | scan
	Title     string `json:"title"`
	Frame     string `json:"frame,omitempty"` // where an exception was thrown
	Sample    string `json:"sample"`          // one raw message, ids and all
	Count     int    `json:"count"`
	FirstSeen int64  `json:"first_seen"` // unix milliseconds, within retention
	LastSeen  int64  `json:"last_seen"`
	// Trend counts occurrences per IssueBucket, oldest first, over the range.
	Trend []int `json:"trend"`
	// Paths are the request paths it happened on, most first (at most 5).
	Paths []PathCount `json:"paths"`
	// Types are the invocation types it happened in (fetch, alarm, ...).
	Types   []string `json:"types"`
	EventID string   `json:"event_id"` // the latest event it happened in
	paths   map[string]int
}

// PathCount is one request path and how often an issue happened on it.
type PathCount struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

// Issues is every issue in a range, most recent first.
type Issues struct {
	Since    int64   `json:"since"`
	Until    int64   `json:"until"`
	BucketMs int64   `json:"bucket_ms"`
	Issues   []Issue `json:"issues"`
}

const issueBuckets = 48

var (
	// Ids in messages: uuids, long hex (Durable Object ids, hashes), long
	// numbers. Replaced so one bug with many ids is one issue.
	reUUID  = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	reHex   = regexp.MustCompile(`\b[0-9a-fA-F]{12,}\b`)
	reNum   = regexp.MustCompile(`\b\d{4,}\b`)
	reLines = regexp.MustCompile(`:\d+(:\d+)?\)?$`)
	reFrame = regexp.MustCompile(`at (.+?)(?: <-|$)`)
)

// normalize replaces the ids in a message, so messages that differ only by
// id group together.
func normalize(msg string) string {
	msg = firstLine(msg)
	msg = reUUID.ReplaceAllString(msg, "…")
	msg = reHex.ReplaceAllString(msg, "…")
	msg = reNum.ReplaceAllString(msg, "…")
	return msg
}

// frameOf is the first frame of a stack, without line and column (which
// change with every deploy): "Object.fetch (index.js)".
func frameOf(stack string) string {
	m := reFrame.FindStringSubmatch(strings.TrimSpace(firstLine(stack)))
	if m == nil {
		return ""
	}
	f := strings.TrimSpace(m[1])
	f = reLines.ReplaceAllString(f, "")
	if strings.HasSuffix(m[1], ")") && !strings.HasSuffix(f, ")") {
		f += ")"
	}
	return f
}

// Scanner probes: paths no Worker serves but bots try everywhere, by what
// they're after.
var scanProbes = []struct {
	kind, risk string
	prefixes   []string
}{
	{"secret-files", "low risk", []string{"/.env", "/.aws", "/.ssh", "/config.json", "/credentials", "/.npmrc", "/.docker", "/id_rsa", "/.htpasswd"}},
	{"source-control", "low risk", []string{"/.git", "/.svn", "/.hg", "/.DS_Store"}},
	{"wordpress", "low risk", []string{"/wp-admin", "/wp-login", "/wp-content", "/wp-includes", "/xmlrpc.php", "/wordpress"}},
	{"admin-panels", "low risk", []string{"/phpmyadmin", "/pma", "/admin.php", "/server-status", "/actuator", "/cgi-bin", "/solr", "/manager/html"}},
	{"php-probes", "low risk", []string{"/vendor/phpunit", "/phpinfo", "/info.php", "/index.php", "/shell.php"}},
}

func scanOf(path string) (string, bool) {
	p := strings.ToLower(path)
	for _, s := range scanProbes {
		for _, pre := range s.prefixes {
			if strings.HasPrefix(p, pre) {
				return "Potential vulnerability scan · " + s.kind + " · " + s.risk, true
			}
		}
	}
	return "", false
}

// issueKey is one occurrence of an issue in an event.
type issueKey struct{ kind, title, frame, sample string }

func (k issueKey) id() string {
	h := sha1.Sum([]byte(k.kind + "\x00" + k.title + "\x00" + k.frame))
	return hex.EncodeToString(h[:6])
}

// issuesOf lists the issues an event shows: each distinct exception; else a
// 5xx response; and a scanner's probe, whatever its status.
func issuesOf(ev Event) []issueKey {
	var out []issueKey
	seen := map[string]bool{}
	for _, x := range ev.Exceptions {
		title := normalize(x.Message)
		if x.Name != "" && x.Name != "Error" || title == "" {
			title = strings.TrimSpace(x.Name + ": " + title)
		}
		k := issueKey{"exception", title, frameOf(x.Stack), firstLine(x.Message)}
		if !seen[k.id()] {
			seen[k.id()] = true
			out = append(out, k)
		}
	}
	if ev.Request != nil {
		path := requestPath(ev.Request.URL)
		if title, ok := scanOf(path); ok {
			out = append(out, issueKey{"scan", title, "", ev.Request.Method + " " + path})
		} else if len(ev.Exceptions) == 0 && ev.Response != nil && ev.Response.Status >= 500 {
			st := ev.Response.Status
			title := strconv.Itoa(st) + " " + http.StatusText(st) + " · " + ev.Request.Method + " " + normalize(path)
			out = append(out, issueKey{"status", title, "", ev.Request.Method + " " + path})
		}
	}
	return out
}

// IssueIDs is the ids of the issues an event shows.
func IssueIDs(ev Event) []string {
	var out []string
	for _, k := range issuesOf(ev) {
		out = append(out, k.id())
	}
	return out
}

// Issues groups app's stored events from now-span into issues.
func (s *Service) Issues(app string, span time.Duration) (Issues, error) {
	now := s.Now()
	return s.IssuesRange(app, now.Add(-span), now.Add(time.Millisecond))
}

// IssuesRange groups app's stored events from since to until into issues.
func (s *Service) IssuesRange(app string, from, to time.Time) (Issues, error) {
	until := to.UnixMilli()
	since := from.UnixMilli()
	step := max((until-since)/issueBuckets, 1)
	out := Issues{Since: since, Until: until, BucketMs: step}
	byID := map[string]*Issue{}
	err := s.scan(app, since, until, func(ev Event) {
		for _, k := range issuesOf(ev) {
			id := k.id()
			is := byID[id]
			if is == nil {
				if len(byID) >= maxDistinct {
					continue
				}
				is = &Issue{ID: id, Kind: k.kind, Title: k.title, Frame: k.frame, FirstSeen: ev.Timestamp,
					Trend: make([]int, issueBuckets), paths: map[string]int{}}
				byID[id] = is
			}
			is.Count++
			if ev.Timestamp < is.FirstSeen {
				is.FirstSeen = ev.Timestamp
			}
			if ev.Timestamp >= is.LastSeen {
				is.LastSeen, is.EventID, is.Sample = ev.Timestamp, ev.ID, k.sample
			}
			if i := int((ev.Timestamp - since) / step); i >= 0 && i < issueBuckets {
				is.Trend[i]++
			}
			if ev.Request != nil {
				is.paths[requestPath(ev.Request.URL)]++
			}
			if ev.Type != "" && !contains(is.Types, ev.Type) {
				is.Types = append(is.Types, ev.Type)
			}
		}
	})
	out.Issues = make([]Issue, 0, len(byID))
	for _, is := range byID {
		for p, c := range is.paths {
			is.Paths = append(is.Paths, PathCount{p, c})
		}
		sort.Slice(is.Paths, func(i, j int) bool {
			if is.Paths[i].Count != is.Paths[j].Count {
				return is.Paths[i].Count > is.Paths[j].Count
			}
			return is.Paths[i].Path < is.Paths[j].Path
		})
		is.Paths = is.Paths[:min(len(is.Paths), 5)]
		if is.Paths == nil {
			is.Paths = []PathCount{}
		}
		sort.Strings(is.Types)
		out.Issues = append(out.Issues, *is)
	}
	sort.Slice(out.Issues, func(i, j int) bool {
		if out.Issues[i].LastSeen != out.Issues[j].LastSeen {
			return out.Issues[i].LastSeen > out.Issues[j].LastSeen
		}
		return out.Issues[i].ID < out.Issues[j].ID
	})
	return out, err
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
