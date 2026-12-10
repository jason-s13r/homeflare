package systemdbus

import (
	"context"
	"strings"
	"time"
)

// UnitInfo is what systemd knows about a service unit: its state, where it
// came from (a unit file, or a Quadlet file it was generated from) and what
// it runs.
type UnitInfo struct {
	Unit        string   `json:"unit"`
	Description string   `json:"description,omitempty"`
	ActiveState string   `json:"active_state"`
	SubState    string   `json:"sub_state"`
	Since       int64    `json:"since,omitempty"` // unix ms it entered its state
	MainPID     uint32   `json:"main_pid,omitempty"`
	Restarts    uint32   `json:"restarts"`
	Restart     string   `json:"restart,omitempty"` // Restart= policy
	Fragment    string   `json:"fragment,omitempty"`
	Source      string   `json:"source,omitempty"` // the Quadlet file, for generated units
	ExecStart   []string `json:"exec_start,omitempty"`
	Requires    []string `json:"requires,omitempty"`
	After       []string `json:"after,omitempty"`
	WantedBy    []string `json:"wanted_by,omitempty"`
}

// Inspect describes one unit.
func Inspect(ctx context.Context, unit string) (UnitInfo, error) {
	conn, err := Connect(ctx)
	if err != nil {
		return UnitInfo{}, err
	}
	defer conn.Close()
	props, err := conn.GetUnitPropertiesContext(ctx, unit)
	if err != nil {
		return UnitInfo{}, err
	}
	str := func(k string) string { s, _ := props[k].(string); return s }
	list := func(k string) []string {
		v, _ := props[k].([]string)
		// Leave out the plumbing every unit has.
		out := []string{}
		for _, s := range v {
			if strings.HasSuffix(s, ".slice") || strings.HasSuffix(s, ".mount") || s == "basic.target" || s == "sysinit.target" || s == "shutdown.target" {
				continue
			}
			out = append(out, s)
		}
		return out
	}
	out := UnitInfo{
		Unit: unit, Description: str("Description"), ActiveState: str("ActiveState"), SubState: str("SubState"),
		Fragment: str("FragmentPath"), Source: str("SourcePath"),
		Requires: list("Requires"), After: list("After"), WantedBy: list("WantedBy"),
	}
	if ts, ok := props["StateChangeTimestamp"].(uint64); ok && ts > 0 {
		out.Since = time.UnixMicro(int64(ts)).UnixMilli()
	}
	if sp, err := conn.GetUnitTypePropertiesContext(ctx, unit, "Service"); err == nil {
		if v, ok := sp["MainPID"].(uint32); ok {
			out.MainPID = v
		}
		if v, ok := sp["NRestarts"].(uint32); ok {
			out.Restarts = v
		}
		if v, ok := sp["Restart"].(string); ok {
			out.Restart = v
		}
		// ExecStart is a(sasbttttuii): path, argv, ...
		if v, ok := sp["ExecStart"].([][]any); ok {
			for _, e := range v {
				if len(e) > 1 {
					if argv, ok := e[1].([]string); ok {
						out.ExecStart = append(out.ExecStart, strings.Join(argv, " "))
					}
				}
			}
		}
	}
	return out, nil
}
