//go:build compat

package compat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

func agyRig(t *testing.T) *rig {
	m := newModel(t)
	r := newRig(t, m, "GEMINI_API_KEY=fake", "GOOGLE_GEMINI_BASE_URL="+m.URL)
	r.writeJSON(".gemini/antigravity-cli/cache/onboarding.json", map[string]any{"consumerOnboardingComplete": true, "onboardingComplete": true})
	r.writeJSON(".gemini/antigravity-cli/settings.json", map[string]any{"colorScheme": "dark", "modelProvider": "gemini", "trustedWorkspaces": []string{r.work}, "toolPermission": "always-proceed"})
	return r
}

func agyTool(command string) reply {
	return reply{Tool: "run_command", Args: map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 10000, "toolSummary": "run"}}
}

// agyACP starts a worker, opens a new conversation or the given one, and allows
// every tool.
func agyACP(r *rig, resume ...string) *message.Worker {
	var w *message.Worker
	opened, ready := make(chan string, 1), make(chan struct{})
	var send func(any)
	stdin := r.stream(func(line []byte) {
		var frame struct {
			ID     json.RawMessage
			Method string
			Result struct {
				SessionID string `json:"sessionId"`
			}
			Error json.RawMessage
		}
		json.Unmarshal(line, &frame)
		if frame.Method == "session/request_permission" {
			r.asked.Add(1)
			send(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": "allow"}}})
		}
		if string(frame.ID) == "2" {
			id := frame.Result.SessionID
			if len(resume) > 0 && frame.Error == nil {
				id = resume[0]
			}
			opened <- id
			<-ready
		}
		if w != nil {
			w.Observe(line)
		}
	}, "agy", "acp")
	send = func(frame any) { json.NewEncoder(stdin).Encode(frame) }
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}})
	open, params := "session/new", map[string]any{"cwd": r.work, "mcpServers": []any{}}
	if len(resume) > 0 {
		open, params["sessionId"] = "session/load", resume[0]
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": open, "params": params})
	id := <-opened
	if id == "" {
		close(ready)
		r.t.Fatal("Antigravity ACP did not open the session")
	}
	w, err := message.NewWorker(session.AntigravityACP, "", id, stdin)
	if err != nil {
		r.t.Fatal(err)
	}
	close(ready)
	return w
}

// agyTerminal opens a conversation, which gets its ID with the first prompt.
func agyTerminal(r *rig) session.Identity {
	r.terminal("agy", "--no-server", "--dangerously-skip-permissions", "-i", "OPEN-0")
	r.m.call(0)
	var id string
	r.wait("the conversation", func() bool {
		locks, _ := os.ReadDir(filepath.Join(r.home, ".gemini/antigravity-cli/presence"))
		for _, lock := range locks {
			id = strings.TrimSuffix(lock.Name(), ".lock")
		}
		return id != ""
	})
	return session.Identity{Harness: "antigravity", ID: id}
}
