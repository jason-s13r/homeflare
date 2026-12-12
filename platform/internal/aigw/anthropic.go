package aigw

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// anthropicMessages turns OpenAI-style messages (as Workers AI takes them)
// into Anthropic's: the system prompt apart, tool calls and results as
// content blocks, images from data URLs.
func anthropicMessages(msgs []any) (string, []any) {
	var system []string
	out := []any{}
	push := func(role string, blocks []any) {
		if n := len(out); n > 0 {
			if last := out[n-1].(map[string]any); last["role"] == role {
				last["content"] = append(last["content"].([]any), blocks...)
				return
			}
		}
		out = append(out, map[string]any{"role": role, "content": blocks})
	}
	for _, x := range msgs {
		m, _ := x.(map[string]any)
		if m == nil {
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "system", "developer":
			if s := text(m["content"]); s != "" {
				system = append(system, s)
			}
		case "tool":
			id, _ := m["tool_call_id"].(string)
			if id == "" {
				id, _ = m["name"].(string)
			}
			push("user", []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": text(m["content"])}})
		case "assistant":
			blocks := []any{}
			if s := text(m["content"]); s != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": s})
			}
			calls, _ := m["tool_calls"].([]any)
			for _, c := range calls {
				cm, _ := c.(map[string]any)
				id, _ := cm["id"].(string)
				name, _ := cm["name"].(string)
				args := cm["arguments"]
				if f, ok := cm["function"].(map[string]any); ok {
					name, _ = f["name"].(string)
					args = f["arguments"]
				}
				var input any = map[string]any{}
				switch a := args.(type) {
				case string:
					_ = json.Unmarshal([]byte(a), &input)
				case map[string]any:
					input = a
				}
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
			}
			if len(blocks) > 0 {
				push("assistant", blocks)
			}
		default:
			push("user", userBlocks(m["content"]))
		}
	}
	return strings.Join(system, "\n\n"), out
}

// text is a message's content as text (a string, or its text parts).
func text(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, p := range c {
			if pm, ok := p.(map[string]any); ok {
				if s, ok := pm["text"].(string); ok {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func userBlocks(v any) []any {
	parts, ok := v.([]any)
	if !ok {
		return []any{map[string]any{"type": "text", "text": text(v)}}
	}
	out := []any{}
	for _, p := range parts {
		pm, _ := p.(map[string]any)
		switch pm["type"] {
		case "text":
			out = append(out, map[string]any{"type": "text", "text": pm["text"]})
		case "image_url":
			iu, _ := pm["image_url"].(map[string]any)
			u, _ := iu["url"].(string)
			if meta, data, ok := strings.Cut(strings.TrimPrefix(u, "data:"), ","); ok && strings.HasPrefix(u, "data:") {
				out = append(out, map[string]any{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": strings.TrimSuffix(meta, ";base64"), "data": data}})
			} else if u != "" {
				out = append(out, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": u}})
			}
		}
	}
	return out
}

func anthropicTools(v any) []any {
	out := []any{}
	for _, x := range openaiTools(v) {
		f, _ := x.(map[string]any)["function"].(map[string]any)
		if f == nil {
			continue
		}
		schema := f["parameters"]
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		t := map[string]any{"name": f["name"], "input_schema": schema}
		if d, ok := f["description"]; ok {
			t["description"] = d
		}
		out = append(out, t)
	}
	return out
}

func (g *Gateway) anthropicChat(ctx context.Context, t target, in map[string]any, o *writer) (result, error) {
	msgs, err := messages(in)
	if err != nil {
		return result{}, err
	}
	system, converted := anthropicMessages(msgs)
	body := map[string]any{"model": t.Model, "messages": converted, "max_tokens": 4096}
	if system != "" {
		body["system"] = system
	}
	for _, k := range []string{"max_tokens", "temperature", "top_p", "top_k"} {
		if v, ok := in[k]; ok && v != nil {
			body[k] = v
		}
	}
	switch s := in["stop"].(type) {
	case string:
		body["stop_sequences"] = []string{s}
	case []any:
		body["stop_sequences"] = s
	}
	if tools := anthropicTools(in["tools"]); len(tools) > 0 {
		body["tools"] = tools
	}
	stream, _ := in["stream"].(bool)
	if stream {
		body["stream"] = true
	}
	res, err := g.post(ctx, t, "/messages", body, nil)
	if err != nil {
		return result{}, err
	}
	defer res.Body.Close()
	if stream {
		return anthropicStream(res, o)
	}
	var out struct {
		Content []struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			ID    string `json:"id"`
			Name  string `json:"name"`
			Input any    `json:"input"`
		} `json:"content"`
		Usage struct {
			In  int `json:"input_tokens"`
			Out int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return result{}, fail(http.StatusBadGateway, 3001, "%s answered something that isn't a message: %v", t.Provider.ID, err)
	}
	r := result{In: out.Usage.In, Out: out.Usage.Out}
	var texts []string
	calls := []any{}
	for _, c := range out.Content {
		switch c.Type {
		case "text":
			texts = append(texts, c.Text)
		case "tool_use":
			calls = append(calls, map[string]any{"id": c.ID, "name": c.Name, "arguments": c.Input})
		}
	}
	answer := map[string]any{"response": strings.Join(texts, ""), "usage": usage(r.In, r.Out)}
	if len(calls) > 0 {
		answer["tool_calls"] = calls
	}
	return r, o.json(answer)
}

func anthropicStream(res *http.Response, o *writer) (result, error) {
	var r result
	type call struct{ id, name, args string }
	calls := map[int]*call{}
	var order []int
	err := events(res.Body, func(data []byte) error {
		var e struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				Usage struct {
					In int `json:"input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Block struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
			Usage struct {
				Out int `json:"output_tokens"`
			} `json:"usage"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &e) != nil {
			return nil
		}
		switch e.Type {
		case "message_start":
			r.In = e.Message.Usage.In
		case "content_block_start":
			if e.Block.Type == "tool_use" {
				calls[e.Index] = &call{id: e.Block.ID, name: e.Block.Name}
				order = append(order, e.Index)
			}
		case "content_block_delta":
			switch e.Delta.Type {
			case "text_delta":
				return o.event(map[string]any{"response": e.Delta.Text})
			case "input_json_delta":
				if c := calls[e.Index]; c != nil {
					c.args += e.Delta.PartialJSON
				}
			}
		case "message_delta":
			r.Out = e.Usage.Out
		case "error":
			return fail(http.StatusBadGateway, 3001, "the stream failed: %s", e.Error.Message)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	last := map[string]any{"response": "", "usage": usage(r.In, r.Out)}
	if len(order) > 0 {
		list := []any{}
		for _, i := range order {
			c := calls[i]
			list = append(list, toolCall(c.id, c.name, c.args))
		}
		last["tool_calls"] = list
	}
	if err := o.event(last); err != nil {
		return r, err
	}
	return r, o.event("[DONE]")
}
