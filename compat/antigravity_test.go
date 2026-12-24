//go:build compat

package compat

import (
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

func agyACP(r *rig, resume ...string) *message.Worker {
	return r.acp(session.AntigravityACP, resume, "agy", "acp")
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
