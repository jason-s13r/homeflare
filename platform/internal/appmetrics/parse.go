// Package appmetrics scrapes the Prometheus endpoints of processes the user
// opted in (a container's exporter, an app's /metrics) and keeps the last
// hour of each series in memory: counters as per-second rates, gauges as
// they are. It's deliberately small: no histogram buckets, a cap on series
// per target, nothing on disk.
package appmetrics

import (
	"bufio"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// sample is one line of a scrape.
type sample struct {
	name   string // metric name, e.g. pg_stat_database_xact_commit
	labels string // canonical {k="v",...}, "" for none
	value  float64
	kind   string // counter | gauge | untyped (from # TYPE)
	family string // the # TYPE family the line belongs to
}

// parse reads Prometheus' text exposition format. Lines it doesn't
// understand are skipped; histogram buckets and summary quantiles are left
// out (they multiply series), keeping _count and _sum.
func parse(r io.Reader) (out []sample, help map[string]string) {
	types := map[string]string{}
	help = map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			f := strings.Fields(line)
			if len(f) >= 4 && f[1] == "TYPE" {
				types[f[2]] = f[3]
			} else if len(f) >= 3 && f[1] == "HELP" {
				help[f[2]] = strings.TrimSpace(strings.SplitN(line, f[2], 2)[1])
			}
			continue
		}
		name, labels, rest, ok := splitLine(line)
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		family, kind := name, types[name]
		for _, suf := range []string{"_bucket", "_count", "_sum", "_total", "_created"} {
			if base, cut := strings.CutSuffix(name, suf); cut && kind == "" {
				if t, ok := types[base]; ok {
					family, kind = base, t
					if (t == "histogram" && suf == "_bucket") || suf == "_created" {
						kind = "skip"
					}
					break
				}
			}
		}
		if kind == "skip" || (kind == "summary" && strings.Contains(labels, "quantile=")) {
			continue
		}
		switch kind {
		case "histogram", "summary":
			kind = "counter" // _count and _sum only go up
		case "":
			kind = "untyped"
		}
		out = append(out, sample{name: name, labels: labels, value: v, kind: kind, family: family})
	}
	return out, help
}

// splitLine splits `name{labels} value [timestamp]` and puts the labels in
// a canonical order.
func splitLine(line string) (name, labels, rest string, ok bool) {
	i := strings.IndexAny(line, "{ \t")
	if i <= 0 {
		return "", "", "", false
	}
	name = line[:i]
	if line[i] != '{' {
		return name, "", line[i:], true
	}
	end := closingBrace(line, i)
	if end < 0 {
		return "", "", "", false
	}
	return name, canonical(line[i+1 : end]), line[end+1:], true
}

// closingBrace finds the } ending a label set, skipping quoted values.
func closingBrace(s string, open int) int {
	quoted, esc := false, false
	for j := open + 1; j < len(s); j++ {
		c := s[j]
		switch {
		case esc:
			esc = false
		case c == '\\':
			esc = true
		case c == '"':
			quoted = !quoted
		case c == '}' && !quoted:
			return j
		}
	}
	return -1
}

// canonical sorts a label set's pairs so the same series always has the
// same key.
func canonical(s string) string {
	var pairs []string
	start, quoted, esc := 0, false, false
	for j := 0; j <= len(s); j++ {
		if j < len(s) {
			c := s[j]
			switch {
			case esc:
				esc = false
				continue
			case c == '\\':
				esc = true
				continue
			case c == '"':
				quoted = !quoted
				continue
			case c != ',' || quoted:
				continue
			}
		}
		if p := strings.TrimSpace(s[start:j]); p != "" {
			pairs = append(pairs, p)
		}
		start = j + 1
	}
	if len(pairs) == 0 {
		return ""
	}
	sort.Strings(pairs)
	return "{" + strings.Join(pairs, ",") + "}"
}
