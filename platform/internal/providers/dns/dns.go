// Package dns defines the public DNS provider the platform manages records in.
// Cloudflare is the first implementation (dns/cloudflare).
package dns

import (
	"context"
	"errors"
)

// Record is a DNS record Homeflare manages.
type Record struct {
	Name    string
	Type    string // A, AAAA, CNAME
	Content string
	Proxied bool
}

// Ref identifies a record the provider created.
type Ref struct {
	ZoneID   string
	ZoneName string
	ID       string
}

// ErrConflict means a record with that name exists and Homeflare didn't create it.
var ErrConflict = errors.New("a DNS record with this name already exists and isn't managed by Homeflare")

// ErrNoZone means no zone in the account covers the hostname.
var ErrNoZone = errors.New("no zone in the DNS account covers this hostname")

type DNS interface {
	// Upsert creates or updates the record. prev is the record Homeflare
	// created last time, if any (it may be replaced, e.g. A → CNAME).
	Upsert(ctx context.Context, rec Record, prev *Ref) (Ref, error)
	Delete(ctx context.Context, ref Ref) error
}
