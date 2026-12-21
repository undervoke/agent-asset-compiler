//go:build compat

package compat

import (
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

func piRig(t *testing.T) *rig {
	m := newModel(t)
	r := newRig(t, m, "PI_OFFLINE=1", "PI_SKIP_VERSION_CHECK=1")
	r.writeJSON(".pi/agent/models.json", map[string]any{"providers": map[string]any{"fake": map[string]any{
		"baseUrl": m.URL + "/v1", "apiKey": "fake", "api": "openai-completions", "models": []any{map[string]any{"id": "fake"}}}}})
	r.writeJSON(".pi/agent/settings.json", map[string]any{"defaultProvider": "fake", "defaultModel": "fake", "defaultProjectTrust": "always"})
	return r
}

func piBlock(r *rig) reply { return piTool(r.blocker()) }

func piRPC(r *rig, args ...string) *message.Worker {
	return r.worker(session.PiRPC, "", "pi", append([]string{"--mode", "rpc"}, args...)...)
}

func piTool(command string) reply {
	return reply{Tool: "bash", Args: map[string]any{"command": command}}
}
