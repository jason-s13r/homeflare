// Package systemdbus connects to the user's systemd over the session bus.
package systemdbus

import (
	"context"
	"errors"
	"os"
	"strconv"

	sd "github.com/coreos/go-systemd/v22/dbus"
	"github.com/godbus/dbus/v5"
)

// Connect opens a connection to the user's systemd.
//
// D-Bus EXTERNAL auth sends a uid that must match the one the bus sees for
// the socket's peer. In a rootless container, root (uid 0 inside) is the host
// user, so the bus sees the host uid while os.Getuid() says 0. Set
// HOMEFLARE_HOST_UID (Quadlet: Environment=HOMEFLARE_HOST_UID=%U) to send the
// host uid instead.
func Connect(ctx context.Context) (*sd.Conn, error) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return nil, errors.New("Homeflare can't reach your systemd user bus: run install.sh again to give the platform DBUS_SESSION_BUS_ADDRESS")
	}
	uid := os.Getenv("HOMEFLARE_HOST_UID")
	if _, err := strconv.Atoi(uid); err != nil {
		uid = strconv.Itoa(os.Getuid())
	}
	return sd.NewConnection(func() (*dbus.Conn, error) {
		conn, err := dbus.SessionBusPrivate(dbus.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		if err := conn.Auth([]dbus.Auth{dbus.AuthExternal(uid)}); err != nil {
			conn.Close()
			return nil, err
		}
		if err := conn.Hello(); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	})
}
