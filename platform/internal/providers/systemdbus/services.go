package systemdbus

import (
	"context"
	"sort"
	"strings"
)

// UserService is a service unit the user wrote (~/.config/systemd/user).
type UserService struct {
	Unit        string `json:"unit"`
	Description string `json:"description"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
}

// UserServices lists the user's own service units: ones whose unit file is
// in ~/.config/systemd/user. Units generated from Quadlet files and
// Homeflare's own are left out (containers are listed through Podman).
func UserServices(ctx context.Context) ([]UserService, error) {
	conn, err := Connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	units, err := conn.ListUnitsContext(ctx)
	if err != nil {
		return nil, err
	}
	out := []UserService{}
	for _, u := range units {
		if !strings.HasSuffix(u.Name, ".service") || strings.HasPrefix(u.Name, "homeflare") || u.LoadState != "loaded" {
			continue
		}
		p, err := conn.GetUnitPropertyContext(ctx, u.Name, "FragmentPath")
		if err != nil {
			continue
		}
		path := strings.Trim(p.Value.String(), `"`)
		if !strings.Contains(path, "/.config/systemd/user/") {
			continue
		}
		out = append(out, UserService{Unit: u.Name, Description: u.Description, ActiveState: u.ActiveState, SubState: u.SubState})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Unit < out[j].Unit })
	return out, nil
}
