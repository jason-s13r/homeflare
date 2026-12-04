package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Error codes the service answers with (in a JSON body, with the HTTP
// status). Homeflare's own: Cloudflare doesn't publish a table to match.
const (
	codeBadOptions = 9401 // 400: an option is missing, unknown or out of range
	codeTooLarge   = 9413 // 413: the input is over the size limit
	codeBadInput   = 9415 // 415: ffmpeg can't read the input, or it lacks what the mode needs
	codeFailed     = 9500 // 500: ffmpeg failed
)

type mediaError struct {
	Status  int    `json:"-"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *mediaError) Error() string { return e.Message }

func badOptions(format string, args ...any) *mediaError {
	return &mediaError{Status: 400, Code: codeBadOptions, Message: fmt.Sprintf(format, args...)}
}

// Transform is the binding's transform() argument.
type Transform struct {
	Width  *int   `json:"width,omitempty"`
	Height *int   `json:"height,omitempty"`
	Fit    string `json:"fit,omitempty"`
}

// Output is the binding's output() argument.
type Output struct {
	Mode       string `json:"mode,omitempty"`
	Time       string `json:"time,omitempty"`
	Duration   string `json:"duration,omitempty"`
	Format     string `json:"format,omitempty"`
	ImageCount *int   `json:"imageCount,omitempty"`
	Audio      *bool  `json:"audio,omitempty"`
}

// Request is what the binding sends in the x-media-transform header.
type Request struct {
	Transform Transform `json:"transform"`
	Output    Output    `json:"output"`
}

// Limits, as Cloudflare's Media Transformations has them.
const (
	minSide        = 10
	maxSide        = 2000
	maxDuration    = 60.0 // seconds of video, spritesheet or audio
	maxImageCount  = 100
	defaultSprites = 10
)

// Job is a validated request, ready to turn into ffmpeg arguments.
type Job struct {
	Mode       string
	Width      int // 0 when not given
	Height     int
	Fit        string
	Start      float64 // seconds
	Duration   float64 // seconds; 0 means to the end (capped at maxDuration)
	Format     string  // jpg, png, mp4 or m4a
	ImageCount int
	Audio      bool
}

var durationRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)(ms|s|m|h)$`)

// parseDuration reads Cloudflare's time and duration values: a number and a
// unit, like 5s, 1.5s, 500ms or 2m.
func parseDuration(name, value string) (float64, *mediaError) {
	m := durationRe.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		return 0, badOptions("%s %q: use a number and a unit, like 5s or 500ms", name, value)
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	switch m[2] {
	case "ms":
		n /= 1000
	case "m":
		n *= 60
	case "h":
		n *= 3600
	}
	return n, nil
}

// Validate checks a request and fills in the defaults.
func (r Request) Validate() (Job, *mediaError) {
	j := Job{Mode: r.Output.Mode, Fit: r.Transform.Fit, Audio: true}
	if j.Mode == "" {
		j.Mode = "video"
	}
	switch j.Mode {
	case "video", "frame", "spritesheet", "audio":
	default:
		return j, badOptions("mode %q: use video, frame, spritesheet or audio", r.Output.Mode)
	}
	side := func(name string, v *int) (int, *mediaError) {
		if v == nil {
			return 0, nil
		}
		if *v < minSide || *v > maxSide {
			return 0, badOptions("%s %d: use %d to %d pixels", name, *v, minSide, maxSide)
		}
		return *v, nil
	}
	var err *mediaError
	if j.Width, err = side("width", r.Transform.Width); err != nil {
		return j, err
	}
	if j.Height, err = side("height", r.Transform.Height); err != nil {
		return j, err
	}
	if j.Fit == "" {
		j.Fit = "contain"
	}
	switch j.Fit {
	case "contain", "scale-down", "cover":
	default:
		return j, badOptions("fit %q: use contain, scale-down or cover", r.Transform.Fit)
	}
	if j.Mode == "audio" && (j.Width > 0 || j.Height > 0) {
		return j, badOptions("audio output takes no width or height")
	}
	if r.Output.Time != "" {
		if j.Start, err = parseDuration("time", r.Output.Time); err != nil {
			return j, err
		}
	}
	if r.Output.Duration != "" {
		if j.Mode == "frame" {
			return j, badOptions("frame output takes no duration")
		}
		if j.Duration, err = parseDuration("duration", r.Output.Duration); err != nil {
			return j, err
		}
		if j.Duration <= 0 || j.Duration > maxDuration {
			return j, badOptions("duration %q: use more than 0s and at most %gs", r.Output.Duration, maxDuration)
		}
	}
	switch j.Mode {
	case "frame":
		j.Format = r.Output.Format
		if j.Format == "" || j.Format == "jpeg" {
			j.Format = "jpg"
		}
		if j.Format != "jpg" && j.Format != "png" {
			return j, badOptions("frame format %q: use jpg or png", r.Output.Format)
		}
	case "audio":
		j.Format = r.Output.Format
		if j.Format == "" {
			j.Format = "m4a"
		}
		if j.Format != "m4a" {
			return j, badOptions("audio format %q: use m4a", r.Output.Format)
		}
	case "video", "spritesheet":
		if r.Output.Format != "" {
			return j, badOptions("%s output takes no format", j.Mode)
		}
		j.Format = map[string]string{"video": "mp4", "spritesheet": "jpg"}[j.Mode]
	}
	if r.Output.ImageCount != nil {
		if j.Mode != "spritesheet" {
			return j, badOptions("imageCount is for spritesheet output")
		}
		if *r.Output.ImageCount < 1 || *r.Output.ImageCount > maxImageCount {
			return j, badOptions("imageCount %d: use 1 to %d", *r.Output.ImageCount, maxImageCount)
		}
		j.ImageCount = *r.Output.ImageCount
	} else if j.Mode == "spritesheet" {
		j.ImageCount = defaultSprites
	}
	if r.Output.Audio != nil {
		if j.Mode != "video" {
			return j, badOptions("audio is for video output")
		}
		j.Audio = *r.Output.Audio
	}
	return j, nil
}

// ContentType of the job's output.
func (j Job) ContentType() string {
	return map[string]string{"jpg": "image/jpeg", "png": "image/png", "mp4": "video/mp4", "m4a": "audio/mp4"}[j.Format]
}

// scaleFilter is the ffmpeg filter for width, height and fit, or "".
func (j Job) scaleFilter() string {
	w, h := j.Width, j.Height
	if w == 0 && h == 0 {
		return ""
	}
	if w == 0 || h == 0 {
		// One side given: keep the aspect ratio (an even other side, for H.264).
		sw, sh := "-2", "-2"
		if w > 0 {
			sw = strconv.Itoa(w)
			if j.Fit == "scale-down" {
				sw = fmt.Sprintf("'min(%d,iw)'", w)
			}
		} else {
			sh = strconv.Itoa(h)
			if j.Fit == "scale-down" {
				sh = fmt.Sprintf("'min(%d,ih)'", h)
			}
		}
		return fmt.Sprintf("scale=%s:%s", sw, sh)
	}
	switch j.Fit {
	case "cover":
		return fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d", w, h, w, h)
	case "scale-down":
		return fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease", w, h)
	default: // contain
		return fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease", w, h)
	}
}

func joinFilters(filters ...string) string {
	var out []string
	for _, f := range filters {
		if f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, ",")
}

func seconds(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// Args builds the ffmpeg arguments for the job. inputDuration is the input's
// length in seconds (from ffprobe), used for durations left to the end.
func (j Job) Args(input, output string, inputDuration float64) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}
	if j.Start > 0 {
		args = append(args, "-ss", seconds(j.Start))
	}
	args = append(args, "-i", input)
	length := j.Length(inputDuration)
	switch j.Mode {
	case "frame":
		if f := j.scaleFilter(); f != "" {
			args = append(args, "-vf", f)
		}
		args = append(args, "-frames:v", "1")
		if j.Format == "jpg" {
			args = append(args, "-q:v", "3", "-c:v", "mjpeg")
		} else {
			args = append(args, "-c:v", "png")
		}
		args = append(args, "-f", "image2")
	case "spritesheet":
		cols := int(math.Ceil(math.Sqrt(float64(j.ImageCount))))
		rows := int(math.Ceil(float64(j.ImageCount) / float64(cols)))
		// ImageCount frames spread evenly over the length, then tiled.
		rate := float64(j.ImageCount) / math.Max(length, 0.001)
		args = append(args, "-t", seconds(length),
			"-vf", joinFilters(fmt.Sprintf("fps=%s", seconds(rate)), j.scaleFilter(), fmt.Sprintf("tile=%dx%d", cols, rows)),
			"-frames:v", "1", "-q:v", "3", "-c:v", "mjpeg", "-f", "image2")
	case "video":
		// H.264 needs even sides.
		args = append(args, "-t", seconds(length),
			"-vf", joinFilters(j.scaleFilter(), "scale=trunc(iw/2)*2:trunc(ih/2)*2"),
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p")
		if j.Audio {
			args = append(args, "-c:a", "aac", "-b:a", "128k")
		} else {
			args = append(args, "-an")
		}
		args = append(args, "-movflags", "+faststart", "-f", "mp4")
	case "audio":
		args = append(args, "-t", seconds(length), "-vn", "-c:a", "aac", "-b:a", "128k",
			"-movflags", "+faststart", "-f", "ipod")
	}
	return append(args, output)
}

// Length is how many seconds of input a video, spritesheet or audio output
// covers: the requested duration, or to the end of the input, at most 60s.
func (j Job) Length(inputDuration float64) float64 {
	length := j.Duration
	if length == 0 {
		length = inputDuration - j.Start
		if length <= 0 || math.IsNaN(length) {
			length = maxDuration
		}
	}
	return math.Min(length, maxDuration)
}
