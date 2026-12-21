//go:build compat

package compat

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/session"
)

func openCodeRig(t *testing.T) *rig {
	m := newModel(t)
	r := newRig(t, m)
	r.writeJSON(".config/opencode/opencode.json", map[string]any{"model": "fake/fake", "autoupdate": false,
		"providers": map[string]any{"fake": map[string]any{"package": "@opencode/ai/providers/openai-compatible",
			"settings": map[string]any{"baseURL": m.URL + "/v1", "apiKey": "fake"},
			"models": map[string]any{"fake": map[string]any{"capabilities": map[string]any{"tools": true, "input": []string{"text"}, "output": []string{"text"}},
				"limit": map[string]any{"context": 100000, "output": 8000}}}}}})
	return r
}

func openCodeRigAsking(t *testing.T) *rig {
	r := openCodeRig(t)
	config := map[string]any{}
	path := ".config/opencode/opencode.json"
	readJSON(filepath.Join(r.home, path), &config)
	config["permissions"] = []any{map[string]string{"action": "shell", "resource": "*", "effect": "ask"}}
	r.writeJSON(path, config)
	return r
}

type openCodeService struct{ URL, Password string }

// serveOpenCode starts a background service of the rig's own.
func serveOpenCode(r *rig) (service openCodeService) {
	path := filepath.Join(r.home, ".local/state/opencode/service.json")
	os.Remove(path)
	r.stream(func([]byte) {}, "opencode", "serve", "--service", "--port", "0")
	r.wait("the service", func() bool { return readJSON(path, &service) == nil && service.URL != "" })
	return service
}

// startOpenCode opens one session in a new service.
func startOpenCode(r *rig) session.Identity {
	service := serveOpenCode(r)
	body, _ := json.Marshal(map[string]any{"location": map[string]string{"directory": r.work}})
	var created struct{ Data struct{ ID string } }
	// A request right after the service registered once got no session.
	r.wait("a session", func() bool {
		request, _ := http.NewRequest(http.MethodPost, service.URL+"/api/session", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.SetBasicAuth("opencode", service.Password)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return false
		}
		defer response.Body.Close()
		answer, _ := io.ReadAll(response.Body)
		json.Unmarshal(answer, &created)
		if created.Data.ID == "" {
			r.t.Logf("not opened: %s %s", response.Status, answer)
		}
		return created.Data.ID != ""
	})
	return session.Identity{Harness: "opencode", ID: created.Data.ID}
}

func openCodeBlock(r *rig) reply { return openCodeTool(r.blocker()) }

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
	json.Unmarshal(call(http.MethodGet, "", nil), &pending)
	if len(pending.Data) != 1 {
		r.t.Fatalf("pending: %+v", pending)
	}
	call(http.MethodPost, "/"+pending.Data[0].ID+"/reply", []byte(`{"decision":"once"}`))
}
