package workerd

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

// Volume is the app's workerd state volume.
func Volume(app string) string { return "homeflare-workerd-" + app }

// stateScript prints workerd's version, then one "store <dir> <bytes>
// <objects>" line per directory of the data dir: an object is a SQLite
// database (a Durable Object, or a D1 database) or an R2 object's file.
const stateScript = `workerd --version 2>/dev/null | head -1
cd /var/lib/workerd 2>/dev/null || exit 0
for d in */; do
  d=${d%/}
  b=$(du -sb "$d" | cut -f1)
  if [ "$d" = r2 ]; then
    n=$(find r2/objects -type f 2>/dev/null | wc -l)
  else
    n=$(find "$d" -name '*.sqlite' ! -name metadata.sqlite | wc -l)
  fi
  echo "store $d $b $n"
done`

var _ runtime.StateInspector = (*Runtime)(nil)

// InspectState reads the app's data directory in its running container.
func (r *Runtime) InspectState(ctx context.Context, app string) (runtime.LocalState, error) {
	st := runtime.LocalState{Volume: Volume(app), Stores: []runtime.Store{}}
	if r.Exec == nil {
		return st, fmt.Errorf("local state: %w", ErrUnsupported)
	}
	stdout, stderr, code, err := r.Exec(ctx, Container(app), []string{"sh", "-c", stateScript})
	if err != nil {
		return st, err
	}
	if code != 0 {
		return st, fmt.Errorf("read workerd's state (exit %d): %s", code, strings.TrimSpace(string(stderr)))
	}
	return parseState(app, st, stdout), nil
}

func parseState(app string, st runtime.LocalState, out []byte) runtime.LocalState {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		f := strings.Fields(line)
		if len(f) == 4 && f[0] == "store" {
			b, _ := strconv.ParseInt(f[2], 10, 64)
			n, _ := strconv.Atoi(f[3])
			s := runtime.Store{Name: f[1], Bytes: b, Objects: n}
			switch {
			case s.Name == "d1" || s.Name == "kv" || s.Name == "r2" || s.Name == "cache":
				s.Kind = s.Name
			case strings.HasPrefix(s.Name, app+"-"):
				s.Kind, s.Class = "durable_object", strings.TrimPrefix(s.Name, app+"-")
			default:
				s.Kind = "other"
			}
			st.Stores = append(st.Stores, s)
		} else if v, ok := strings.CutPrefix(line, "workerd "); ok && st.Version == "" {
			st.Version = v
		}
	}
	return st
}
