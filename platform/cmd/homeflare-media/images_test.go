package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// testImage makes a w×h PNG with ffmpeg.
func testImage(t *testing.T, w, h int, extra ...string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "in.png")
	args := append([]string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=" + strconv.Itoa(w) + "x" + strconv.Itoa(h) + ":d=1", "-frames:v", "1"}, extra...)
	if err := exec.Command("ffmpeg", append(args, out)...).Run(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	return b
}


// imagesRequest is a request as workerd's images-api sends it.
func imagesRequest(t *testing.T, path string, images [][]byte, fields map[string]string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i, img := range images {
		name := "image"
		if i > 0 {
			name = "draw_image"
		}
		fw, _ := mw.CreateFormFile(name, "blob")
		_, _ = fw.Write(img)
	}
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	r := httptest.NewRequest("POST", path, &buf)
	r.Header.Set("content-type", mw.FormDataContentType())
	return r
}

func imagesServer(t *testing.T) *server {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg isn't installed")
	}
	return &server{maxInput: 64 << 20, slots: make(chan struct{}, 2), timeout: time.Minute, ffmpeg: "ffmpeg", ffprobe: "ffprobe", stats: newStats()}
}

// dims probes an answer's image.
func dims(t *testing.T, s *server, body []byte) imageProbe {
	t.Helper()
	p := filepath.Join(t.TempDir(), "out")
	_ = os.WriteFile(p, body, 0o644)
	got, merr := s.probeImage(t.Context(), p)
	if merr != nil {
		t.Fatal(merr)
	}
	return got
}

func TestImagesInfo(t *testing.T) {
	s := imagesServer(t)
	rec := httptest.NewRecorder()
	img := testImage(t, 640, 480)
	s.routes().ServeHTTP(rec, imagesRequest(t, "/info", [][]byte{img}, nil))
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["format"] != "image/png" || got["width"] != 640.0 || got["height"] != 480.0 || got["file_size"] != float64(len(img)) {
		t.Fatalf("info: %d %s", rec.Code, rec.Body)
	}
}

func TestImagesTransforms(t *testing.T) {
	s := imagesServer(t)
	img := testImage(t, 640, 480)
	mark := testImage(t, 50, 50)
	for _, c := range []struct {
		name, transforms, format string
		images                   [][]byte
		w, h                     int
		ct                       string
	}{
		{"scale-down", `[{"imageIndex":0,"width":100}]`, "image/png", nil, 100, 75, "image/png"},
		{"no enlarging", `[{"imageIndex":0,"width":2000,"height":2000}]`, "image/png", nil, 640, 480, "image/png"},
		{"cover", `[{"imageIndex":0,"width":100,"height":100,"fit":"cover","gravity":"left"}]`, "image/jpeg", nil, 100, 100, "image/jpeg"},
		{"crop smaller", `[{"imageIndex":0,"width":1000,"height":100,"fit":"crop"}]`, "image/png", nil, 640, 100, "image/png"},
		{"pad", `[{"imageIndex":0,"width":200,"height":100,"fit":"pad","background":"#ff0000"}]`, "image/webp", nil, 200, 100, "image/webp"},
		{"rotate and border", `[{"imageIndex":0,"rotate":90,"border":{"color":"black","width":5},"blur":3,"brightness":1.2,"contrast":1.1,"saturation":0.5}]`, "image/png", nil, 490, 650, "image/png"},
		{"trim", `[{"imageIndex":0,"trim":{"top":10,"left":20,"right":20,"bottom":10}}]`, "image/png", nil, 600, 460, "image/png"},
		{"avif", `[{"imageIndex":0,"width":64,"height":64,"fit":"squeeze"}]`, "image/avif", nil, 64, 64, "image/avif"},
		{"gif", `[]`, "image/gif", nil, 640, 480, "image/gif"},
		{"draw", `[{"imageIndex":1,"width":40},{"drawImageIndex":1,"targetImageIndex":0,"opacity":0.5,"bottom":10,"right":10}]`, "image/png", [][]byte{img, mark}, 640, 480, "image/png"},
	} {
		t.Run(c.name, func(t *testing.T) {
			images := c.images
			if images == nil {
				images = [][]byte{img}
			}
			rec := httptest.NewRecorder()
			s.routes().ServeHTTP(rec, imagesRequest(t, "/transform", images, map[string]string{"transforms": c.transforms, "output_format": c.format}))
			if rec.Code != 200 {
				t.Fatalf("%d %s %s", rec.Code, rec.Header().Get("cf-images-binding"), rec.Body)
			}
			if ct := rec.Header().Get("content-type"); ct != c.ct {
				t.Errorf("content-type %s", ct)
			}
			if p := dims(t, s, rec.Body.Bytes()); p.Width != c.w || p.Height != c.h {
				t.Errorf("got %d×%d, want %d×%d", p.Width, p.Height, c.w, c.h)
			}
		})
	}
}

func TestImagesErrors(t *testing.T) {
	s := imagesServer(t)
	img := testImage(t, 64, 64)
	for _, c := range []struct {
		name   string
		images [][]byte
		fields map[string]string
		header string
	}{
		{"bad fit", [][]byte{img}, map[string]string{"transforms": `[{"imageIndex":0,"width":10,"height":10,"fit":"stretch"}]`, "output_format": "image/png"}, "err=9401"},
		{"bad format", [][]byte{img}, map[string]string{"output_format": "image/bmp"}, "err=9401"},
		{"not an image", [][]byte{[]byte("hello")}, map[string]string{"output_format": "image/png"}, "err=9412"},
		{"segment", [][]byte{img}, map[string]string{"transforms": `[{"imageIndex":0,"segment":"foreground"}]`, "output_format": "image/png"}, "err=9432"},
	} {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, imagesRequest(t, "/transform", c.images, c.fields))
		body, _ := io.ReadAll(rec.Body)
		if rec.Header().Get("cf-images-binding") != c.header || !bytes.HasPrefix(body, []byte("ERROR 94")) {
			t.Errorf("%s: %d %q %s", c.name, rec.Code, rec.Header().Get("cf-images-binding"), body)
		}
	}
}

func TestImagesAnimation(t *testing.T) {
	s := imagesServer(t)
	gif := filepath.Join(t.TempDir(), "in.gif")
	if err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=80x60:d=1:r=5", gif).Run(); err != nil {
		t.Fatal(err)
	}
	in, _ := os.ReadFile(gif)
	for anim, want := range map[string]bool{"true": true, "false": false} {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, imagesRequest(t, "/transform", [][]byte{in}, map[string]string{"output_format": "image/webp", "anim": anim}))
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		moving := bytes.Contains(rec.Body.Bytes(), []byte("ANIM"))
		if moving != want {
			t.Errorf("anim=%s: animated %v", anim, moving)
		}
	}
}
