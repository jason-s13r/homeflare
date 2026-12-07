// Package version is Homeflare's version: a release (0.1.0, tagged v0.1.0), or
// what git describes a build from elsewhere as (0.1.0-3-gabc1234, dev-abc1234).
// The image build sets it:
//
//	-ldflags "-X github.com/jason-s13r/homeflare/platform/internal/version.Version=0.1.0"
package version

// Version is "dev" in a build that didn't set it (go run, tests).
var Version = "dev"
