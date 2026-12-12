package aigw

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
)

// messages are a text request's chat messages: inputs.messages, or
// inputs.prompt as one user message.
func messages(in map[string]any) ([]any, error) {
	if m, ok := in["messages"].([]any); ok && len(m) > 0 {
		return m, nil
	}
	if p, ok := in["prompt"].(string); ok && p != "" {
		return []any{map[string]any{"role": "user", "content": p}}, nil
	}
	return nil, fail(http.StatusBadRequest, 5006, "a text model's inputs need messages or prompt")
}

// passed are Workers AI text inputs with the same meaning in OpenAI's API.
var passed = []string{"max_tokens", "temperature", "top_p", "seed", "frequency_penalty", "presence_penalty", "stop"}

// openaiTools turns Workers AI's tools ({name, description, parameters},
// or already OpenAI's {type: "function", function}) into OpenAI's.
func openaiTools(v any) []any {
	list, _ := v.([]any)
	out := []any{}
	for _, x := range list {
		m, _ := x.(map[string]any)
		if m == nil {
			continue
		}
		if _, ok := m["function"]; ok {
			out = append(out, m)
			continue
		}
		out = append(out, map[string]any{"type": "function", "function": m})
	}
	return out
}

// responseFormat turns Workers AI's JSON mode ({type: "json_schema",
// json_schema: <schema>}) into OpenAI's ({json_schema: {name, schema}}).
func responseFormat(v any) any {
	m, _ := v.(map[string]any)
	if m == nil || m["type"] != "json_schema" {
		return v
	}
	js, _ := m["json_schema"].(map[string]any)
	if js == nil || js["schema"] != nil {
		return v
	}
	return map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "response", "schema": js}}
}

// toolCall is one call in Workers AI's shape: arguments as an object.
func toolCall(id, name, args string) map[string]any {
	var parsed any = map[string]any{}
	if strings.TrimSpace(args) != "" && json.Unmarshal([]byte(args), &parsed) != nil {
		parsed = args
	}
	c := map[string]any{"name": name, "arguments": parsed}
	if id != "" {
		c["id"] = id
	}
	return c
}

func usage(in, out int) map[string]any {
	return map[string]any{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out}
}

func (g *Gateway) openaiChat(ctx context.Context, t target, in map[string]any, o *writer) (result, error) {
	msgs, err := messages(in)
	if err != nil {
		return result{}, err
	}
	body := map[string]any{"model": t.Model, "messages": msgs}
	for _, k := range passed {
		if v, ok := in[k]; ok && v != nil {
			body[k] = v
		}
	}
	if v, ok := in["tools"]; ok {
		if tools := openaiTools(v); len(tools) > 0 {
			body["tools"] = tools
		}
	}
	if v, ok := in["response_format"]; ok && v != nil {
		body["response_format"] = responseFormat(v)
	}
	stream, _ := in["stream"].(bool)
	if stream {
		body["stream"] = true
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	res, err := g.post(ctx, t, "/chat/completions", body, nil)
	if err != nil {
		return result{}, err
	}
	defer res.Body.Close()
	if stream {
		return openaiStream(res.Body, o)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   *string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return result{}, fail(http.StatusBadGateway, 3001, "%s answered something that isn't a chat completion: %v", t.Provider.ID, err)
	}
	r := result{In: out.Usage.Prompt, Out: out.Usage.Completion}
	answer := map[string]any{"response": "", "usage": usage(r.In, r.Out)}
	if len(out.Choices) > 0 {
		m := out.Choices[0].Message
		if m.Content != nil {
			answer["response"] = *m.Content
		}
		if len(m.ToolCalls) > 0 {
			calls := []any{}
			for _, c := range m.ToolCalls {
				calls = append(calls, toolCall(c.ID, c.Function.Name, c.Function.Arguments))
			}
			answer["tool_calls"] = calls
		}
	}
	return r, o.json(answer)
}

// events reads server-sent events' data lines.
func events(r io.Reader, each func(data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Bytes()
		data, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		data = bytes.TrimSpace(data)
		if len(data) == 0 {
			continue
		}
		if string(data) == "[DONE]" {
			return nil
		}
		if err := each(data); err != nil {
			return err
		}
	}
	return sc.Err()
}

// openaiStream turns OpenAI's chunks into Workers AI's events:
// {"response": "<text>"} each, then tool calls and usage, then [DONE].
func openaiStream(body io.Reader, o *writer) (result, error) {
	var r result
	type call struct{ id, name, args string }
	var calls []*call
	err := events(body, func(data []byte) error {
		var c struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(data, &c) != nil {
			return nil
		}
		if c.Usage != nil {
			r.In, r.Out = c.Usage.Prompt, c.Usage.Completion
		}
		for _, ch := range c.Choices {
			for _, tc := range ch.Delta.ToolCalls {
				for len(calls) <= tc.Index {
					calls = append(calls, &call{})
				}
				x := calls[tc.Index]
				if tc.ID != "" {
					x.id = tc.ID
				}
				x.name += tc.Function.Name
				x.args += tc.Function.Arguments
			}
			if ch.Delta.Content != "" {
				if err := o.event(map[string]any{"response": ch.Delta.Content}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	last := map[string]any{"response": "", "usage": usage(r.In, r.Out)}
	if len(calls) > 0 {
		list := []any{}
		for _, c := range calls {
			list = append(list, toolCall(c.id, c.name, c.args))
		}
		last["tool_calls"] = list
	}
	if err := o.event(last); err != nil {
		return r, err
	}
	return r, o.event("[DONE]")
}

func (g *Gateway) openaiEmbeddings(ctx context.Context, t target, in map[string]any, o *writer) (result, error) {
	var input []any
	switch v := in["text"].(type) {
	case string:
		input = []any{v}
	case []any:
		input = v
	default:
		return result{}, fail(http.StatusBadRequest, 5006, "an embedding model's inputs need text: a string or strings")
	}
	res, err := g.post(ctx, t, "/embeddings", map[string]any{"model": t.Model, "input": input}, nil)
	if err != nil {
		return result{}, err
	}
	defer res.Body.Close()
	var out struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			Prompt int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return result{}, fail(http.StatusBadGateway, 3001, "%s answered something that isn't embeddings: %v", t.Provider.ID, err)
	}
	data := [][]float64{}
	dim := 0
	for _, d := range out.Data {
		data = append(data, d.Embedding)
		dim = len(d.Embedding)
	}
	return result{In: out.Usage.Prompt}, o.json(map[string]any{"shape": []int{len(data), dim}, "data": data, "pooling": "mean"})
}

func (g *Gateway) openaiImage(ctx context.Context, t target, in map[string]any, o *writer) (result, error) {
	prompt, _ := in["prompt"].(string)
	if prompt == "" {
		return result{}, fail(http.StatusBadRequest, 5006, "an image model's inputs need prompt")
	}
	body := map[string]any{"model": t.Model, "prompt": prompt, "n": 1}
	w, _ := in["width"].(float64)
	h, _ := in["height"].(float64)
	if w > 0 && h > 0 {
		body["size"] = fmt.Sprintf("%dx%d", int(w), int(h))
	}
	if !strings.HasPrefix(t.Model, "gpt-image") {
		body["response_format"] = "b64_json"
	}
	res, err := g.post(ctx, t, "/images/generations", body, nil)
	if err != nil {
		return result{}, err
	}
	defer res.Body.Close()
	var out struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || len(out.Data) == 0 || out.Data[0].B64 == "" {
		return result{}, fail(http.StatusBadGateway, 3001, "%s answered without an image", t.Provider.ID)
	}
	img, err := base64.StdEncoding.DecodeString(out.Data[0].B64)
	if err != nil {
		return result{}, fail(http.StatusBadGateway, 3001, "%s answered an image that isn't base64", t.Provider.ID)
	}
	return result{}, o.bytes(http.DetectContentType(img), img)
}

// audioBytes are inputs.audio: bytes as numbers, or base64.
func audioBytes(v any) ([]byte, error) {
	switch a := v.(type) {
	case string:
		return base64.StdEncoding.DecodeString(a)
	case []any:
		b := make([]byte, len(a))
		for i, x := range a {
			n, ok := x.(float64)
			if !ok || n < 0 || n > 255 {
				return nil, fmt.Errorf("audio[%d] isn't a byte", i)
			}
			b[i] = byte(n)
		}
		return b, nil
	case map[string]any:
		return audioBytes(a["body"])
	}
	return nil, fmt.Errorf("audio must be bytes or base64")
}

// audioName is a file name whose extension says the audio's format, which
// OpenAI's transcriptions go by.
func audioName(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("RIFF")):
		return "audio.wav"
	case bytes.HasPrefix(b, []byte("OggS")):
		return "audio.ogg"
	case bytes.HasPrefix(b, []byte("fLaC")):
		return "audio.flac"
	case bytes.HasPrefix(b, []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return "audio.webm"
	case len(b) > 8 && string(b[4:8]) == "ftyp":
		return "audio.m4a"
	}
	return "audio.mp3"
}

func (g *Gateway) openaiSpeech(ctx context.Context, t target, in map[string]any, o *writer) (result, error) {
	audio, err := audioBytes(in["audio"])
	if err != nil || len(audio) == 0 {
		return result{}, fail(http.StatusBadRequest, 5006, "a speech model's inputs need audio (%v)", err)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", t.Model)
	if lang, ok := in["language"].(string); ok && lang != "" {
		_ = mw.WriteField("language", lang)
	}
	if p, ok := in["initial_prompt"].(string); ok && p != "" {
		_ = mw.WriteField("prompt", p)
	}
	fw, _ := mw.CreateFormFile("file", audioName(audio))
	_, _ = fw.Write(audio)
	_ = mw.Close()
	res, err := g.send(ctx, t, "POST", "/audio/transcriptions", &buf, mw.FormDataContentType(), nil)
	if err != nil {
		return result{}, err
	}
	defer res.Body.Close()
	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return result{}, fail(http.StatusBadGateway, 3001, "%s answered something that isn't a transcription: %v", t.Provider.ID, err)
	}
	return result{}, o.json(map[string]any{"text": out.Text, "word_count": len(strings.Fields(out.Text))})
}
