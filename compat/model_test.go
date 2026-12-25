//go:build compat

package compat

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// reply is what the model answers to one agent request: a tool call when Tool
// is set, otherwise text.
type reply struct {
	Text      string
	Tool      string
	Namespace string // Codex groups the tools of an MCP server in one
	Args      map[string]any
	Used      int  // input tokens the model reports, besides one of output
	Hang      bool // the answer never comes
}

func (r reply) used() int { return max(r.Used, 1) }

// model serves the four wire formats the harnesses speak, so a real harness
// runs a real turn without credentials or paid calls. Requests that offer no
// tools, such as title generation, are answered outside the script.
type model struct {
	*httptest.Server
	t         *testing.T
	mu        sync.Mutex
	script    []reply
	calls     []string
	arrived   chan int
	onSummary func(context.Context, []byte)
}

func newModel(t *testing.T) *model {
	m := &model{t: t, arrived: make(chan int, 100)}
	m.Server = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(func() { m.CloseClientConnections(); m.Close() })
	return m
}

// call returns the body of agent request n, waiting for it to arrive.
func (m *model) call(n int) string {
	m.t.Helper()
	deadline := time.After(60 * time.Second)
	for {
		m.mu.Lock()
		if n < len(m.calls) {
			defer m.mu.Unlock()
			return m.calls[n]
		}
		m.mu.Unlock()
		select {
		case <-m.arrived:
		case <-deadline:
			m.t.Fatalf("model request %d never arrived; got %d", n, m.count())
		}
	}
}

// has reports whether model request n carries text.
func (m *model) has(n int, text string) bool { return strings.Contains(m.call(n), text) }

func (m *model) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *model) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	format := wireFormat(r.URL.Path)
	if format == nil {
		m.other(w, r)
		return
	}
	// Claude validates a set_model with a non-streaming request, which takes a
	// JSON message rather than the event stream of a turn.
	if strings.HasSuffix(r.URL.Path, "/messages") && !strings.Contains(string(body), `"stream":true`) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"msg_v","type":"message","role":"assistant","model":%q,"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`, cmp.Or(requestedModel(body), "fake"))
		return
	}
	if m.onSummary != nil && summarizes.Match(body) {
		m.onSummary(r.Context(), body)
	}
	next, n := m.next(body)
	if next.Args == nil {
		next.Args = map[string]any{}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if next.Hang {
		<-r.Context().Done()
		return
	}
	format(w, next, n, cmp.Or(requestedModel(body), "fake"))
}

// requestedModel is the model a request asks for, which the answer names.
func requestedModel(body []byte) string {
	var request struct{ Model string }
	if json.Unmarshal(body, &request) != nil {
		return ""
	}
	return request.Model
}

// next returns the reply to a request, and its number among those of the agent.
func (m *model) next(body []byte) (reply, int) {
	if summarizes.Match(body) {
		return reply{Text: summary}, -1
	}
	if !offersTools(body) || titles.Match(body) {
		return reply{Text: "ok"}, -1
	}
	m.mu.Lock()
	next, n := reply{Text: "done"}, len(m.calls)
	m.calls = append(m.calls, string(body))
	if n < len(m.script) {
		next = m.script[n]
	}
	m.mu.Unlock()
	m.arrived <- n
	return next, n
}

// summarizes tells the request for a summary, by what each harness writes
// there. The others offer no tools, but some do.
var summarizes = regexp.MustCompile(`create a detailed summary of the conversation|MUST summarize the conversation above|Write a continuation summary|CONTEXT CHECKPOINT COMPACTION|Create a concise checkpoint|creating a context checkpoint|Update the existing (checkpoint|structured summary)`)

// titles tells the request for a title of Grok Build, which offers a tool for it.
var titles = regexp.MustCompile(`"name":"session_title"`)

// summary has the form that each harness takes one in.
const (
	summarized = "APK-SUMMARY"
	summary    = "<summary>\n## Objective\n- " + summarized + "\n</summary>"
)

func offersTools(body []byte) bool {
	var request struct {
		Tools []json.RawMessage `json:"tools"`
		Input []struct{ Type string }
	}
	return json.Unmarshal(body, &request) == nil && (len(request.Tools) > 0 || len(request.Input) > 0 && request.Input[0].Type == "additional_tools")
}

func (m *model) other(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/count_tokens"):
		fmt.Fprint(w, `{"input_tokens":1}`)
	case strings.HasSuffix(r.URL.Path, ":countTokens"):
		fmt.Fprint(w, `{"totalTokens":1}`)
	case strings.HasSuffix(r.URL.Path, "/models"):
		fmt.Fprint(w, `{"data":[],"models":[]}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{}`)
	}
}

func wireFormat(path string) func(io.Writer, reply, int, string) {
	switch {
	case strings.HasSuffix(path, "/messages"):
		return anthropic
	case strings.HasSuffix(path, "/chat/completions"):
		return chatCompletions
	case strings.HasSuffix(path, "/responses"):
		return responses
	case strings.Contains(path, ":streamGenerateContent"), strings.Contains(path, ":generateContent"):
		return gemini
	}
	return nil
}

func event(w io.Writer, name string, data map[string]any) {
	body, _ := json.Marshal(data)
	if name != "" {
		fmt.Fprintf(w, "event: %s\n", name)
	}
	fmt.Fprintf(w, "data: %s\n\n", body)
}

func anthropic(w io.Writer, r reply, n int, model string) {
	send := func(kind string, data map[string]any) {
		data["type"] = kind
		event(w, kind, data)
	}
	send("message_start", map[string]any{"message": map[string]any{
		"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": model, "content": []any{},
		"stop_reason": nil, "usage": map[string]int{"input_tokens": r.used(), "output_tokens": 1}}})
	stop, block, delta := "end_turn", map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": r.Text}
	if r.Tool != "" {
		args, _ := json.Marshal(r.Args)
		stop = "tool_use"
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", n), "name": r.Tool, "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": string(args)}
	}
	send("content_block_start", map[string]any{"index": 0, "content_block": block})
	send("content_block_delta", map[string]any{"index": 0, "delta": delta})
	send("content_block_stop", map[string]any{"index": 0})
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 1}})
	send("message_stop", map[string]any{})
}

func chatCompletions(w io.Writer, r reply, n int, _ string) {
	delta, finish := map[string]any{"role": "assistant", "content": r.Text}, "stop"
	if r.Tool != "" {
		args, _ := json.Marshal(r.Args)
		finish = "tool_calls"
		delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", n), "type": "function",
			"function": map[string]string{"name": r.Tool, "arguments": string(args)}}}}
	}
	chunk := func(delta map[string]any, finish any) {
		event(w, "", map[string]any{"id": fmt.Sprintf("chatcmpl_%d", n), "object": "chat.completion.chunk", "created": 1, "model": "fake",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
			"usage":   map[string]int{"prompt_tokens": r.used(), "completion_tokens": 1, "total_tokens": r.used() + 1}})
	}
	chunk(delta, nil)
	chunk(map[string]any{}, finish)
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func responses(w io.Writer, r reply, n int, _ string) {
	id := fmt.Sprintf("resp_%d", n)
	item := map[string]any{"type": "message", "id": fmt.Sprintf("item_%d", n), "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": r.Text, "annotations": []any{}}}}
	if r.Tool != "" {
		args, _ := json.Marshal(r.Args)
		item = map[string]any{"type": "function_call", "id": fmt.Sprintf("item_%d", n), "call_id": fmt.Sprintf("call_%d", n),
			"name": r.Tool, "arguments": string(args), "status": "completed"}
		if r.Namespace != "" {
			item["namespace"] = r.Namespace
		}
	}
	event(w, "response.created", map[string]any{"type": "response.created", "response": map[string]any{"id": id}})
	event(w, "response.output_item.done", map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
	event(w, "response.completed", map[string]any{"type": "response.completed", "response": map[string]any{"id": id,
		"usage": map[string]any{"input_tokens": r.used(), "output_tokens": 1, "total_tokens": r.used() + 1}}})
}

func gemini(w io.Writer, r reply, _ int, _ string) {
	part := map[string]any{"text": r.Text}
	if r.Tool != "" {
		part = map[string]any{"functionCall": map[string]any{"name": r.Tool, "args": r.Args}}
	}
	event(w, "", map[string]any{
		"candidates": []any{map[string]any{"index": 0, "finishReason": "STOP",
			"content": map[string]any{"role": "model", "parts": []any{part}}}},
		"usageMetadata": map[string]int{"promptTokenCount": r.used(), "candidatesTokenCount": 1, "totalTokenCount": r.used() + 1},
	})
}
