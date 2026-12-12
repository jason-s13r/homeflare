package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBrowser accepts one WebSocket handshake on /devtools/browser/x and
// then echoes bytes.
type fakeBrowser struct {
	ln     net.Listener
	done   chan struct{}
	once   sync.Once
	killed bool
}

func newFake(t *testing.T) *fakeBrowser {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeBrowser{ln: ln, done: make(chan struct{})}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.URL.Path != "/devtools/browser/x" || req.Header.Get("Sec-WebSocket-Key") != "k" {
					_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n")
					return
				}
				_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: a\r\n\r\n")
				_, _ = io.Copy(c, br)
			}()
		}
	}()
	return f
}

func (f *fakeBrowser) Addr() string          { return f.ln.Addr().String() }
func (f *fakeBrowser) Path() string          { return "/devtools/browser/x" }
func (f *fakeBrowser) Done() <-chan struct{} { return f.done }
func (f *fakeBrowser) Kill() {
	f.once.Do(func() { f.killed = true; f.ln.Close(); close(f.done) })
}

func setup(t *testing.T, max int) (*server, *httptest.Server, *[]*fakeBrowser) {
	var fakes []*fakeBrowser
	s := newServer(max, func() (browser, error) {
		f := newFake(t)
		fakes = append(fakes, f)
		return f, nil
	})
	ts := httptest.NewServer(s.routes())
	t.Cleanup(ts.Close)
	return s, ts, &fakes
}

func call(t *testing.T, ts *httptest.Server, method, path, app string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, nil)
	if app != "" {
		req.Header.Set("X-Homeflare-App", app)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func acquire(t *testing.T, ts *httptest.Server, app string) string {
	t.Helper()
	code, body := call(t, ts, "POST", "/v1/devtools/browser?keep_alive=2000", app)
	if code != 200 {
		t.Fatalf("acquire: %d %s", code, body)
	}
	var r struct{ SessionID string }
	_ = json.Unmarshal([]byte(body), &r)
	return r.SessionID
}

// dial opens the session's WebSocket and returns the connection after the
// handshake.
func dial(t *testing.T, ts *httptest.Server, id, app string) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "GET /v1/devtools/browser/"+id+" HTTP/1.1\r\nHost: fake.host\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: k\r\nSec-WebSocket-Version: 13\r\nX-Homeflare-App: "+app+"\r\n\r\n")
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, br, res.StatusCode
}

func TestSessionProxiesDevTools(t *testing.T) {
	_, ts, _ := setup(t, 2)
	id := acquire(t, ts, "shop")
	c, br, code := dial(t, ts, id, "shop")
	defer c.Close()
	if code != 101 {
		t.Fatalf("handshake: %d", code)
	}
	_, _ = io.WriteString(c, "frame bytes")
	buf := make([]byte, 11)
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "frame bytes" {
		t.Fatalf("echo %q %v", buf, err)
	}
	// One connection at a time.
	if _, _, code := dial(t, ts, id, "shop"); code != http.StatusConflict {
		t.Errorf("second connection: %d", code)
	}
	// Another Worker can't see or join it.
	if _, _, code := dial(t, ts, id, "blog"); code != http.StatusNotFound {
		t.Errorf("other app: %d", code)
	}
	if _, body := call(t, ts, "GET", "/v1/sessions", "blog"); !strings.Contains(body, `"sessions":[]`) {
		t.Errorf("blog's sessions: %s", body)
	}
	if _, body := call(t, ts, "GET", "/v1/sessions", "shop"); !strings.Contains(body, id) || !strings.Contains(body, "connectionId") {
		t.Errorf("shop's sessions: %s", body)
	}
}

func TestLimitAndIdle(t *testing.T) {
	s, ts, fakes := setup(t, 1)
	now := time.Now()
	s.now = func() time.Time { return now }
	id := acquire(t, ts, "shop")
	if code, body := call(t, ts, "POST", "/v1/devtools/browser", "shop"); code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d %s", code, body)
	}
	if _, body := call(t, ts, "GET", "/v1/limits", "shop"); !strings.Contains(body, `"allowedBrowserAcquisitions":0`) {
		t.Errorf("limits: %s", body)
	}
	now = now.Add(3 * time.Second) // past keep_alive=2000
	s.reapOnce()
	if !(*fakes)[0].killed {
		t.Error("idle browser not killed")
	}
	if _, body := call(t, ts, "GET", "/v1/history", "shop"); !strings.Contains(body, id) || !strings.Contains(body, "BrowserIdleTimeout") {
		t.Errorf("history: %s", body)
	}
	if id2 := acquire(t, ts, "shop"); id2 == id {
		t.Error("same id")
	}
}

func TestNeedsApp(t *testing.T) {
	_, ts, _ := setup(t, 1)
	if code, _ := call(t, ts, "POST", "/v1/devtools/browser", ""); code != http.StatusBadRequest {
		t.Errorf("no app: %d", code)
	}
}

// A browser that exits as its client disconnects was closed by the client.
func TestClosedByClient(t *testing.T) {
	s, ts, fakes := setup(t, 1)
	id := acquire(t, ts, "shop")
	c, _, _ := dial(t, ts, id, "shop")
	(*fakes)[0].Kill() // as Browser.close: the browser exits, the socket closes
	c.Close()
	time.Sleep(100 * time.Millisecond)
	s.reapOnce()
	if _, body := call(t, ts, "GET", "/v1/history", "shop"); !strings.Contains(body, "BrowserClosed") {
		t.Errorf("history: %s", body)
	}
	if _, body := call(t, ts, "GET", "/v1/limits", "shop"); !strings.Contains(body, `"allowedBrowserAcquisitions":1`) {
		t.Errorf("limits: %s", body)
	}
}
