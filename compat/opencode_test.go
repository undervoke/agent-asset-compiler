//go:build compat

package compat

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"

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

type openCodeService struct{ URL, Password string }

// startOpenCode opens one session in a new service.
func startOpenCode(r *rig) session.Identity {
	var service openCodeService
	path := filepath.Join(r.home, ".local/state/opencode/service.json")
	r.stream(func([]byte) {}, "opencode", "serve", "--service", "--port", "0")
	r.wait("the service", func() bool { return readJSON(path, &service) == nil && service.URL != "" })

	body, _ := json.Marshal(map[string]any{"location": map[string]string{"directory": r.work}})
	var created struct{ Data struct{ ID string } }
	// The service can publish its address while it still returns service_starting.
	r.wait("the service to accept sessions", func() bool {
		request, _ := http.NewRequest(http.MethodPost, service.URL+"/api/session", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.SetBasicAuth("opencode", service.Password)
		response, err := http.DefaultClient.Do(request)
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
	receipt, err := message.Inject(context.Background(), r.connect(id), message.Message{Kind: message.User, Text: "OPEN-0"})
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
	var service openCodeService
	readJSON(filepath.Join(r.home, ".local/state/opencode/service.json"), &service)
	call := func(method, path string, body []byte) []byte {
		request, _ := http.NewRequest(method, service.URL+"/api/session/"+id.ID+"/permission"+path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.SetBasicAuth("opencode", service.Password)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			r.t.Fatal(err)
		}
		defer response.Body.Close()
		content, _ := io.ReadAll(response.Body)
		return content
	}
	var pending struct{ Data []struct{ ID string } }
	r.wait("the permission request", func() bool {
		json.Unmarshal(call(http.MethodGet, "", nil), &pending)
		return len(pending.Data) > 0 || r.m.count() > 1
	})
	if len(pending.Data) != 1 || r.exists("work/asked") {
		r.t.Fatalf("the call did not wait for approval: %+v", pending)
	}
	r.asked.Add(1)
	call(http.MethodPost, "/"+pending.Data[0].ID+"/reply", []byte(`{"decision":"once"}`))
}
