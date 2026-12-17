// Command homeflare-media is Homeflare's media service: Cloudflare's Media
// Transformations (frames, clips, spritesheets and audio from a video) done
// by ffmpeg, for the `media` binding of a celld built with it
// (jason-s13r/celld) and of workerd pools. Runtimes reach it at
// CELLD_MEDIA_URL. It also answers Cloudflare Images' binding in workerd
// pools (images.go).
//
// POST /transform: the body is the input media; the x-media-transform header
// holds {"transform": {...}, "output": {...}}, the binding's arguments. The
// answer is the output with its content type, or a JSON {code, message}.
//
// Settings (environment):
//
//	HOMEFLARE_MEDIA_LISTEN        listen address (default :8080)
//	HOMEFLARE_MEDIA_MAX_INPUT_MB  largest input taken (default 1024)
//	HOMEFLARE_MEDIA_CONCURRENCY   ffmpeg jobs at once (default 2)
//	HOMEFLARE_MEDIA_TIMEOUT_S     longest job (default 300)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jason-s13r/homeflare/platform/internal/safepath"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type server struct {
	maxInput int64
	slots    chan struct{}
	timeout  time.Duration
	ffmpeg   string
	ffprobe  string
	stats    *stats
}

func envInt(name string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return fallback
}

func main() {
	s := &server{
		maxInput: int64(envInt("HOMEFLARE_MEDIA_MAX_INPUT_MB", 1024)) << 20,
		slots:    make(chan struct{}, envInt("HOMEFLARE_MEDIA_CONCURRENCY", 2)),
		timeout:  time.Duration(envInt("HOMEFLARE_MEDIA_TIMEOUT_S", 300)) * time.Second,
		ffmpeg:   "ffmpeg",
		ffprobe:  "ffprobe",
		stats:    newStats(),
	}
	addr := os.Getenv("HOMEFLARE_MEDIA_LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	log.Printf("homeflare-media listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, s.routes()))
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /transform", func(w http.ResponseWriter, r *http.Request) {
		if isMultipart(r) {
			s.imagesTransform(w, r) // the Images binding (workerd's images-api)
			return
		}
		s.transform(w, r)
	})
	mux.HandleFunc("POST /info", s.imagesInfo)
	mux.HandleFunc("GET /stats", s.serveStats)
	return mux
}

func writeError(w http.ResponseWriter, e *mediaError) {
	if rw, ok := w.(*recordingWriter); ok {
		rw.rec.Code, rw.rec.Error = e.Code, e.Message
	}
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(e.Status)
	json.NewEncoder(w).Encode(e)
}

// transform does one job and records it in the stats.
func (s *server) transform(w http.ResponseWriter, r *http.Request) {
	if s.stats == nil {
		s.stats = newStats()
	}
	started := time.Now()
	rec := &jobRecord{At: started.UTC(), BytesIn: max(r.ContentLength, 0)}
	rw := &recordingWriter{ResponseWriter: w, rec: rec}
	s.stats.begin()
	s.doTransform(rw, r, rec)
	s.stats.end()
	rec.Ms = time.Since(started).Milliseconds()
	s.stats.record(*rec)
}

// recordingWriter notes the output's size, and the error a job ends with.
type recordingWriter struct {
	http.ResponseWriter
	rec    *jobRecord
	status int
}

func (rw *recordingWriter) WriteHeader(status int) {
	rw.status = status
	rw.ResponseWriter.WriteHeader(status)
}

func (rw *recordingWriter) Write(b []byte) (int, error) {
	if rw.status == 0 || rw.status == http.StatusOK {
		rw.rec.BytesOut += int64(len(b))
	}
	return rw.ResponseWriter.Write(b)
}

func (s *server) doTransform(w http.ResponseWriter, r *http.Request, rec *jobRecord) {
	var req Request
	if err := json.Unmarshal([]byte(r.Header.Get("x-media-transform")), &req); err != nil {
		writeError(w, badOptions("x-media-transform: %v", err))
		return
	}
	rec.Mode = req.Output.Mode
	job, verr := req.Validate()
	if verr != nil {
		writeError(w, verr)
		return
	}
	rec.Mode, rec.Format, rec.Width, rec.Height = job.Mode, job.Format, job.Width, job.Height
	if r.ContentLength > s.maxInput {
		writeError(w, &mediaError{Status: 413, Code: codeTooLarge, Message: fmt.Sprintf("the input is over %d MB", s.maxInput>>20)})
		return
	}

	dir, err := os.MkdirTemp("", "homeflare-media-*")
	if err != nil {
		writeError(w, &mediaError{Status: 500, Code: codeFailed, Message: err.Error()})
		return
	}
	defer os.RemoveAll(dir)

	// ffmpeg reads the input from a file: an MP4 with its index at the end
	// can't be read from a pipe.
	input := filepath.Join(dir, "input")
	if merr := s.saveInput(r.Body, input); merr != nil {
		writeError(w, merr)
		return
	}

	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()

	probe, merr := s.probe(ctx, input)
	if merr != nil {
		writeError(w, merr)
		return
	}
	if merr := probe.supports(job); merr != nil {
		writeError(w, merr)
		return
	}
	if job.Start > 0 && probe.Duration > 0 && job.Start >= probe.Duration {
		writeError(w, badOptions("time %s is past the input's end (%.3fs)", seconds(job.Start)+"s", probe.Duration))
		return
	}

	if !safepath.Name(job.Format) {
		writeError(w, badOptions("format %q", job.Format))
		return
	}
	output := filepath.Join(dir, "output."+job.Format)
	cmd := exec.CommandContext(ctx, s.ffmpeg, job.Args(input, output, probe.Duration)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	started := time.Now()
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = fmt.Sprintf("took longer than %s", s.timeout)
		}
		log.Printf("%s failed: %v: %s", job.Mode, err, msg)
		writeError(w, &mediaError{Status: 500, Code: codeFailed, Message: "ffmpeg failed: " + lastLine(msg)})
		return
	}
	f, err := os.Open(output)
	if err != nil {
		writeError(w, &mediaError{Status: 500, Code: codeFailed, Message: "ffmpeg made no output"})
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	if info == nil || info.Size() == 0 {
		writeError(w, &mediaError{Status: 415, Code: codeBadInput, Message: "nothing to output at that time"})
		return
	}
	log.Printf("%s %s: %d bytes in, %d out, %s", job.Mode, job.Format, r.ContentLength, info.Size(), time.Since(started).Round(time.Millisecond))
	w.Header().Set("content-type", job.ContentType())
	w.Header().Set("content-length", strconv.FormatInt(info.Size(), 10))
	io.Copy(w, f)
}

func (s *server) saveInput(body io.Reader, path string) *mediaError {
	f, err := os.Create(path)
	if err != nil {
		return &mediaError{Status: 500, Code: codeFailed, Message: err.Error()}
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(body, s.maxInput+1))
	if err != nil {
		return &mediaError{Status: 400, Code: codeBadInput, Message: "reading the input: " + err.Error()}
	}
	if n > s.maxInput {
		return &mediaError{Status: 413, Code: codeTooLarge, Message: fmt.Sprintf("the input is over %d MB", s.maxInput>>20)}
	}
	if n == 0 {
		return &mediaError{Status: 415, Code: codeBadInput, Message: "the input is empty"}
	}
	return nil
}

// probeResult is what ffprobe says about the input.
type probeResult struct {
	Duration float64
	Video    bool
	Audio    bool
}

func (p probeResult) supports(j Job) *mediaError {
	switch {
	case j.Mode == "audio" && !p.Audio:
		return &mediaError{Status: 415, Code: codeBadInput, Message: "the input has no audio"}
	case j.Mode != "audio" && !p.Video:
		return &mediaError{Status: 415, Code: codeBadInput, Message: "the input has no video"}
	}
	return nil
}

func (s *server) probe(ctx context.Context, input string) (probeResult, *mediaError) {
	out, err := exec.CommandContext(ctx, s.ffprobe, "-v", "error", "-show_entries", "format=duration:stream=codec_type",
		"-of", "json", input).Output()
	if err != nil {
		return probeResult{}, &mediaError{Status: 415, Code: codeBadInput, Message: "the input isn't media ffmpeg can read"}
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return probeResult{}, &mediaError{Status: 415, Code: codeBadInput, Message: "the input isn't media ffmpeg can read"}
	}
	var p probeResult
	p.Duration, _ = strconv.ParseFloat(parsed.Format.Duration, 64)
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			p.Video = true
		case "audio":
			p.Audio = true
		}
	}
	return p, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	if s == "" {
		return "no message"
	}
	return s
}
