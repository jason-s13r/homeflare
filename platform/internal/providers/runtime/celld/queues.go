package celld

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

var _ runtime.Queues = (*Runtime)(nil)

// QueueOp runs `celld queue <op>` against the fleet of the Worker that owns
// the queue. It goes through a running node: the queue is a cell there.
func (r *Runtime) QueueOp(ctx context.Context, app, queue, op string, limit int) (json.RawMessage, error) {
	switch op {
	case "info", "peek", "pause", "resume", "purge", "redrive":
	default:
		return nil, fmt.Errorf("unknown queue operation %q", op)
	}
	args := []string{"queue", op, queue, "--json", "--bucket", r.BucketFor(app)}
	if limit > 0 && (op == "peek" || op == "redrive") {
		args = append(args, "--limit", strconv.Itoa(limit))
	}
	if op == "purge" {
		args = append(args, "--force")
	}
	var out bytes.Buffer
	if err := r.run(ctx, nil, &out, args...); err != nil {
		return nil, err
	}
	raw := bytes.TrimSpace(out.Bytes())
	if !json.Valid(raw) {
		return nil, fmt.Errorf("celld queue %s: unexpected output", op)
	}
	return raw, nil
}
