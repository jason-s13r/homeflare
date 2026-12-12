package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A browser is one running browser process.
type browser interface {
	Addr() string          // its DevTools host:port
	Path() string          // its browser target's WebSocket path
	Done() <-chan struct{} // closed when it has exited
	Kill()
}

type launcher func() (browser, error)

const (
	defaultKeepAlive = 60 * time.Second
	maxKeepAlive     = 10 * time.Minute
	keepHistory      = 100
)

type session struct {
	ID        string
	App       string
	Start     time.Time
	KeepAlive time.Duration
	b         browser

	connID    string // set while a client is connected
	connStart time.Time
	last      time.Time // last DevTools traffic, connection or disconnection
	closed    bool      // the browser exited as its connection ended: closed by the client
}

// record is an ended session.
type record struct {
	SessionID       string `json:"sessionId"`
	App             string `json:"app"`
	StartTime       int64  `json:"startTime"`
	EndTime         int64  `json:"endTime"`
	CloseReason     int    `json:"closeReason"`
	CloseReasonText string `json:"closeReasonText"`
}

// Reasons a session ended.
const (
	closedByClient = 1
	closedIdle     = 2
	closedCrashed  = 3
)

var reasonText = map[int]string{closedByClient: "BrowserClosed", closedIdle: "BrowserIdleTimeout", closedCrashed: "BrowserExited"}

type server struct {
	max    int
	launch launcher
	now    func() time.Time

	mu       sync.Mutex
	sessions map[string]*session
	history  []record // newest last
	launched int
	failed   int
}

func newServer(max int, launch launcher) *server {
	return &server{max: max, launch: launch, now: time.Now, sessions: map[string]*session{}}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /v1/devtools/browser", s.acquire)
	mux.HandleFunc("GET /v1/devtools/browser", s.acquireAndConnect)
	mux.HandleFunc("GET /v1/devtools/browser/{id}", s.connect)
	mux.HandleFunc("GET /v1/sessions", s.listSessions)
	mux.HandleFunc("GET /v1/limits", s.limits)
	mux.HandleFunc("GET /v1/history", s.listHistory)
	mux.HandleFunc("GET /stats", s.stats)
	return mux
}

func app(r *http.Request) string { return r.Header.Get("X-Homeflare-App") }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// start launches a browser for the app's new session.
func (s *server) start(r *http.Request) (*session, int, error) {
	a := app(r)
	if a == "" {
		return nil, http.StatusBadRequest, fmt.Errorf("no X-Homeflare-App: sessions are opened through a Worker's browser binding")
	}
	keep := defaultKeepAlive
	if v := r.URL.Query().Get("keep_alive"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms < 0 {
			return nil, http.StatusBadRequest, fmt.Errorf("keep_alive must be milliseconds")
		}
		if ms > 0 {
			keep = min(time.Duration(ms)*time.Millisecond, maxKeepAlive)
		}
	}
	s.reapOnce()
	s.mu.Lock()
	if len(s.sessions) >= s.max {
		s.mu.Unlock()
		return nil, http.StatusTooManyRequests, fmt.Errorf("all %d of Homeflare's browsers are in use; close one or try again soon", s.max)
	}
	// Hold the slot while the browser starts.
	id := newID()
	now := s.now()
	sess := &session{ID: id, App: a, Start: now, KeepAlive: keep, last: now}
	s.sessions[id] = sess
	s.mu.Unlock()

	b, err := s.launch()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		delete(s.sessions, id)
		s.failed++
		log.Printf("launch for %s: %v", a, err)
		return nil, http.StatusInternalServerError, fmt.Errorf("the browser didn't start: %v", err)
	}
	s.launched++
	sess.b = b
	sess.last = s.now()
	log.Printf("session %s for %s (keep_alive %s)", id, a, keep)
	return sess, 0, nil
}

func (s *server) acquire(w http.ResponseWriter, r *http.Request) {
	sess, status, err := s.start(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, map[string]string{"sessionId": sess.ID})
}

func (s *server) acquireAndConnect(w http.ResponseWriter, r *http.Request) {
	if !upgrade(r) {
		http.Error(w, "a new session is POST /v1/devtools/browser, or a WebSocket to it", http.StatusBadRequest)
		return
	}
	sess, status, err := s.start(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	s.proxy(w, r, sess)
}

func upgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func (s *server) connect(w http.ResponseWriter, r *http.Request) {
	if !upgrade(r) {
		http.Error(w, "connect to a session with a WebSocket", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	sess := s.sessions[r.PathValue("id")]
	s.mu.Unlock()
	if sess == nil || sess.App != app(r) || sess.b == nil {
		http.Error(w, "there's no session "+r.PathValue("id"), http.StatusNotFound)
		return
	}
	s.proxy(w, r, sess)
}

// proxy joins the client's WebSocket to the browser's DevTools socket: the
// handshake goes to the browser, then bytes pass both ways untouched.
func (s *server) proxy(w http.ResponseWriter, r *http.Request, sess *session) {
	s.mu.Lock()
	if sess.connID != "" {
		s.mu.Unlock()
		http.Error(w, "the session "+sess.ID+" already has a connection", http.StatusConflict)
		return
	}
	connID := newID()
	sess.connID, sess.connStart, sess.last = connID, s.now(), s.now()
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		if sess.connID == connID {
			sess.connID, sess.last = "", s.now()
		}
		s.mu.Unlock()
	}
	defer release()

	up, err := net.DialTimeout("tcp", sess.b.Addr(), 10*time.Second)
	if err != nil {
		http.Error(w, "the browser can't be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer up.Close()
	var hs strings.Builder
	fmt.Fprintf(&hs, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n", sess.b.Path(), sess.b.Addr())
	for _, h := range []string{"Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol"} {
		if v := r.Header.Get(h); v != "" {
			fmt.Fprintf(&hs, "%s: %s\r\n", h, v)
		}
	}
	hs.WriteString("\r\n")
	if _, err := io.WriteString(up, hs.String()); err != nil {
		http.Error(w, "the browser can't be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	br := bufio.NewReader(up)
	res, err := http.ReadResponse(br, r)
	if err != nil {
		http.Error(w, "the browser didn't answer: "+err.Error(), http.StatusBadGateway)
		return
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		http.Error(w, "the browser refused the connection: "+res.Status, http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "can't take over the connection", http.StatusInternalServerError)
		return
	}
	client, cbuf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	var head strings.Builder
	head.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	for k, vs := range res.Header {
		for _, v := range vs {
			fmt.Fprintf(&head, "%s: %s\r\n", k, v)
		}
	}
	head.WriteString("\r\n")
	if _, err := io.WriteString(client, head.String()); err != nil {
		return
	}
	touch := func() {
		s.mu.Lock()
		sess.last = s.now()
		s.mu.Unlock()
	}
	done := make(chan struct{}, 2)
	clientClosed := make(chan struct{})
	var once sync.Once
	watch := &closeWatcher{w: activity{up, touch}, onClose: func() { once.Do(func() { close(clientClosed) }) }}
	go func() {
		_, _ = io.Copy(watch, cbuf) // client -> browser (with what it already sent)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(activity{client, touch}, br) // browser -> client
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-sess.b.Done():
	case <-clientClosed:
		// Let the browser's Close answer through, then hang up.
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
	// The session is free to join again; a client's Browser.close ends
	// the connection and then the browser.
	client.Close()
	up.Close()
	release()
	select {
	case <-sess.b.Done():
		s.mu.Lock()
		sess.closed = true
		s.mu.Unlock()
	case <-time.After(2 * time.Second):
	}
}

// activity is a writer that notes traffic.
type activity struct {
	w     io.Writer
	touch func()
}

func (a activity) Write(p []byte) (int, error) {
	a.touch()
	return a.w.Write(p)
}

// reap ends sessions whose browser exited or went idle.
func (s *server) reap(every time.Duration) {
	for range time.Tick(every) {
		s.reapOnce()
	}
}

func (s *server) reapOnce() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, sess := range s.sessions {
		if sess.b == nil {
			continue // starting
		}
		reason := 0
		select {
		case <-sess.b.Done():
			reason = closedCrashed
			if sess.closed {
				reason = closedByClient
			}
		default:
			if now.Sub(sess.last) > sess.KeepAlive {
				reason = closedIdle
				sess.b.Kill()
			}
		}
		if reason == 0 {
			continue
		}
		delete(s.sessions, id)
		s.history = append(s.history, record{
			SessionID: id, App: sess.App, StartTime: sess.Start.UnixMilli(), EndTime: now.UnixMilli(),
			CloseReason: reason, CloseReasonText: reasonText[reason],
		})
		if len(s.history) > keepHistory {
			s.history = s.history[len(s.history)-keepHistory:]
		}
		log.Printf("session %s for %s ended: %s", id, sess.App, reasonText[reason])
	}
}

type sessionInfo struct {
	SessionID           string `json:"sessionId"`
	StartTime           int64  `json:"startTime"`
	ConnectionID        string `json:"connectionId,omitempty"`
	ConnectionStartTime int64  `json:"connectionStartTime,omitempty"`
}

func info(sess *session) sessionInfo {
	i := sessionInfo{SessionID: sess.ID, StartTime: sess.Start.UnixMilli()}
	if sess.connID != "" {
		i.ConnectionID, i.ConnectionStartTime = sess.connID, sess.connStart.UnixMilli()
	}
	return i
}

func (s *server) mine(a string) []*session {
	var out []*session
	for _, sess := range s.sessions {
		if sess.App == a && sess.b != nil {
			out = append(out, sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

func (s *server) listSessions(w http.ResponseWriter, r *http.Request) {
	s.reapOnce()
	s.mu.Lock()
	list := []sessionInfo{}
	for _, sess := range s.mine(app(r)) {
		list = append(list, info(sess))
	}
	s.mu.Unlock()
	writeJSON(w, map[string]any{"sessions": list})
}

func (s *server) limits(w http.ResponseWriter, r *http.Request) {
	s.reapOnce()
	s.mu.Lock()
	active := []map[string]string{}
	for _, sess := range s.mine(app(r)) {
		active = append(active, map[string]string{"id": sess.ID})
	}
	free := max(0, s.max-len(s.sessions))
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"activeSessions": active, "maxConcurrentSessions": s.max,
		"allowedBrowserAcquisitions": free, "timeUntilNextAllowedBrowserAcquisition": 0,
	})
}

func (s *server) listHistory(w http.ResponseWriter, r *http.Request) {
	a := app(r)
	s.mu.Lock()
	list := []record{}
	for i := len(s.history) - 1; i >= 0; i-- {
		if s.history[i].App == a {
			list = append(list, s.history[i])
		}
	}
	s.mu.Unlock()
	writeJSON(w, map[string]any{"history": list})
}

// stats are every Worker's sessions, for the Dashboard.
func (s *server) stats(w http.ResponseWriter, _ *http.Request) {
	s.reapOnce()
	type active struct {
		sessionInfo
		App         string `json:"app"`
		KeepAliveMS int64  `json:"keepAliveMs"`
		LastActive  int64  `json:"lastActive"`
	}
	s.mu.Lock()
	out := struct {
		Max      int      `json:"maxConcurrentSessions"`
		Launched int      `json:"launched"`
		Failed   int      `json:"failed"`
		Active   []active `json:"active"`
		History  []record `json:"history"`
	}{Max: s.max, Launched: s.launched, Failed: s.failed, Active: []active{}, History: []record{}}
	for _, sess := range s.sessions {
		if sess.b != nil {
			out.Active = append(out.Active, active{info(sess), sess.App, sess.KeepAlive.Milliseconds(), sess.last.UnixMilli()})
		}
	}
	for i := len(s.history) - 1; i >= 0; i-- {
		out.History = append(out.History, s.history[i])
	}
	s.mu.Unlock()
	sort.Slice(out.Active, func(i, j int) bool { return out.Active[i].StartTime < out.Active[j].StartTime })
	writeJSON(w, out)
}
