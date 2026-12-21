//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
)

func codexRig(t *testing.T) *rig {
	m := newModel(t)
	r := newRig(t, m)
	r.toml(".codex/config.toml", "fake", "model")
	r.toml(".codex/config.toml", "fake", "model_provider")
	r.toml(".codex/config.toml", "never", "approval_policy")
	r.toml(".codex/config.toml", "danger-full-access", "sandbox_mode")
	r.toml(".codex/config.toml", "fake", "model_providers", "fake", "name")
	r.toml(".codex/config.toml", m.URL+"/v1", "model_providers", "fake", "base_url")
	r.toml(".codex/config.toml", "responses", "model_providers", "fake", "wire_api")
	// The interactive CLI would leave a daemon running after the case.
	r.toml(".codex/config.toml", false, "features", "daemon_auto_start")
	r.toml(".codex/config.toml", "trusted", "projects", r.work, "trust_level")
	r.vars = append(r.vars, "CODEX_HOME="+r.home+"/.codex")
	return r
}

func codexTool(command string) reply {
	return reply{Tool: "exec_command", Args: map[string]any{"cmd": command}}
}

// codexExec runs one turn without the interactive hook review.
func (r *rig) codexExec() {
	r.t.Helper()
	cmd := r.command(codex.Executable, "exec", "--skip-git-repo-check", "--dangerously-bypass-hook-trust", "OPEN-0")
	if output, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("codex exec: %v\n%s", err, output)
	}
}

// trustCodexHooks accepts the installed hooks as a user does in Codex Desktop.
func (r *rig) trustCodexHooks() {
	client, err := codex.Start(context.Background(), codex.Executable, r.vars)
	if err != nil {
		r.t.Fatal(err)
	}
	defer client.Close()
	var listed struct {
		Data []struct {
			Hooks []struct{ Key, CurrentHash string }
		}
	}
	if err := client.Call("hooks/list", map[string]any{"cwds": []string{r.work}}, &listed); err != nil {
		r.t.Fatal(err)
	}
	for _, hook := range listed.Data[0].Hooks {
		r.toml(".codex/config.toml", hook.CurrentHash, "hooks", "state", hook.Key, "trusted_hash")
	}
}

// codexServer starts a turn on the bundled App Server and returns a way to
// approve a pending command without guessing when a terminal prompt appears.
func (r *rig) codexServer(thread map[string]any) func() {
	opened := make(chan string, 1)
	approval := make(chan json.RawMessage, 1)
	stdin := r.stream(func(line []byte) {
		var frame struct {
			ID     json.RawMessage
			Method string
			Result struct{ Thread struct{ ID string } }
		}
		json.Unmarshal(line, &frame)
		if frame.Method == "item/commandExecution/requestApproval" {
			approval <- frame.ID
		}
		if frame.Result.Thread.ID != "" {
			opened <- frame.Result.Thread.ID
		}
	}, codex.Executable, "app-server", "--listen", "stdio://")
	send := func(frame map[string]any) { json.NewEncoder(stdin).Encode(frame) }
	thread["cwd"] = r.work
	send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"clientInfo": map[string]string{"name": "agent-protocol-kit", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true}}})
	send(map[string]any{"method": "initialized"})
	send(map[string]any{"id": 2, "method": "thread/start", "params": thread})
	send(map[string]any{"id": 3, "method": "turn/start", "params": map[string]any{"threadId": <-opened,
		"input": []any{map[string]any{"type": "text", "text": "OPEN-0", "text_elements": []any{}}}}})
	return func() {
		r.wait("the command approval", func() bool { return len(approval) > 0 || r.m.count() > 1 })
		if len(approval) == 0 || r.exists("work/asked") {
			r.t.Fatal("the call did not wait for approval")
		}
		r.asked.Add(1)
		send(map[string]any{"id": <-approval, "result": map[string]string{"decision": "accept"}})
	}
}
