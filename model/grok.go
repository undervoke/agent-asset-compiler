package model

import (
	"context"
	"strings"

	"github.com/undervoke/agent-protocol-kit/tool"
)

// grok reads "grok models", which prints an ID on each line, such as
// "  * grok-4.6 (default)" and "  - grok-4.5".
func grok(ctx context.Context, q Query) ([]Model, error) {
	q.Env = append(q.environment(), "GROK_DISABLE_AUTOUPDATER=1")
	out, err := q.printed(ctx, "grok")
	if err != nil {
		return nil, err
	}
	var list []Model
	_, lines, _ := strings.Cut(out, "Available models:")
	for line := range strings.Lines(lines) {
		if mark, id, found := strings.Cut(strings.TrimSpace(line), " "); found && (mark == "*" || mark == "-") {
			list = append(list, Model{ID: strings.TrimSuffix(id, " (default)")})
		}
	}
	return list, nil
}

func grokCompaction(t Target) Compaction {
	if t.Window == 0 {
		return Compaction{Limits: []string{"Grok Build counts in percent of the window, which the target has to tell"}}
	}
	percent := min(max(t.Tokens*100/t.Window, 1), 100)
	c := Compaction{Scope: t.Scope, Starts: t.Window * percent / 100, Checks: []Checkpoint{BeforeRequest},
		Needs: []string{"a new session, which reads the setting"}}
	if c.Starts != t.Tokens {
		c.Limits = append(c.Limits, "Grok Build takes whole percents of the window")
	}
	key := []string{"session"}
	if t.Scope.Model == "" {
		c.Limits = append(c.Limits, "the one that model has for a model counts more", "a model with another window starts at the same percent of its own")
	} else {
		key = []string{"model", t.Scope.Model}
		c.Needs = append(c.Needs, "Grok Build offers the model, because the setting adds one that it does not know")
	}
	c.Settings = []tool.Setting{{File: "settings", Key: append(key, "auto_compact_threshold_percent"), Value: percent}}
	return c
}
