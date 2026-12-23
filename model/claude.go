package model

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// claude asks over the control protocol of stream-json, which the Agent SDK
// uses too.
func claude(ctx context.Context, q Query) ([]Model, error) {
	var offered struct {
		Models []struct {
			Value, DisplayName    string
			SupportedEffortLevels []string
		}
	}
	if err := q.control(ctx, "initialize", &offered); err != nil {
		return nil, err
	}
	var list []Model
	for _, m := range offered.Models {
		// A model that comes without levels takes none: Claude Code then leaves
		// the effort out of its requests, whatever the session asks for.
		one := Model{ID: m.Value, Name: m.DisplayName, Efforts: append([]string{}, m.SupportedEffortLevels...)}
		if slices.Contains(q.Windows, m.Value) {
			var err error
			if one.ContextWindow, err = q.claudeWindow(ctx, m.Value); err != nil {
				return nil, err
			}
		}
		list = append(list, one)
	}
	return list, nil
}

// claudeWindow starts a session with the model, because a running one that
// switches to it can send it a prompt to try it.
func (q Query) claudeWindow(ctx context.Context, model string) (int, error) {
	// A setting for compaction narrows the reported window, and this variable
	// wins over all of them. The window of the model caps it.
	q.Env = append(q.environment(), "CLAUDE_CODE_AUTO_COMPACT_WINDOW=100000000")
	q.Args = append(slices.Clip(q.Args), "--model", model)
	var usage struct{ RawMaxTokens int }
	err := q.control(ctx, "get_context_usage", &usage)
	return usage.RawMaxTokens, err
}

type claudeAnswer struct {
	Type     string
	Response struct {
		Error    string
		Response json.RawMessage
	}
}

// control sends one request to a session of its own.
func (q Query) control(ctx context.Context, request string, result any) error {
	p, err := q.claudeSession(ctx)
	if err != nil {
		return err
	}
	defer p.close()
	return p.claudeControl(request, result)
}

// claudeSession starts a session without a file, which answers until it is
// closed.
func (q Query) claudeSession(ctx context.Context) (*process, error) {
	return start(q.command(ctx, "claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--tools", "", "--settings", `{"disableAllHooks":true}`))
}

func (p *process) claudeControl(request string, result any) error {
	answer, err := ask(p, map[string]any{"type": "control_request", "request_id": request, "request": map[string]string{"subtype": request}},
		func(a claudeAnswer) bool { return a.Type == "control_response" })
	switch {
	case err != nil:
		return err
	case answer.Response.Error != "":
		return fmt.Errorf("claude: %s: %s", request, answer.Response.Error)
	}
	return json.Unmarshal(answer.Response.Response, result)
}
