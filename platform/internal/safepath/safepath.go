// Package safepath checks names before they become parts of file paths:
// pools, Workers, versions and builds are checked where they're accepted,
// and again here, where they reach the disk.
package safepath

import (
	"fmt"
	"path/filepath"
	"regexp"
)

// A name is one path element: letters, digits, '_', '-' and inner '.', not
// starting with '.', so never "..", a separator or empty.
var name = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

// Name reports whether s is safe as one path element.
func Name(s string) bool { return name.MatchString(s) }

// Join joins names under base, refusing any that isn't a single safe element.
func Join(base string, names ...string) (string, error) {
	for _, n := range names {
		if !name.MatchString(n) {
			return "", fmt.Errorf("%q can't be part of a file path", n)
		}
	}
	return filepath.Join(append([]string{base}, names...)...), nil
}
