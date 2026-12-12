package homeflare

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func registerQueues(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/queues", d.Require(auth.QueuesRead, h.listQueues))
	mux.HandleFunc("GET "+prefix+"/queues/{name}", d.Require(auth.QueuesRead, h.getQueue))
	mux.HandleFunc("GET "+prefix+"/queues/{name}/messages", d.Require(auth.QueuesRead, h.queueMessages))
	mux.HandleFunc("POST "+prefix+"/queues/{name}/{action}", d.Require(auth.QueuesEdit, h.queueAction))
}

// queueView is a queue with the Workers around it: the one that owns it (its
// data lives in that Worker's fleet), the ones that send to it, the consumer,
// and the queues that send it their dead letters.
type queueView struct {
	store.Queue
	Producers []queueBinding `json:"producers"`
	DLQFor    []string       `json:"dead_letter_queue_for"`
	// Fleet is the Worker whose fleet holds the queue's messages: its owner,
	// or for a dead-letter queue nobody owns, the Worker consuming a queue
	// that sends it its dead letters.
	Fleet string `json:"fleet,omitempty"`
	// Info is celld's state of the queue: backlog, stored rows, paused.
	Info      json.RawMessage `json:"info,omitempty"`
	InfoError string          `json:"info_error,omitempty"`
}

type queueBinding struct {
	App     string `json:"app"`
	Binding string `json:"binding"`
}

func queueViewOf(st store.State, q store.Queue) queueView {
	v := queueView{Queue: q, Producers: []queueBinding{}, DLQFor: []string{}}
	for _, a := range st.Apps {
		for _, b := range a.Bindings {
			if t, _ := b["type"].(string); t != "queue" {
				continue
			}
			if name, _ := b["queue_name"].(string); name == q.Name {
				binding, _ := b["name"].(string)
				v.Producers = append(v.Producers, queueBinding{App: a.Name, Binding: binding})
			}
		}
	}
	v.Fleet = q.App
	for _, other := range st.Queues {
		if other.Consumer != nil && other.Consumer.DeadLetterQueue == q.Name {
			v.DLQFor = append(v.DLQFor, other.Name)
			if v.Fleet == "" {
				v.Fleet = other.Consumer.Script
			}
		}
	}
	sort.Slice(v.Producers, func(i, j int) bool { return v.Producers[i].App < v.Producers[j].App })
	sort.Strings(v.DLQFor)
	return v
}

func (h *handlers) listQueues(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	out := []queueView{}
	h.d.Store.View(func(st store.State) {
		for _, q := range st.Queues {
			out = append(out, queueViewOf(st, q))
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if r.URL.Query().Get("info") == "true" {
		h.fillQueueInfo(r.Context(), out)
	}
	api.OK(w, http.StatusOK, out)
}

// fillQueueInfo asks celld for each queue's state, a few at a time.
func (h *handlers) fillQueueInfo(ctx context.Context, views []queueView) {
	qs, ok := h.d.Runtime.(runtime.Queues)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sem := make(chan struct{}, 4)
	done := make(chan struct{})
	for i := range views {
		go func(v *queueView) {
			sem <- struct{}{}
			defer func() { <-sem; done <- struct{}{} }()
			v.Info, v.InfoError = queueInfo(ctx, qs, *v)
		}(&views[i])
	}
	for range views {
		<-done
	}
}

func queueInfo(ctx context.Context, qs runtime.Queues, v queueView) (json.RawMessage, string) {
	if v.Fleet == "" {
		return nil, "no Worker sends to or consumes this queue yet"
	}
	info, err := qs.QueueOp(ctx, v.Fleet, v.Name, "info", 0)
	if errors.Is(err, runtime.ErrNotOffered) {
		return nil, "workerd pools don't report a queue's backlog yet; its messages are still delivered"
	}
	if err != nil {
		return nil, "the Worker's runtime has to be running to report it: " + err.Error()
	}
	return info, ""
}

func (h *handlers) findQueue(w http.ResponseWriter, r *http.Request) (queueView, bool) {
	var v queueView
	found := false
	h.d.Store.View(func(st store.State) {
		if q := st.FindQueue(r.PathValue("name")); q != nil {
			v, found = queueViewOf(st, *q), true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such queue")
	}
	return v, found
}

func (h *handlers) getQueue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	if qs, ok := h.d.Runtime.(runtime.Queues); ok {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		v.Info, v.InfoError = queueInfo(ctx, qs, v)
	}
	api.OK(w, http.StatusOK, v)
}

// queueMessages reads messages at the head of the queue without consuming
// them (celld's peek: up to 100).
func (h *handlers) queueMessages(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	h.queueOp(w, r, v, "peek", limit)
}

func (h *handlers) queueAction(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	switch action {
	case "pause", "resume", "purge", "redrive":
	default:
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such action: use pause, resume, purge or redrive")
		return
	}
	h.queueOp(w, r, v, action, 100)
}

func (h *handlers) queueOp(w http.ResponseWriter, r *http.Request, v queueView, op string, limit int) {
	qs, ok := h.d.Runtime.(runtime.Queues)
	if !ok {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "this runtime has no queue operations")
		return
	}
	if v.Fleet == "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "no Worker sends to or consumes this queue yet")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	out, err := qs.QueueOp(ctx, v.Fleet, v.Name, op, limit)
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, out)
}
