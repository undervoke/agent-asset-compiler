//go:build compat

package compat

import (
	"context"
	"testing"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/session"
)

func codexRig(t *testing.T) *rig { return codexRigWith(t, "never", "danger-full-access") }

// codexRigAsking keeps commands in a read-only sandbox, so one that writes
// needs permission.
func codexRigAsking(t *testing.T) *rig { return codexRigWith(t, "on-request", "read-only") }

func codexRigWith(t *testing.T, approval, sandbox string) *rig {
	m := newModel(t)
	r := newRig(t, m)
	r.toml(".codex/config.toml", "fake", "model")
	r.toml(".codex/config.toml", "fake", "model_provider")
	r.toml(".codex/config.toml", approval, "approval_policy")
	r.toml(".codex/config.toml", sandbox, "sandbox_mode")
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
func (r *rig) codexExec(prompt string, args ...string) {
	r.t.Helper()
	cmd := r.command(codex.Executable, append([]string{"exec", "--skip-git-repo-check", "--dangerously-bypass-hook-trust"}, append(args, prompt)...)...)
	if output, err := cmd.CombinedOutput(); err != nil || r.t.Failed() {
		r.t.Fatalf("codex exec: %v\n%s", err, output)
	}
}

// startCodex stores one finished thread.
func startCodex(r *rig) session.Identity {
	t := r.t
	client, err := codex.Start(context.Background(), codex.Executable, r.vars)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var started struct{ Thread struct{ ID string } }
	if err := client.Call("thread/start", map[string]any{"cwd": r.work}, &started); err != nil {
		t.Fatal(err)
	}
	var turn struct{}
	if err := client.Call("turn/start", map[string]any{"threadId": started.Thread.ID,
		"input": []any{map[string]any{"type": "text", "text": "OPEN-0", "text_elements": []any{}}}}, &turn); err != nil {
		t.Fatal(err)
	}
	r.m.call(0)
	// An App Server that ends during a turn interrupts it, and the thread then
	// keeps its queue until the user goes on.
	r.wait("the turn to finish", func() bool {
		var turns struct{ Data []struct{ Status string } }
		return client.Call("thread/turns/list", map[string]any{"threadId": started.Thread.ID}, &turns) == nil && len(turns.Data) > 0 && turns.Data[0].Status == "completed"
	})
	return session.Identity{Harness: "codex", ID: started.Thread.ID}
}
