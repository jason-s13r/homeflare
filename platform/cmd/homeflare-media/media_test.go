package main

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func intp(v int) *int    { return &v }
func boolp(v bool) *bool { return &v }

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want string // error substring, or "" for valid
	}{
		{"defaults to video", Request{}, ""},
		{"frame", Request{Output: Output{Mode: "frame", Time: "2s", Format: "png"}}, ""},
		{"frame jpeg alias", Request{Output: Output{Mode: "frame", Format: "jpeg"}}, ""},
		{"bad mode", Request{Output: Output{Mode: "gif"}}, "mode"},
		{"width too small", Request{Transform: Transform{Width: intp(5)}}, "width"},
		{"height too big", Request{Transform: Transform{Height: intp(2001)}}, "height"},
		{"bad fit", Request{Transform: Transform{Fit: "stretch"}}, "fit"},
		{"bad time", Request{Output: Output{Time: "five"}}, "time"},
		{"duration over 60s", Request{Output: Output{Duration: "61s"}}, "duration"},
		{"frame with duration", Request{Output: Output{Mode: "frame", Duration: "1s"}}, "no duration"},
		{"frame gif", Request{Output: Output{Mode: "frame", Format: "gif"}}, "format"},
		{"video with format", Request{Output: Output{Format: "webm"}}, "no format"},
		{"audio with width", Request{Transform: Transform{Width: intp(100)}, Output: Output{Mode: "audio"}}, "no width"},
		{"imageCount on video", Request{Output: Output{ImageCount: intp(4)}}, "imageCount"},
		{"imageCount 0", Request{Output: Output{Mode: "spritesheet", ImageCount: intp(0)}}, "imageCount"},
		{"audio flag on frame", Request{Output: Output{Mode: "frame", Audio: boolp(false)}}, "audio"},
	}
	for _, c := range cases {
		_, err := c.req.Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Message, c.want)):
			t.Errorf("%s: err = %v, want it to mention %q", c.name, err, c.want)
		}
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]float64{"5s": 5, "1.5s": 1.5, "500ms": 0.5, "2m": 120, "1h": 3600} {
		got, err := parseDuration("time", in)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", in, got, err, want)
		}
	}
}

func TestScaleFilter(t *testing.T) {
	cases := map[string]Job{
		"":                       {},
		"scale=640:-2":           {Width: 640, Fit: "contain"},
		"scale=-2:'min(360,ih)'": {Height: 360, Fit: "scale-down"},
		"scale=1280:720:force_original_aspect_ratio=decrease":             {Width: 1280, Height: 720, Fit: "contain"},
		"scale=100:100:force_original_aspect_ratio=increase,crop=100:100": {Width: 100, Height: 100, Fit: "cover"},
	}
	for want, j := range cases {
		if got := j.scaleFilter(); got != want {
			t.Errorf("%+v: %q, want %q", j, got, want)
		}
	}
}

func TestLength(t *testing.T) {
	if got := (Job{}).Length(12); got != 12 {
		t.Errorf("to the end = %v", got)
	}
	if got := (Job{Start: 10}).Length(100); got != 60 {
		t.Errorf("capped = %v", got)
	}
	if got := (Job{Duration: 3}).Length(100); got != 3 {
		t.Errorf("requested = %v", got)
	}
}

// The rest run real ffmpeg on a generated clip.
func testClip(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg isn't installed")
	}
	path := filepath.Join(t.TempDir(), "clip.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=640x360:rate=25:duration=4",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=4",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make clip: %v: %s", err, out)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func post(t *testing.T, h http.Handler, body []byte, req Request) *httptest.ResponseRecorder {
	t.Helper()
	header, _ := json.Marshal(req)
	r := httptest.NewRequest("POST", "/transform", bytes.NewReader(body))
	r.Header.Set("x-media-transform", string(header))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func testServer() *server {
	return &server{maxInput: 64 << 20, slots: make(chan struct{}, 1), timeout: time.Minute, ffmpeg: "ffmpeg", ffprobe: "ffprobe", stats: newStats()}
}

func TestTransformOutputs(t *testing.T) {
	clip := testClip(t)
	h := testServer().routes()

	// palm's thumbnail: a frame at 1s, contained in 1280x720.
	w := post(t, h, clip, Request{Transform: Transform{Width: intp(1280), Height: intp(720), Fit: "contain"}, Output: Output{Mode: "frame", Time: "1s", Format: "jpg"}})
	if w.Code != 200 || w.Header().Get("content-type") != "image/jpeg" {
		t.Fatalf("frame: %d %s %s", w.Code, w.Header().Get("content-type"), w.Body.String())
	}
	img, _, err := image.Decode(w.Body)
	if err != nil {
		t.Fatalf("frame decode: %v", err)
	}
	// 640x360 contained in 1280x720 fills it (contain scales up).
	if b := img.Bounds(); b.Dx() != 1280 || b.Dy() != 720 {
		t.Errorf("frame size = %v", b)
	}

	w = post(t, h, clip, Request{Transform: Transform{Width: intp(100), Height: intp(100), Fit: "cover"}, Output: Output{Mode: "frame", Format: "png"}})
	if w.Code != 200 {
		t.Fatalf("cover: %d %s", w.Code, w.Body.String())
	}
	if img, _, err := image.Decode(w.Body); err != nil || img.Bounds().Dx() != 100 || img.Bounds().Dy() != 100 {
		t.Errorf("cover png: %v %v", err, img)
	}

	w = post(t, h, clip, Request{Transform: Transform{Width: intp(320)}, Output: Output{Mode: "video", Duration: "2s", Audio: boolp(false)}})
	if w.Code != 200 || w.Header().Get("content-type") != "video/mp4" || w.Body.Len() == 0 {
		t.Fatalf("video: %d %s", w.Code, w.Body.String())
	}

	w = post(t, h, clip, Request{Transform: Transform{Width: intp(160)}, Output: Output{Mode: "spritesheet", ImageCount: intp(4)}})
	if w.Code != 200 {
		t.Fatalf("spritesheet: %d %s", w.Code, w.Body.String())
	}
	if img, _, err := image.Decode(w.Body); err != nil || img.Bounds().Dx() != 320 {
		t.Errorf("spritesheet: %v %v (want a 2x2 grid of 160-wide frames)", err, img)
	}

	w = post(t, h, clip, Request{Output: Output{Mode: "audio", Time: "1s", Duration: "2s"}})
	if w.Code != 200 || w.Header().Get("content-type") != "audio/mp4" || w.Body.Len() == 0 {
		t.Fatalf("audio: %d %s", w.Code, w.Body.String())
	}
}

func TestTransformErrors(t *testing.T) {
	clip := testClip(t)
	h := testServer().routes()
	check := func(name string, w *httptest.ResponseRecorder, status, code int) {
		t.Helper()
		var e mediaError
		json.Unmarshal(w.Body.Bytes(), &e)
		if w.Code != status || e.Code != code {
			t.Errorf("%s: %d %+v, want %d code %d", name, w.Code, e, status, code)
		}
	}
	check("bad options", post(t, h, clip, Request{Output: Output{Mode: "gif"}}), 400, codeBadOptions)
	check("not media", post(t, h, []byte("hello"), Request{Output: Output{Mode: "frame"}}), 415, codeBadInput)
	check("past the end", post(t, h, clip, Request{Output: Output{Mode: "frame", Time: "30s"}}), 400, codeBadOptions)
	small := testServer()
	small.maxInput = 1024
	check("too large", post(t, small.routes(), clip, Request{Output: Output{Mode: "frame"}}), 413, codeTooLarge)
}

func TestStats(t *testing.T) {
	clip := testClip(t)
	srv := testServer()
	h := srv.routes()
	post(t, h, clip, Request{Output: Output{Mode: "frame"}})
	post(t, h, clip, Request{Output: Output{Mode: "gif"}})
	r := httptest.NewRequest("GET", "/stats", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out struct {
		Modes  map[string]modeStats `json:"modes"`
		Recent []jobRecord          `json:"recent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Modes["frame"].Jobs != 1 || out.Modes["frame"].BytesOut == 0 || out.Modes["gif"].Failures != 1 {
		t.Errorf("modes = %+v", out.Modes)
	}
	if len(out.Recent) != 2 || out.Recent[0].Code != codeBadOptions || out.Recent[1].Mode != "frame" {
		t.Errorf("recent = %+v", out.Recent)
	}
}
