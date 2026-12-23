package model

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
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

// claudeStarts reads what a session reports before its first answer.
func claudeStarts(ctx context.Context, q CompactionQuery) (int, error) {
	// A percentage override moves where Claude Code compacts, but not what it
	// reports. Delete both checks for it when get_context_usage follows it.
	const override = "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"
	overridden := func(entry string) bool {
		value, found := strings.CutPrefix(entry, override+"=")
		return found && value != ""
	}
	if !q.AllowProvider || slices.ContainsFunc(q.environment(), overridden) {
		return 0, nil
	}
	q.Args = append(slices.Clip(q.Args), "--model", q.Model.ID)
	p, err := q.claudeSession(ctx)
	if err != nil {
		return 0, err
	}
	defer p.close()
	// The env of the settings files, whose values come back as strings.
	var settings struct {
		Effective struct{ Env map[string]string }
	}
	if err := p.claudeControl(claudeRequest{Subtype: "get_settings"}, &settings); err != nil || settings.Effective.Env[override] != "" {
		return 0, err
	}
	// Claude Code can answer before its server told it whether a model has a
	// window ahead, and the answer does not say so. A summary counts no tokens
	// at the provider, so asking again costs nothing.
	for range 20 {
		var usage struct {
			IsAutoCompactEnabled                                bool
			AutocompactSource                                   string
			RawMaxTokens, AutoCompactThreshold, AutoWindowAhead int
		}
		if err := p.claudeControl(claudeRequest{Subtype: "get_context_usage", Detail: "summary"}, &usage); err != nil || !usage.IsAutoCompactEnabled {
			return 0, err
		}
		// Until the first answer, a model with a window ahead still reports the
		// threshold of its whole window. A large first turn can widen that window.
		if usage.AutoWindowAhead > 0 {
			return usage.AutoWindowAhead - (usage.RawMaxTokens - usage.AutoCompactThreshold), nil
		}
		if usage.AutocompactSource != "model-default" {
			return usage.AutoCompactThreshold, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return 0, nil
}

type claudeRequest struct {
	Subtype string `json:"subtype"`
	Detail  string `json:"detail,omitempty"`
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
	return p.claudeControl(claudeRequest{Subtype: request}, result)
}

// claudeSession starts a session without a file, which answers until it is
// closed.
func (q Query) claudeSession(ctx context.Context) (*process, error) {
	return start(q.command(ctx, "claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--tools", "", "--settings", `{"disableAllHooks":true}`))
}

func (p *process) claudeControl(request claudeRequest, result any) error {
	answer, err := ask(p, map[string]any{"type": "control_request", "request_id": request.Subtype, "request": request},
		func(a claudeAnswer) bool { return a.Type == "control_response" })
	switch {
	case err != nil:
		return err
	case answer.Response.Error != "":
		return fmt.Errorf("claude: %s: %s", request.Subtype, answer.Response.Error)
	}
	return json.Unmarshal(answer.Response.Response, result)
}
