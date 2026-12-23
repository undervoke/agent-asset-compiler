package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// piLevels are the levels of Pi. One of extra is offered only when a model
// names a value for it, and any other unless the model rules it out.
var piLevels = []struct {
	name  string
	extra bool
}{{"off", false}, {"minimal", false}, {"low", false}, {"medium", false}, {"high", false}, {"xhigh", true}, {"max", true}}

type piModel struct {
	ID, Provider, Name string
	ContextWindow      int
	Reasoning          bool
	ThinkingLevelMap   map[string]*string
}

type piAnswer struct {
	Type, ID, Error string
	Data            struct{ Models []piModel }
}

// pi reads the models as Pi holds them, and works out the levels from that. Pi
// tells them only for the model it has selected, and selecting each one would
// run the handlers of extensions.
func pi(ctx context.Context, q Query) ([]Model, error) {
	p, err := start(q.command(ctx, "pi", "--mode", "rpc", "--no-session", "--no-mcp"))
	if err != nil {
		return nil, err
	}
	defer p.close()
	answer, err := ask(p, map[string]string{"id": "models", "type": "get_available_models"}, func(a piAnswer) bool { return a.Type == "response" && a.ID == "models" })
	if err != nil {
		return nil, err
	}
	if answer.Error != "" {
		return nil, errors.New("pi: " + answer.Error)
	}
	var list []Model
	for _, m := range answer.Data.Models {
		list = append(list, Model{ID: m.Provider + "/" + m.ID, Name: m.Name, ContextWindow: m.ContextWindow, Efforts: m.levels()})
	}
	return list, nil
}

// Pi exposes its merged settings to extensions. Ask its resolver about the
// listed model without selecting it, even when an extension supplied it.
const piReserve = `import { SettingsManager } from "@earendil-works/pi-coding-agent";
export default function (pi) {
  pi.on("session_start", (_, ctx) => {
    const settings = SettingsManager.inMemory(pi.getSettings());
    const { enabled, reserveTokens } = settings.getCompactionSettings({
      provider: process.env.APK_PROVIDER, id: process.env.APK_MODEL
    });
    if (enabled) ctx.ui.setStatus("apk-reserve", String(reserveTokens));
  });
}`

func piStarts(ctx context.Context, q CompactionQuery) (int, error) {
	dir, err := os.MkdirTemp("", "apk-pi-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "reserve.mjs")
	if err := os.WriteFile(path, []byte(piReserve), 0600); err != nil {
		return 0, err
	}
	provider, id, _ := strings.Cut(q.Model.ID, "/")
	cmd := q.command(ctx, "pi", "--mode", "rpc", "--no-session", "--no-mcp", "--offline", "--no-extensions", "-e", path)
	// jiti and Node would each keep a compiled copy of every temporary path.
	cmd.Env = append(cmd.Env, "APK_PROVIDER="+provider, "APK_MODEL="+id, "JITI_FS_CACHE=false", "NODE_DISABLE_COMPILE_CACHE=1")
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("pi: %w: %s", err, strings.TrimSpace(said.String()))
	}
	for line := range bytes.Lines(out) {
		var status struct {
			StatusKey string
			Reserve   int `json:"statusText,string"`
		}
		if json.Unmarshal(line, &status) == nil && status.StatusKey == "apk-reserve" {
			return q.Model.ContextWindow - status.Reserve, nil
		}
	}
	return 0, nil
}

func (m piModel) levels() []string {
	if !m.Reasoning {
		return []string{"off"}
	}
	var list []string
	for _, level := range piLevels {
		if value, named := m.ThinkingLevelMap[level.name]; value != nil || !named && !level.extra {
			list = append(list, level.name)
		}
	}
	return list
}
