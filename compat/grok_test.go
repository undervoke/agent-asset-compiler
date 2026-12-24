//go:build compat

package compat

import (
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

func grokRig(t *testing.T) *rig {
	m := newModel(t)
	// Without a proxy that answers, nothing reaches the servers of Grok Build.
	r := newRig(t, m, "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "GROK_DISABLE_AUTOUPDATER=1")
	set := func(value any, key ...string) { r.toml(".grok/config.toml", value, key...) }
	set(false, "features", "telemetry")
	set("fake", "models", "default")
	set(m.URL+"/v1", "model", "fake", "base_url")
	set("local", "model", "fake", "api_key")
	set("chat_completions", "model", "fake", "api_backend")
	set(128000, "model", "fake", "context_window")
	return r
}

func grokTool(command string) reply {
	return reply{Tool: "Shell", Args: map[string]any{"command": command, "description": "run"}}
}

func grokACP(r *rig, options ...string) *message.Worker {
	return r.acp(session.GrokACP, nil, "grok", append(options, "agent", "stdio")...)
}

func TestGrokInteractiveSession(t *testing.T) {
	r := grokRig(t)
	r.m.script = []reply{r.identifyWith(grokTool)}
	r.terminal("grok", "--always-approve", "--trust", "OPEN-0")
	r.m.call(1)
	r.lists(session.GrokCLI, r.recipient())
}
