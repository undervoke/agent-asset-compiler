package model

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// codexCatalog is what the bundled CLI has about a model beyond what its App
// Server lists.
type codexCatalog struct {
	Slug               string
	ContextWindow      int    `json:"context_window"`
	ToolMode           string `json:"tool_mode"`
	SupportsSearchTool *bool  `json:"supports_search_tool"`
}

// codexDesktop asks the App Server of the bundled CLI, which knows what the
// user is offered. A signed-in one renews its models_cache.json as any Codex
// does.
func codexDesktop(ctx context.Context, q Query) ([]Model, error) {
	catalog, err := q.codexCatalog(ctx)
	if err != nil {
		return nil, err
	}
	client, err := codex.Probe(ctx, q.Dir, q.environment(), q.Args...)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	var list []Model
	for params := map[string]any{}; ; {
		var page struct {
			Data []struct {
				Model, DisplayName, DefaultReasoningEffort string
				SupportedReasoningEfforts                  []struct{ ReasoningEffort string }
			}
			NextCursor string
		}
		if err := client.Call("model/list", params, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			one := Model{ID: m.Model, Name: m.DisplayName, Efforts: []string{}, DefaultEffort: m.DefaultReasoningEffort}
			for _, effort := range m.SupportedReasoningEfforts {
				one.Efforts = append(one.Efforts, effort.ReasoningEffort)
			}
			catalog[m.Model].complete(&one)
			list = append(list, one)
		}
		if page.NextCursor == "" {
			return list, nil
		}
		params["cursor"] = page.NextCursor
	}
}

func (q Query) codexCatalog(ctx context.Context) (map[string]codexCatalog, error) {
	out, err := q.command(ctx, codex.Executable, "debug", "models").Output()
	if err != nil {
		return nil, fmt.Errorf("codex debug models: %w", err)
	}
	var printed struct{ Models []codexCatalog }
	if err := json.Unmarshal(out, &printed); err != nil {
		return nil, fmt.Errorf("codex debug models: %w", err)
	}
	catalog := map[string]codexCatalog{}
	for _, m := range printed.Models {
		catalog[m.Slug] = m
	}
	return catalog, nil
}

// complete adds the window and the condition, whose names and values are those
// of tool/access.tsv.
func (c codexCatalog) complete(m *Model) {
	m.ContextWindow = c.ContextWindow
	m.Condition = tool.Condition{}
	if c.ToolMode != "" {
		m.Condition["tool_mode"] = c.ToolMode
	} else {
		m.Needs = append(m.Needs, "the features code_mode and code_mode_only, which decide tool_mode for this model")
	}
	if c.SupportsSearchTool != nil {
		m.Condition["tool_search"] = map[bool]string{true: "on", false: "off"}[*c.SupportsSearchTool]
	} else {
		m.Needs = append(m.Needs, "whether the model has tool_search")
	}
}
