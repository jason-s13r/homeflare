package celld

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

var _ runtime.Storage = (*Runtime)(nil)

// celld's r2 and cell commands read the fleet bucket directly, so they work
// whether or not the app's runtime is running.

func (r *Runtime) run(ctx context.Context, stdin io.Reader, stdout io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, r.Bin, args...)
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := d1Error(stderr.String(), err)
		if strings.HasPrefix(msg, "no object ") {
			return fmt.Errorf("%w: %s", runtime.ErrNotFound, msg)
		}
		return errors.New(msg)
	}
	return nil
}

type celldObject struct {
	Key      string            `json:"key"`
	Size     int64             `json:"size"`
	ETag     string            `json:"etag"`
	Uploaded int64             `json:"uploaded"`
	HTTP     map[string]string `json:"http"`
	Custom   map[string]string `json:"custom"`
}

func (o celldObject) object() runtime.R2Object {
	return runtime.R2Object{
		Key: o.Key, Size: o.Size, ETag: strings.Trim(o.ETag, `"`), Uploaded: o.Uploaded,
		HTTPMetadata: o.HTTP, Custom: o.Custom,
	}
}

func (r *Runtime) R2List(ctx context.Context, app, bucket, prefix, after string, limit int) ([]runtime.R2Object, string, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	args := []string{"r2", "list", bucket, "--json", "--limit", strconv.Itoa(limit), "--bucket", r.BucketFor(app)}
	if prefix != "" {
		args = append(args, "--prefix", prefix)
	}
	if after != "" {
		args = append(args, "--after", after)
	}
	var out bytes.Buffer
	if err := r.run(ctx, nil, &out, args...); err != nil {
		return nil, "", err
	}
	objs := []runtime.R2Object{}
	dec := json.NewDecoder(&out)
	for dec.More() {
		var o celldObject
		if err := dec.Decode(&o); err != nil {
			return nil, "", fmt.Errorf("celld r2 list: unexpected output: %w", err)
		}
		objs = append(objs, o.object())
	}
	cursor := ""
	if len(objs) == limit {
		cursor = objs[len(objs)-1].Key
	}
	return objs, cursor, nil
}

func (r *Runtime) R2Head(ctx context.Context, app, bucket, key string) (runtime.R2Object, error) {
	var out bytes.Buffer
	if err := r.run(ctx, nil, &out, "r2", "head", bucket, key, "--json", "--bucket", r.BucketFor(app)); err != nil {
		return runtime.R2Object{}, err
	}
	var o celldObject
	if err := json.Unmarshal(out.Bytes(), &o); err != nil {
		return runtime.R2Object{}, fmt.Errorf("celld r2 head: unexpected output: %w", err)
	}
	return o.object(), nil
}

func (r *Runtime) R2Get(ctx context.Context, app, bucket, key string, w io.Writer) error {
	return r.run(ctx, nil, w, "r2", "get", bucket, key, "--bucket", r.BucketFor(app))
}

func (r *Runtime) R2Put(ctx context.Context, app, bucket, key string, body io.Reader, opts runtime.R2Put) error {
	args := []string{"r2", "put", bucket, key, "--pipe", "--bucket", r.BucketFor(app)}
	for flag, v := range map[string]string{
		"--content-type": opts.ContentType, "--content-language": opts.ContentLanguage,
		"--content-disposition": opts.ContentDisposition, "--content-encoding": opts.ContentEncoding,
		"--cache-control": opts.CacheControl,
	} {
		if v != "" {
			args = append(args, flag, v)
		}
	}
	if len(opts.Custom) > 0 {
		b, _ := json.Marshal(opts.Custom)
		args = append(args, "--metadata", string(b))
	}
	return r.run(ctx, body, io.Discard, args...)
}

func (r *Runtime) R2Delete(ctx context.Context, app, bucket string, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	args := append([]string{"r2", "delete", bucket}, keys...)
	return r.run(ctx, nil, io.Discard, append(args, "--bucket", r.BucketFor(app))...)
}

// Cells lists the app's Durable Object instances. celld's own cells (such as
// the cron scheduler, class ".cron") are left out.
func (r *Runtime) Cells(ctx context.Context, app string, limit int) ([]runtime.Cell, error) {
	if limit <= 0 {
		limit = 1000
	}
	var out bytes.Buffer
	if err := r.run(ctx, nil, &out, "cell", "list", "--json", "--limit", strconv.Itoa(limit), "--bucket", r.BucketFor(app)); err != nil {
		return nil, err
	}
	cells := []runtime.Cell{}
	dec := json.NewDecoder(&out)
	for dec.More() {
		var c runtime.Cell
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("celld cell list: unexpected output: %w", err)
		}
		if !strings.HasPrefix(c.Class, ".") {
			cells = append(cells, c)
		}
	}
	return cells, nil
}
