package main

// Cloudflare Images' binding, `env.IMAGES.input(stream).transform({...})
// .draw(...).output({format})` and `env.IMAGES.info(stream)`. workerd's own
// binding module (cloudflare-internal:images-api) sends each as a multipart
// POST to /transform or /info; this answers them with ffmpeg. Errors go back
// as the binding expects them: a cf-images-binding: err=<code> header and
// the message as text.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Images error codes.
const (
	imgBadOptions  = 9401 // an option is unknown or out of range
	imgNotImage    = 9412 // the input isn't an image ffmpeg can read
	imgTooLarge    = 9413 // the input is over the size limit
	imgUnsupported = 9432 // Cloudflare has it, Homeflare doesn't (yet)
	imgFailed      = 9523 // ffmpeg failed
)

// Limits, as Cloudflare Images has them.
const (
	maxImageSide   = 12000
	maxImagePixels = 100_000_000
)

func imgErr(status, code int, format string, args ...any) *mediaError {
	return &mediaError{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

func writeImagesError(w http.ResponseWriter, e *mediaError) {
	if rw, ok := w.(*recordingWriter); ok {
		rw.rec.Code, rw.rec.Error = e.Code, e.Message
	}
	w.Header().Set("cf-images-binding", "err="+strconv.Itoa(e.Code))
	w.Header().Set("content-type", "text/plain; charset=utf-8")
	w.WriteHeader(e.Status)
	fmt.Fprintf(w, "ERROR %d: %s", e.Code, e.Message)
}

func isMultipart(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("content-type"), "multipart/form-data")
}

// imageForm is a request's parts, its images saved to files.
type imageForm struct {
	images  []string // the canvas, then each draw_image in order
	fields  map[string]string
	bytesIn int64
}

func (s *server) readImageForm(r *http.Request, dir string) (*imageForm, *mediaError) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, imgErr(400, imgBadOptions, "the request isn't multipart: %v", err)
	}
	f := &imageForm{fields: map[string]string{}}
	images := map[string][]string{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, imgErr(400, imgBadOptions, "reading the request: %v", err)
		}
		name := part.FormName()
		switch name {
		case "image", "draw_image":
			path := filepath.Join(dir, fmt.Sprintf("input%d", len(images["image"])+len(images["draw_image"])))
			n, merr := s.savePart(part, path)
			if merr != nil {
				return nil, merr
			}
			f.bytesIn += n
			images[name] = append(images[name], path)
		case "text_input", "draw_text":
			return nil, imgErr(400, imgUnsupported, "text images aren't supported on Homeflare yet")
		default:
			b, _ := io.ReadAll(io.LimitReader(part, 1<<20))
			f.fields[name] = string(b)
		}
	}
	if len(images["image"]) != 1 {
		return nil, imgErr(400, imgBadOptions, "the request needs one image")
	}
	f.images = append(images["image"], images["draw_image"]...)
	return f, nil
}

func (s *server) savePart(part *multipart.Part, path string) (int64, *mediaError) {
	out, err := os.Create(path)
	if err != nil {
		return 0, imgErr(500, imgFailed, "%v", err)
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(part, s.maxInput+1))
	if err != nil {
		return n, imgErr(400, imgNotImage, "reading the image: %v", err)
	}
	if n > s.maxInput {
		return n, imgErr(413, imgTooLarge, "the image is over %d MB", s.maxInput>>20)
	}
	if n == 0 {
		return n, imgErr(415, imgNotImage, "the image is empty")
	}
	return n, nil
}

// imageProbe is what ffprobe says about an image.
type imageProbe struct {
	Format        string
	Width, Height int
	Frames        int // more than 1: animated
}

var codecFormats = map[string]string{
	"png": "image/png", "apng": "image/png", "mjpeg": "image/jpeg", "jpegls": "image/jpeg", "webp": "image/webp",
	"gif": "image/gif", "av1": "image/avif", "bmp": "image/bmp", "tiff": "image/tiff", "hevc": "image/heic",
}

func (s *server) probeImage(ctx context.Context, path string) (imageProbe, *mediaError) {
	out, err := exec.CommandContext(ctx, s.ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name,width,height,nb_frames:format=format_name", "-of", "json", path).Output()
	if err != nil {
		return imageProbe{}, imgErr(415, imgNotImage, "the input isn't an image ffmpeg can read")
	}
	var parsed struct {
		Streams []struct {
			Codec  string `json:"codec_name"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			Frames string `json:"nb_frames"`
		} `json:"streams"`
	}
	if json.Unmarshal(out, &parsed) != nil || len(parsed.Streams) == 0 || parsed.Streams[0].Width == 0 {
		return imageProbe{}, imgErr(415, imgNotImage, "the input isn't an image ffmpeg can read")
	}
	st := parsed.Streams[0]
	p := imageProbe{Format: codecFormats[st.Codec], Width: st.Width, Height: st.Height, Frames: 1}
	if p.Format == "" {
		p.Format = "image/" + st.Codec
	}
	if n, err := strconv.Atoi(st.Frames); err == nil && n > 1 {
		p.Frames = n
	} else if st.Codec == "gif" || st.Codec == "webp" || st.Codec == "apng" {
		p.Frames = 2 // nb_frames isn't counted for these; assume they may move
	}
	if p.Width*p.Height > maxImagePixels {
		return p, imgErr(413, imgTooLarge, "the image is %d×%d, over %d megapixels", p.Width, p.Height, maxImagePixels/1_000_000)
	}
	return p, nil
}

func isSVG(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 1024)
	n, _ := f.Read(head)
	h := bytes.ToLower(bytes.TrimSpace(head[:n]))
	return bytes.HasPrefix(h, []byte("<svg")) || (bytes.HasPrefix(h, []byte("<?xml")) && bytes.Contains(h, []byte("<svg")))
}

// imagesInfo answers info(): the image's format, size and dimensions.
func (s *server) imagesInfo(w http.ResponseWriter, r *http.Request) {
	rec := &jobRecord{At: time.Now().UTC(), Mode: "image-info", BytesIn: max(r.ContentLength, 0)}
	rw := &recordingWriter{ResponseWriter: w, rec: rec}
	started := time.Now()
	defer func() { rec.Ms = time.Since(started).Milliseconds(); s.stats.record(*rec) }()
	dir, err := os.MkdirTemp("", "homeflare-images-*")
	if err != nil {
		writeImagesError(rw, imgErr(500, imgFailed, "%v", err))
		return
	}
	defer os.RemoveAll(dir)
	form, merr := s.readImageForm(r, dir)
	if merr != nil {
		writeImagesError(rw, merr)
		return
	}
	if isSVG(form.images[0]) {
		writeJSONTo(rw, map[string]any{"format": "image/svg+xml"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, merr := s.probeImage(ctx, form.images[0])
	if merr != nil && merr.Code != imgTooLarge {
		writeImagesError(rw, merr)
		return
	}
	rec.Format, rec.Width, rec.Height = p.Format, p.Width, p.Height
	writeJSONTo(rw, map[string]any{"format": p.Format, "file_size": form.bytesIn, "width": p.Width, "height": p.Height})
}

func writeJSONTo(w http.ResponseWriter, v any) {
	w.Header().Set("content-type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// imageOp is one entry of the transforms list: a transform of image
// imageIndex, or a draw of image drawImageIndex onto targetImageIndex.
type imageOp struct {
	ImageIndex       *int            `json:"imageIndex"`
	DrawImageIndex   *int            `json:"drawImageIndex"`
	TargetImageIndex *int            `json:"targetImageIndex"`
	Width            *float64        `json:"width"`
	Height           *float64        `json:"height"`
	Fit              string          `json:"fit"`
	Gravity          json.RawMessage `json:"gravity"`
	Background       string          `json:"background"`
	Rotate           *float64        `json:"rotate"`
	Flip             string          `json:"flip"`
	Blur             *float64        `json:"blur"`
	Sharpen          *float64        `json:"sharpen"`
	Brightness       *float64        `json:"brightness"`
	Contrast         *float64        `json:"contrast"`
	Gamma            *float64        `json:"gamma"`
	Saturation       *float64        `json:"saturation"`
	Border           json.RawMessage `json:"border"`
	Trim             json.RawMessage `json:"trim"`
	Segment          string          `json:"segment"`
	// draw options
	Opacity   *float64        `json:"opacity"`
	Repeat    json.RawMessage `json:"repeat"`
	Composite string          `json:"composite"`
	Top       *float64        `json:"top"`
	Left      *float64        `json:"left"`
	Bottom    *float64        `json:"bottom"`
	Right     *float64        `json:"right"`
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

var hexColor = regexp.MustCompile(`^#?([0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
var namedColors = map[string]string{
	"white": "FFFFFF", "black": "000000", "red": "FF0000", "green": "008000", "blue": "0000FF", "yellow": "FFFF00",
	"gray": "808080", "grey": "808080", "orange": "FFA500", "purple": "800080", "transparent": "00000000",
}

// color turns a CSS hex or simple named color into ffmpeg's 0xRRGGBB[AA].
func color(c string) (string, *mediaError) {
	c = strings.TrimSpace(strings.ToLower(c))
	if n, ok := namedColors[c]; ok {
		return "0x" + n, nil
	}
	m := hexColor.FindStringSubmatch(c)
	if m == nil {
		if rgb := parseRGB(c); rgb != "" {
			return rgb, nil
		}
		return "", imgErr(400, imgBadOptions, "the color %q isn't a hex, rgb() or simple named color", c)
	}
	h := m[1]
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	return "0x" + strings.ToUpper(h), nil
}

var rgbFunc = regexp.MustCompile(`^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)\s*(?:,\s*([\d.]+)\s*)?\)$`)

func parseRGB(c string) string {
	m := rgbFunc.FindStringSubmatch(c)
	if m == nil {
		return ""
	}
	v := func(s string) int { n, _ := strconv.Atoi(s); return min(n, 255) }
	out := fmt.Sprintf("0x%02X%02X%02X", v(m[1]), v(m[2]), v(m[3]))
	if m[4] != "" {
		a, _ := strconv.ParseFloat(m[4], 64)
		out += fmt.Sprintf("%02X", int(math.Round(math.Min(a, 1)*255)))
	}
	return out
}

// gravity is where cover and crop keep the image: x and y from 0 to 1.
func gravity(raw json.RawMessage) (float64, float64, *mediaError) {
	if len(raw) == 0 {
		return 0.5, 0.5, nil
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		switch name {
		case "", "center", "auto", "face", "entropy":
			return 0.5, 0.5, nil
		case "left":
			return 0, 0.5, nil
		case "right":
			return 1, 0.5, nil
		case "top":
			return 0.5, 0, nil
		case "bottom":
			return 0.5, 1, nil
		}
		return 0, 0, imgErr(400, imgBadOptions, "gravity %q isn't one Cloudflare has", name)
	}
	var xy struct {
		X *float64 `json:"x"`
		Y *float64 `json:"y"`
	}
	if err := json.Unmarshal(raw, &xy); err != nil {
		return 0, 0, imgErr(400, imgBadOptions, "gravity: %v", err)
	}
	x, y := 0.5, 0.5
	if xy.X != nil {
		x = math.Max(0, math.Min(1, *xy.X))
	}
	if xy.Y != nil {
		y = math.Max(0, math.Min(1, *xy.Y))
	}
	return x, y, nil
}

// filters turns one transform into ffmpeg filters, in Cloudflare's order:
// trim, rotate and flip, resize, colour, blur and sharpen, then border.
func (op imageOp) filters() ([]string, *mediaError) {
	var f []string
	if op.Segment != "" {
		return nil, imgErr(400, imgUnsupported, "segment (background removal) isn't supported on Homeflare")
	}
	if len(op.Trim) > 0 && string(op.Trim) != "null" {
		var t struct {
			Top, Bottom, Left, Right, Width, Height *float64
			Border                                  json.RawMessage
		}
		if json.Unmarshal(op.Trim, &t) != nil || (len(t.Border) > 0 && string(t.Border) != "false" && string(t.Border) != "null") {
			return nil, imgErr(400, imgUnsupported, "trimming borders automatically isn't supported on Homeflare; trim by pixels")
		}
		v := func(p *float64) float64 {
			if p == nil {
				return 0
			}
			return math.Max(0, *p)
		}
		w, h := fmt.Sprintf("iw-%s-%s", num(v(t.Left)), num(v(t.Right))), fmt.Sprintf("ih-%s-%s", num(v(t.Top)), num(v(t.Bottom)))
		if t.Width != nil {
			w = fmt.Sprintf("min(%s,%s)", num(*t.Width), w)
		}
		if t.Height != nil {
			h = fmt.Sprintf("min(%s,%s)", num(*t.Height), h)
		}
		f = append(f, fmt.Sprintf("crop=w='%s':h='%s':x=%s:y=%s", w, h, num(v(t.Left)), num(v(t.Top))))
	}
	if op.Rotate != nil {
		switch *op.Rotate {
		case 0:
		case 90:
			f = append(f, "transpose=clock")
		case 180:
			f = append(f, "hflip", "vflip")
		case 270:
			f = append(f, "transpose=cclock")
		default:
			return nil, imgErr(400, imgBadOptions, "rotate must be 0, 90, 180 or 270")
		}
	}
	switch op.Flip {
	case "":
	case "h":
		f = append(f, "hflip")
	case "v":
		f = append(f, "vflip")
	case "hv", "vh":
		f = append(f, "hflip", "vflip")
	default:
		return nil, imgErr(400, imgBadOptions, "flip must be h, v or hv")
	}
	resize, merr := op.resize()
	if merr != nil {
		return nil, merr
	}
	f = append(f, resize...)
	var eq []string
	if op.Contrast != nil {
		eq = append(eq, "contrast="+num(math.Max(0, *op.Contrast)))
	}
	if op.Gamma != nil {
		eq = append(eq, "gamma="+num(math.Max(0.1, *op.Gamma)))
	}
	if op.Saturation != nil {
		eq = append(eq, "saturation="+num(math.Max(0, math.Min(3, *op.Saturation))))
	}
	if len(eq) > 0 {
		f = append(f, "eq="+strings.Join(eq, ":"))
	}
	if op.Brightness != nil && *op.Brightness != 1 {
		b := num(math.Max(0, *op.Brightness))
		f = append(f, fmt.Sprintf("colorchannelmixer=rr=%s:gg=%s:bb=%s", b, b, b))
	}
	if op.Blur != nil && *op.Blur > 0 {
		f = append(f, "gblur=sigma="+num(math.Min(250, *op.Blur)/2))
	}
	if op.Sharpen != nil && *op.Sharpen > 0 {
		f = append(f, "unsharp=5:5:"+num(math.Min(10, *op.Sharpen)*0.5))
	}
	if len(op.Border) > 0 && string(op.Border) != "null" {
		var b struct {
			Color                           string
			Width, Top, Bottom, Left, Right *float64
		}
		if err := json.Unmarshal(op.Border, &b); err != nil {
			return nil, imgErr(400, imgBadOptions, "border: %v", err)
		}
		c := "0x000000"
		if b.Color != "" {
			if c, merr = color(b.Color); merr != nil {
				return nil, merr
			}
		}
		side := func(p *float64) float64 {
			if p != nil {
				return math.Max(0, *p)
			}
			if b.Width != nil {
				return math.Max(0, *b.Width)
			}
			return 0
		}
		t, bo, l, r := side(b.Top), side(b.Bottom), side(b.Left), side(b.Right)
		f = append(f, fmt.Sprintf("pad=iw+%s:ih+%s:%s:%s:color=%s", num(l+r), num(t+bo), num(l), num(t), c))
	}
	return f, nil
}

func (op imageOp) resize() ([]string, *mediaError) {
	if op.Width == nil && op.Height == nil {
		return nil, nil
	}
	side := func(p *float64, name string) (string, *mediaError) {
		if p == nil {
			return "", nil
		}
		if *p < 1 || *p > maxImageSide {
			return "", imgErr(400, imgBadOptions, "%s must be from 1 to %d", name, maxImageSide)
		}
		return num(math.Round(*p)), nil
	}
	w, merr := side(op.Width, "width")
	if merr != nil {
		return nil, merr
	}
	h, merr := side(op.Height, "height")
	if merr != nil {
		return nil, merr
	}
	fit := op.Fit
	if fit == "" {
		fit = "scale-down"
	}
	if w == "" || h == "" {
		// One side: keep the aspect ratio.
		if fit == "scale-down" || fit == "crop" {
			if w != "" {
				return []string{fmt.Sprintf("scale=w='min(%s,iw)':h=-1", w)}, nil
			}
			return []string{fmt.Sprintf("scale=w=-1:h='min(%s,ih)'", h)}, nil
		}
		if w != "" {
			return []string{fmt.Sprintf("scale=w=%s:h=-1", w)}, nil
		}
		return []string{fmt.Sprintf("scale=w=-1:h=%s", h)}, nil
	}
	gx, gy, merr := gravity(op.Gravity)
	if merr != nil {
		return nil, merr
	}
	crop := func(cw, ch string) string {
		return fmt.Sprintf("crop=w='%s':h='%s':x='(in_w-out_w)*%s':y='(in_h-out_h)*%s'", cw, ch, num(gx), num(gy))
	}
	switch fit {
	case "scale-down":
		return []string{fmt.Sprintf("scale=w='min(%s,iw)':h='min(%s,ih)':force_original_aspect_ratio=decrease", w, h)}, nil
	case "contain":
		return []string{fmt.Sprintf("scale=w=%s:h=%s:force_original_aspect_ratio=decrease", w, h)}, nil
	case "squeeze":
		return []string{fmt.Sprintf("scale=w=%s:h=%s", w, h)}, nil
	case "cover":
		return []string{fmt.Sprintf("scale=w=%s:h=%s:force_original_aspect_ratio=increase", w, h), crop(w, h)}, nil
	case "crop":
		return []string{
			fmt.Sprintf("scale=w='min(%s,iw)':h='min(%s,ih)':force_original_aspect_ratio=increase", w, h),
			crop(fmt.Sprintf("min(%s,in_w)", w), fmt.Sprintf("min(%s,in_h)", h)),
		}, nil
	case "pad":
		bg := "0xFFFFFF"
		if op.Background != "" {
			var merr *mediaError
			if bg, merr = color(op.Background); merr != nil {
				return nil, merr
			}
		}
		return []string{
			fmt.Sprintf("scale=w=%s:h=%s:force_original_aspect_ratio=decrease", w, h),
			fmt.Sprintf("pad=%s:%s:(ow-iw)/2:(oh-ih)/2:color=%s", w, h, bg),
		}, nil
	}
	return nil, imgErr(400, imgBadOptions, "fit must be scale-down, contain, cover, crop, pad or squeeze")
}

// outputFormat is how ffmpeg writes a format.
type outputFormat struct {
	ext, contentType string
	alpha            bool // keeps transparency; otherwise it's flattened onto the background
	animates         bool
}

var outputFormats = map[string]outputFormat{
	"image/jpeg": {"jpg", "image/jpeg", false, false},
	"image/png":  {"png", "image/png", true, false},
	"image/webp": {"webp", "image/webp", true, true},
	"image/avif": {"avif", "image/avif", false, false},
	"image/gif":  {"gif", "image/gif", true, true},
	"rgb":        {"rgb", "application/octet-stream", false, false},
	"rgba":       {"rgba", "application/octet-stream", true, false},
}

// imageGraph builds the filter graph: each image's transforms, draws onto
// their targets, then the canvas flattened if the format has no alpha.
func imageGraph(ops []imageOp, images int, bg string, keepAlpha bool) (string, *mediaError) {
	var g []string
	cur := make([]string, images)
	n := 0
	label := func() string { n++; return fmt.Sprintf("[v%d]", n) }
	for i := range cur {
		l := label()
		g = append(g, fmt.Sprintf("[%d:v]format=rgba%s", i, l))
		cur[i] = l
	}
	in := func(i *int) (int, *mediaError) {
		if i == nil || *i < 0 || *i >= images {
			return 0, imgErr(400, imgBadOptions, "a transform names an image that isn't there")
		}
		return *i, nil
	}
	for _, op := range ops {
		if op.DrawImageIndex != nil {
			d, merr := in(op.DrawImageIndex)
			if merr != nil {
				return "", merr
			}
			t, merr := in(op.TargetImageIndex)
			if merr != nil {
				return "", merr
			}
			if op.Composite != "" && op.Composite != "over" {
				return "", imgErr(400, imgUnsupported, "draw composite %q isn't supported on Homeflare; only over", op.Composite)
			}
			if len(op.Repeat) > 0 && string(op.Repeat) != "false" && string(op.Repeat) != "null" {
				return "", imgErr(400, imgUnsupported, "repeated draws aren't supported on Homeflare yet")
			}
			child := cur[d]
			if op.Opacity != nil && *op.Opacity < 1 {
				l := label()
				g = append(g, fmt.Sprintf("%scolorchannelmixer=aa=%s%s", child, num(math.Max(0, *op.Opacity)), l))
				child = l
			}
			x, y := "(main_w-overlay_w)/2", "(main_h-overlay_h)/2"
			switch {
			case op.Left != nil:
				x = num(*op.Left)
			case op.Right != nil:
				x = "main_w-overlay_w-" + num(*op.Right)
			}
			switch {
			case op.Top != nil:
				y = num(*op.Top)
			case op.Bottom != nil:
				y = "main_h-overlay_h-" + num(*op.Bottom)
			}
			l := label()
			g = append(g, fmt.Sprintf("%s%soverlay=x='%s':y='%s':format=auto,format=rgba%s", cur[t], child, x, y, l))
			cur[t] = l
			continue
		}
		i := 0
		if op.ImageIndex != nil {
			var merr *mediaError
			if i, merr = in(op.ImageIndex); merr != nil {
				return "", merr
			}
		}
		fs, merr := op.filters()
		if merr != nil {
			return "", merr
		}
		if len(fs) == 0 {
			continue
		}
		l := label()
		g = append(g, cur[i]+strings.Join(fs, ",")+l)
		cur[i] = l
	}
	out := cur[0]
	if !keepAlpha || bg != "" {
		if bg == "" {
			bg = "0xFFFFFF"
		}
		a, b, l := label(), label(), label()
		g = append(g, fmt.Sprintf("%ssplit%s%s", out, a, b),
			fmt.Sprintf("%sdrawbox=x=0:y=0:w=iw:h=ih:color=%s@1:t=fill:replace=1%s", a, bg, l))
		f := label()
		g = append(g, fmt.Sprintf("%s%soverlay=format=auto%s", l, b, f))
		out = f
	}
	g = append(g, out+"null[out]")
	return strings.Join(g, ";"), nil
}

// imagesTransform answers output(): the canvas with its transforms and
// draws, in the asked-for format.
func (s *server) imagesTransform(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec := &jobRecord{At: started.UTC(), Mode: "image", BytesIn: max(r.ContentLength, 0)}
	rw := &recordingWriter{ResponseWriter: w, rec: rec}
	s.stats.begin()
	defer func() {
		s.stats.end()
		rec.Ms = time.Since(started).Milliseconds()
		s.stats.record(*rec)
	}()
	dir, err := os.MkdirTemp("", "homeflare-images-*")
	if err != nil {
		writeImagesError(rw, imgErr(500, imgFailed, "%v", err))
		return
	}
	defer os.RemoveAll(dir)
	form, merr := s.readImageForm(r, dir)
	if merr != nil {
		writeImagesError(rw, merr)
		return
	}
	format := form.fields["output_format"]
	of, ok := outputFormats[format]
	if !ok {
		writeImagesError(rw, imgErr(400, imgBadOptions, "output format %q isn't one of image/jpeg, image/png, image/webp, image/avif, image/gif, rgb or rgba", format))
		return
	}
	rec.Format = strings.TrimPrefix(format, "image/")
	var ops []imageOp
	if t := form.fields["transforms"]; t != "" {
		if err := json.Unmarshal([]byte(t), &ops); err != nil {
			writeImagesError(rw, imgErr(400, imgBadOptions, "transforms: %v", err))
			return
		}
	}
	bg := ""
	if b := form.fields["background"]; b != "" {
		if bg, merr = color(b); merr != nil {
			writeImagesError(rw, merr)
			return
		}
	}
	quality := 85.0
	if q := form.fields["output_quality"]; q != "" {
		v, err := strconv.ParseFloat(q, 64)
		if err != nil || v < 1 || v > 100 {
			writeImagesError(rw, imgErr(400, imgBadOptions, "quality must be from 1 to 100"))
			return
		}
		quality = v
	}
	anim := form.fields["anim"] != "false"
	graph, merr := imageGraph(ops, len(form.images), bg, of.alpha)
	if merr != nil {
		writeImagesError(rw, merr)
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
	var animated bool
	for i, path := range form.images {
		if isSVG(path) {
			writeImagesError(rw, imgErr(415, imgUnsupported, "SVG images aren't supported on Homeflare yet"))
			return
		}
		p, merr := s.probeImage(ctx, path)
		if merr != nil {
			writeImagesError(rw, merr)
			return
		}
		if i == 0 {
			animated = p.Frames > 1
		}
	}
	output := filepath.Join(dir, "output."+of.ext)
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	for _, path := range form.images {
		args = append(args, "-i", path)
	}
	args = append(args, "-filter_complex", graph, "-map", "[out]")
	moving := of.animates && animated && anim
	if !moving {
		args = append(args, "-frames:v", "1", "-update", "1")
	}
	switch format {
	case "image/jpeg":
		args = append(args, "-c:v", "mjpeg", "-pix_fmt", "yuvj444p", "-q:v", strconv.Itoa(int(math.Round(2+(100-quality)*29/99))))
	case "image/png":
		args = append(args, "-c:v", "png", "-pix_fmt", "rgba")
	case "image/webp":
		if moving {
			args = append(args, "-c:v", "libwebp_anim", "-loop", "0")
		} else {
			args = append(args, "-c:v", "libwebp")
		}
		args = append(args, "-quality", num(quality), "-pix_fmt", "yuva420p")
	case "image/avif":
		args = append(args, "-c:v", "libaom-av1", "-still-picture", "1", "-cpu-used", "6",
			"-crf", strconv.Itoa(int(math.Round(63-quality*0.55))), "-pix_fmt", "yuv420p", "-f", "avif")
	case "image/gif":
		// The graph's output is split into a palette and the image.
		args[indexOf(args, "-filter_complex")+1] = graph[:len(graph)-len("null[out]")] + "split[p0][p1];[p0]palettegen=reserve_transparent=1[pal];[p1][pal]paletteuse=alpha_threshold=128[out]"
		if moving {
			args = append(args, "-loop", "0")
		}
	case "rgb":
		args = append(args, "-f", "rawvideo", "-pix_fmt", "rgb24")
	case "rgba":
		args = append(args, "-f", "rawvideo", "-pix_fmt", "rgba")
	}
	args = append(args, output)
	cmd := exec.CommandContext(ctx, s.ffmpeg, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = fmt.Sprintf("took longer than %s", s.timeout)
		}
		log.Printf("image %s failed: %v: %s (graph %s)", format, err, msg, graph)
		writeImagesError(rw, imgErr(500, imgFailed, "ffmpeg failed: %s", lastLine(msg)))
		return
	}
	f, err := os.Open(output)
	if err != nil {
		writeImagesError(rw, imgErr(500, imgFailed, "ffmpeg made no output"))
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	if p, merr := s.probeImage(ctx, output); merr == nil {
		rec.Width, rec.Height = p.Width, p.Height
	}
	rw.Header().Set("content-type", of.contentType)
	if info != nil {
		rw.Header().Set("content-length", strconv.FormatInt(info.Size(), 10))
	}
	_, _ = io.Copy(rw, f)
}

func indexOf(list []string, v string) int {
	for i, s := range list {
		if s == v {
			return i
		}
	}
	return -1
}
