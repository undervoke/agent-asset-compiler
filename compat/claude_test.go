//go:build compat

package compat

import (
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

const claudeKey = "sk-ant-fake-key-for-local-model-0000000000"

func claudeRig(t *testing.T) *rig {
	m := newModel(t)
	r := newRig(t, m, "ANTHROPIC_BASE_URL="+m.URL, "ANTHROPIC_API_KEY="+claudeKey, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1")
	r.writeJSON(".claude.json", map[string]any{"hasCompletedOnboarding": true, "theme": "dark",
		"customApiKeyResponses": map[string]any{"approved": []string{claudeKey[len(claudeKey)-20:]}},
		"projects":              map[string]any{r.work: map[string]any{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}}})
	r.writeJSON(".claude/settings.json", map[string]any{"permissions": map[string]any{"allow": []string{"Bash"}, "defaultMode": "default"}})
	return r
}

func claudeBlock(r *rig) reply { return claudeTool(r.blocker()) }

func claudeTool(command string) reply {
	return reply{Tool: "Bash", Args: map[string]any{"command": command, "description": "run"}}
}

func claudeStream(r *rig, args ...string) *message.Worker {
	return r.worker(session.ClaudeStreamJSON, "", "claude",
		append([]string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}, args...)...)
}
