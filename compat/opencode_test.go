//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/internal/opencode"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

func openCodeRig(t *testing.T) *rig {
	m := newModel(t)
	r := newRig(t, m)
	r.writeJSON(".config/opencode/opencode.json", map[string]any{"model": "fake/fake", "autoupdate": false,
		// A session that starts before the fake provider is ready otherwise runs
		// on a hosted model of OpenCode, whose calls are real.
		"policies": []any{map[string]string{"action": "provider.use", "resource": "*", "effect": "deny"},
			map[string]string{"action": "provider.use", "resource": "fake", "effect": "allow"}},
		"providers": map[string]any{"fake": map[string]any{"package": "@opencode/ai/providers/openai-compatible",
			"settings": map[string]any{"baseURL": m.URL + "/v1", "apiKey": "fake"},
			"models": map[string]any{"fake": map[string]any{"capabilities": map[string]any{"tools": true, "input": []string{"text"}, "output": []string{"text"}},
				"limit": map[string]any{"context": 100000, "input": 80000, "output": 8000}}}}}})
	return r
}

func (r *rig) openCodeService() (service opencode.Server) {
	readJSON(filepath.Join(r.home, ".local/state/opencode/service.json"), &service)
	return service
}

// startOpenCode opens one session in a new service.
func startOpenCode(r *rig) session.Identity {
	r.stream(func([]byte) {}, "opencode", "serve", "--service", "--port", "0")
	r.wait("the service", func() bool { return r.openCodeService().URL != "" })
	return r.createOpenCode(map[string]any{"location": map[string]string{"directory": r.work}})
}

func (r *rig) createOpenCode(options map[string]any) session.Identity {
	r.t.Helper()
	service := r.openCodeService()
	body, _ := json.Marshal(options)
	var created struct{ Data struct{ ID string } }
	// The service can publish its address while it still returns service_starting.
	r.wait("the service to accept sessions", func() bool {
		response, err := service.Do(r.t.Context(), http.MethodPost, "/api/session", body)
		if err != nil {
			return false
		}
		defer response.Body.Close()
		if response.StatusCode == http.StatusServiceUnavailable {
			return false
		}
		answer, _ := io.ReadAll(response.Body)
		if json.Unmarshal(answer, &created) != nil || created.Data.ID == "" {
			r.t.Fatalf("create session: %s %s", response.Status, answer)
		}
		return true
	})
	return session.Identity{Harness: "opencode", ID: created.Data.ID}
}

func (r *rig) promptOpenCode() session.Identity {
	r.t.Helper()
	id := startOpenCode(r)
	receipt, err := message.Inject(context.Background(), r.connect(id), message.Message{Text: "OPEN-0"})
	if err != nil || receipt.Outcome == message.Rejected {
		r.t.Fatalf("prompt: %+v %v", receipt, err)
	}
	return id
}

func openCodeTool(command string) reply {
	return reply{Tool: "shell", Args: map[string]any{"command": command, "description": "run"}}
}

// approveOpenCode answers the session's pending permission request.
func (r *rig) approveOpenCode(id session.Identity) {
	service, path := r.openCodeService(), "/api/session/"+id.ID+"/permission"
	var pending []struct{ ID string }
	r.wait("the permission request", func() bool {
		service.Get(r.t.Context(), path, &pending)
		return len(pending) > 0 || r.m.count() > 1
	})
	if len(pending) != 1 || r.exists("work/asked") {
		r.t.Fatalf("the call did not wait for approval: %+v", pending)
	}
	r.asked.Add(1)
	response, err := service.Do(r.t.Context(), http.MethodPost, path+"/"+pending[0].ID+"/reply", []byte(`{"decision":"once"}`))
	if err != nil {
		r.t.Fatal(err)
	}
	response.Body.Close()
}
