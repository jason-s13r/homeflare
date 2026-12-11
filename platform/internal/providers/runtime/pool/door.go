package pool

import "github.com/jason-s13r/homeflare/platform/internal/providers/runtime/door"

// The door (package door) in a pool: the pool's door.js holds its code,
// rewritten with the platform, so a newer door reaches apps deployed before
// it at the pool's next restart.
const (
	doorModule  = door.ModuleName
	doorLib     = door.LibName
	doorLibFile = "door.js"
	doorBinding = door.Binding
	doorPath    = door.Path
	doorJS      = door.Lib
)

var jsIdent = door.JSIdent

// DoorModule is the door for an app whose main module is main.
func DoorModule(main string, classes []DOClass) string {
	names := make([]string, len(classes))
	for i, c := range classes {
		names[i] = c.Name
	}
	return door.Module(main, names)
}
