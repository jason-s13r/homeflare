package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// Router sends each app's calls to its runtime: Of names it ("" or
// Default's name for Default), Others holds the rest by name. It offers every
// optional interface; one the app's runtime lacks fails with ErrNotOffered.
type Router struct {
	DefaultName string
	Default     Runtime
	Others      map[string]Runtime
	Of          func(app string) string
}

// ErrNotOffered is returned for an operation the app's runtime doesn't offer.
var ErrNotOffered = fmt.Errorf("not supported by this app's runtime")

var (
	_ Runtime         = (*Router)(nil)
	_ Lifecycle       = (*Router)(nil)
	_ Storage         = (*Router)(nil)
	_ D1Files         = (*Router)(nil)
	_ KV              = (*Router)(nil)
	_ Queues          = (*Router)(nil)
	_ Diagnoser       = (*Router)(nil)
	_ FeatureReporter = (*Router)(nil)
	_ VersionReporter = (*Router)(nil)
)

// For is the app's runtime.
func (r *Router) For(app string) Runtime {
	if r.Of != nil {
		if name := r.Of(app); name != "" && name != r.DefaultName {
			if rt, ok := r.Others[name]; ok {
				return rt
			}
		}
	}
	return r.Default
}

// Named is the runtime called name, or nil.
func (r *Router) Named(name string) Runtime {
	if name == "" || name == r.DefaultName {
		return r.Default
	}
	return r.Others[name]
}

func notOffered(what string) error { return fmt.Errorf("%s: %w", what, ErrNotOffered) }

func (r *Router) Deploy(ctx context.Context, req DeployRequest) (DeployResult, error) {
	return r.For(req.App).Deploy(ctx, req)
}

func (r *Router) Ensure(ctx context.Context, app string) error { return r.For(app).Ensure(ctx, app) }

func (r *Router) Status(ctx context.Context, app string) (AppStatus, error) {
	return r.For(app).Status(ctx, app)
}

func (r *Router) D1Execute(ctx context.Context, req DeployRequest, database, sql string) ([]map[string]any, error) {
	return r.For(req.App).D1Execute(ctx, req, database, sql)
}

func (r *Router) lifecycle(app string) (Lifecycle, error) {
	if l, ok := r.For(app).(Lifecycle); ok {
		return l, nil
	}
	return nil, notOffered("stopping or removing the runtime")
}

func (r *Router) Stop(ctx context.Context, app string) error {
	l, err := r.lifecycle(app)
	if err != nil {
		return err
	}
	return l.Stop(ctx, app)
}

func (r *Router) Restart(ctx context.Context, app string) error {
	l, err := r.lifecycle(app)
	if err != nil {
		return err
	}
	return l.Restart(ctx, app)
}

func (r *Router) Remove(ctx context.Context, app string) error {
	l, err := r.lifecycle(app)
	if err != nil {
		return err
	}
	return l.Remove(ctx, app)
}

func (r *Router) DeleteData(ctx context.Context, app string) (int, error) {
	l, err := r.lifecycle(app)
	if err != nil {
		return 0, err
	}
	return l.DeleteData(ctx, app)
}

func (r *Router) storage(app string) (Storage, error) {
	if s, ok := r.For(app).(Storage); ok {
		return s, nil
	}
	return nil, notOffered("browsing R2 and Durable Objects")
}

func (r *Router) R2List(ctx context.Context, app, bucket, prefix, after string, limit int) ([]R2Object, string, error) {
	s, err := r.storage(app)
	if err != nil {
		return nil, "", err
	}
	return s.R2List(ctx, app, bucket, prefix, after, limit)
}

func (r *Router) R2Head(ctx context.Context, app, bucket, key string) (R2Object, error) {
	s, err := r.storage(app)
	if err != nil {
		return R2Object{}, err
	}
	return s.R2Head(ctx, app, bucket, key)
}

func (r *Router) R2Get(ctx context.Context, app, bucket, key string, w io.Writer) error {
	s, err := r.storage(app)
	if err != nil {
		return err
	}
	return s.R2Get(ctx, app, bucket, key, w)
}

func (r *Router) R2Put(ctx context.Context, app, bucket, key string, body io.Reader, opts R2Put) error {
	s, err := r.storage(app)
	if err != nil {
		return err
	}
	return s.R2Put(ctx, app, bucket, key, body, opts)
}

func (r *Router) R2Delete(ctx context.Context, app, bucket string, keys ...string) error {
	s, err := r.storage(app)
	if err != nil {
		return err
	}
	return s.R2Delete(ctx, app, bucket, keys...)
}

// CellLister lists Durable Objects, for a runtime that browses nothing else.
type CellLister interface {
	Cells(ctx context.Context, app string, limit int) ([]Cell, error)
}

func (r *Router) Cells(ctx context.Context, app string, limit int) ([]Cell, error) {
	if c, ok := r.For(app).(CellLister); ok {
		return c.Cells(ctx, app, limit)
	}
	s, err := r.storage(app)
	if err != nil {
		return nil, err
	}
	return s.Cells(ctx, app, limit)
}

func (r *Router) D1ExecuteFile(ctx context.Context, req DeployRequest, database, path string) ([]map[string]any, error) {
	f, ok := r.For(req.App).(D1Files)
	if !ok {
		return nil, notOffered("D1 imports")
	}
	return f.D1ExecuteFile(ctx, req, database, path)
}

func (r *Router) kv(app string) (KV, error) {
	if k, ok := r.For(app).(KV); ok {
		return k, nil
	}
	return nil, notOffered("KV from outside the Worker")
}

func (r *Router) KVList(ctx context.Context, app, namespace, prefix, after string, limit int) ([]KVKey, string, error) {
	k, err := r.kv(app)
	if err != nil {
		return nil, "", err
	}
	return k.KVList(ctx, app, namespace, prefix, after, limit)
}

func (r *Router) KVGet(ctx context.Context, app, namespace, key string, w io.Writer) error {
	k, err := r.kv(app)
	if err != nil {
		return err
	}
	return k.KVGet(ctx, app, namespace, key, w)
}

func (r *Router) KVPut(ctx context.Context, app, namespace string, puts []KVPut) error {
	k, err := r.kv(app)
	if err != nil {
		return err
	}
	return k.KVPut(ctx, app, namespace, puts)
}

func (r *Router) KVDelete(ctx context.Context, app, namespace string, keys ...string) error {
	k, err := r.kv(app)
	if err != nil {
		return err
	}
	return k.KVDelete(ctx, app, namespace, keys...)
}

func (r *Router) QueueOp(ctx context.Context, app, queue, op string, limit int) (json.RawMessage, error) {
	q, ok := r.For(app).(Queues)
	if !ok {
		return nil, notOffered("queue operations")
	}
	return q.QueueOp(ctx, app, queue, op, limit)
}

func (r *Router) Diagnose(ctx context.Context, app string) ([]Check, []Node, error) {
	d, ok := r.For(app).(Diagnoser)
	if !ok {
		return nil, nil, notOffered("diagnosis")
	}
	return d.Diagnose(ctx, app)
}

// RuntimeFeatures and RuntimeVersion describe the default runtime.
func (r *Router) RuntimeFeatures() []string {
	if f, ok := r.Default.(FeatureReporter); ok {
		return f.RuntimeFeatures()
	}
	return nil
}

func (r *Router) RuntimeVersion() string {
	if v, ok := r.Default.(VersionReporter); ok {
		return v.RuntimeVersion()
	}
	return ""
}

func (r *Router) InspectState(ctx context.Context, app string) (LocalState, error) {
	s, ok := r.For(app).(StateInspector)
	if !ok {
		return LocalState{}, notOffered("local state")
	}
	return s.InspectState(ctx, app)
}
