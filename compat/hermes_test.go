//go:build compat

package compat

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// hermesRig puts a hermes in PATH that starts the installed one with the state
// of its own that HERMES_INSTALL_STATE_DIR names. The launcher would look for
// its Python environment below the home, which has none here.
func hermesRig(t *testing.T) *rig {
	user, _ := os.UserHomeDir()
	installed := filepath.Join(user, ".hermes")
	found, _ := filepath.Glob(filepath.Join(installed, "installs/*/facts.json"))
	var facts struct {
		Packages struct{ Venv struct{ Environment string } }
	}
	if len(found) != 1 || readJSON(found[0], &facts) != nil {
		t.Fatalf("no Python environment of Hermes Agent: %v", found)
	}
	bin := t.TempDir()
	start := fmt.Sprintf("import sys; sys.path.insert(0, %q); import hermes_bootstrap; from hermes_cli.main import main; sys.argv[0] = 'hermes'; sys.exit(main())",
		filepath.Join(installed, "hermes-agent"))
	launcher := fmt.Sprintf("#!/bin/sh\nexport HERMES_INSTALL_STATE_DIR=\"$HOME/state\" PYTHONDONTWRITEBYTECODE=1\nexec %s/bin/python -c %q \"$@\"\n",
		facts.Packages.Venv.Environment, start)
	if err := os.WriteFile(filepath.Join(bin, "hermes"), []byte(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	m := newModel(t)
	// Without a proxy that answers, nothing reaches other servers.
	r := newRig(t, m, "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1", "HERMES_DISABLE_LAZY_INSTALLS=1")
	const config = ".hermes/config.yaml" // JSON is YAML too
	r.merge(config, map[string]any{"provider": "custom", "default": "fake", "base_url": m.URL + "/v1", "api_key": "fake", "context_length": 128000}, "model")
	r.merge(config, map[string]any{"enabled": false, "send": false, "offer_version": 2}, "telemetry", "shared_metrics")
	return r
}

func hermesTool(command string) reply {
	return reply{Tool: "terminal", Args: map[string]any{"command": command}}
}

// startHermes opens a session in a terminal and returns it.
func startHermes(r *rig, options ...string) (id session.Identity) {
	r.t.Helper()
	r.stream(func([]byte) {}, "hermes", "gateway", "run")
	r.wait("the gateway", func() bool { return r.exists(".hermes/gateway.sock") })
	r.terminal("hermes", options...)
	r.pane = r.running[0].Process.Pid // which Running reports
	r.wait("the session of the terminal", func() bool {
		open := r.hermes()
		if len(open) == 1 {
			id = open[0].Identity
		}
		return len(open) == 1
	})
	return id
}

func (r *rig) hermes() []session.Process {
	list := r.host().Running(r.t.Context())
	return list[slices.IndexFunc(list, func(s session.Running) bool { return s.Surface == session.Hermes })].Processes
}

func (r *rig) reaches(status session.Status) {
	r.t.Helper()
	r.wait("the session to be "+string(status), func() bool {
		return slices.ContainsFunc(r.hermes(), func(p session.Process) bool { return p.Status == status })
	})
}

func TestHermesSession(t *testing.T) {
	r := hermesRig(t)
	r.m.script = []reply{r.identifyWith(hermesTool)}
	id := startHermes(r)
	r.deliver(id, 0)
	r.lists(session.Hermes, id)
	r.reaches(session.Idle)
	saved, err := r.store(session.Hermes).List(t.Context(), 0)
	if err != nil || len(saved) != 1 || saved[0].Identity != id || saved[0].CWD != r.work {
		t.Fatalf("saved sessions: %+v %v", saved, err)
	}
}

// The adapter ignores a refusal to move a queued message into the turn, so an
// update that renames the method or its reasons turns every steer into a queued
// message unnoticed. Delete with inject next_action on Hermes.
func TestHermesSteer(t *testing.T) {
	r := hermesRig(t)
	r.m.script = []reply{hermesTool("touch running; until [ -e go ]; do sleep 0.1; done")}
	id := startHermes(r)
	r.send(id, "OPEN-0")
	r.wait("the running tool", func() bool { return r.exists("work/running") })
	r.reaches(session.Working)
	receipt, err := message.Inject(t.Context(), r.connect(id), message.Message{Text: "STEER-1"})
	if err != nil || receipt.Timing != message.NextAction || receipt.Outcome != message.Accepted {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
	r.write("work/go", "")
	if !r.m.has(1, "STEER-1") {
		t.Fatal("the running turn did not get the message")
	}
}

// approveHermes stands in for the user, whom Hermes asks in a terminal.
func (r *rig) approveHermes() {
	r.merge(".hermes/config.yaml", true, "hooks_auto_accept")
}
