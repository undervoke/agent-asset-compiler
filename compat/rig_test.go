//go:build compat

// Package compat checks each protocol against the installed harnesses, so that
// an upgrade that changes one shows here instead of losing messages or running
// denied calls. A case goes when its row leaves session/support.tsv.
package compat

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// rig runs one harness against the fake model with its own home and
// workspace, so no user session, install, permission or credential is touched.
type rig struct {
	t    *testing.T
	m    *model
	home string
	work string
	vars []string

	scope   string                   // where install puts files
	asked   atomic.Int32             // permission requests a worker made
	press   func(string)             // a key in the terminal of the case
	quit    func()                   // ends that terminal
	later   []func() message.Receipt // rechecks of what was sent
	silent  bool                     // no evidence of a message sent during a turn comes before the turn takes it
	running []*exec.Cmd
}

func newRig(t *testing.T, m *model, vars ...string) *rig {
	// Harnesses resolve symlinks, and socket paths have a short limit, which
	// t.TempDir exceeds on macOS.
	home, err := os.MkdirTemp("/private/tmp", "apk")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, m: m, scope: "user", home: home, work: filepath.Join(home, "work")}
	t.Cleanup(func() {
		r.stopAll()
		// Children of a stopped worker can write until they notice.
		r.wait("the home to stay removed", func() bool {
			os.RemoveAll(home)
			time.Sleep(200 * time.Millisecond)
			return !r.exists("")
		})
	})
	r.write("work/README.md", "fixture\n")
	r.vars = append([]string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TMPDIR=" + home, "USER=" + os.Getenv("USER"),
		"LANG=en_US.UTF-8", "TERM=xterm-256color", "SHELL=/bin/zsh"}, vars...)
	return r
}

func (r *rig) write(name, content string) string {
	path := filepath.Join(r.home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return path
}

func (r *rig) writeJSON(name string, value any) string {
	content, _ := json.Marshal(value)
	return r.write(name, string(content))
}

// toml adds one dotted key, whose JSON value is TOML too.
func (r *rig) toml(name string, value any, key ...string) {
	content, _ := os.ReadFile(filepath.Join(r.home, name))
	for i, part := range key {
		quoted, _ := json.Marshal(part)
		key[i] = string(quoted)
	}
	encoded, _ := json.Marshal(value)
	r.write(name, string(content)+strings.Join(key, ".")+" = "+string(encoded)+"\n")
}

func (r *rig) exists(name string) bool {
	_, err := os.Stat(filepath.Join(r.home, name))
	return err == nil
}

func (r *rig) wait(what string, ready func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(45 * time.Second); !ready(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// settle gives a harness time to do what a case expects it not to do.
func (r *rig) settle() { time.Sleep(1500 * time.Millisecond) }

func (r *rig) host() session.Host {
	return session.Host{Getenv: func(name string) string {
		for _, v := range r.vars {
			if key, value, _ := strings.Cut(v, "="); key == name {
				return value
			}
		}
		return ""
	}}
}

func (r *rig) command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = r.work, r.vars
	return cmd
}

// stream runs a worker and passes its output lines on.
func (r *rig) stream(observe func([]byte), name string, args ...string) io.Writer {
	cmd := r.command(name, args...)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.running = append(r.running, cmd)
	go func() {
		lines := bufio.NewReader(stdout)
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				return
			}
			if os.Getenv("APK_TRACE") != "" {
				fmt.Printf("%.600s\n", line)
			}
			observe(line)
		}
	}()
	return stdin
}

// stopAll ends the processes stream started.
func (r *rig) stopAll() {
	for _, cmd := range r.running {
		cmd.Process.Kill()
		cmd.Wait()
	}
	r.running = nil
}

// terminal runs an interactive harness in a tmux server of its own.
func (r *rig) terminal(name string, args ...string) {
	socket := filepath.Join(r.home, fmt.Sprintf("tmux%d", time.Now().UnixNano()))
	start := append([]string{"-S", socket, "-f", "/dev/null", "new-session", "-d", "-x", "160", "-y", "50", "--", name}, args...)
	if out, err := r.command("tmux", start...).CombinedOutput(); err != nil {
		r.t.Fatalf("tmux: %v %s", err, out)
	}
	pane, _ := r.command("tmux", "-S", socket, "display-message", "-p", "#{pane_pid}").Output()
	pid, _ := strconv.Atoi(strings.TrimSpace(string(pane)))
	quit := func() {
		r.command("tmux", "-S", socket, "kill-server").Run()
		// The harness still writes into its home while it exits.
		r.wait("the harness to exit", func() bool { return syscall.Kill(pid, 0) != nil })
	}
	r.t.Cleanup(func() {
		if r.t.Failed() || os.Getenv("APK_TRACE") != "" {
			screen, _ := r.command("tmux", "-S", socket, "capture-pane", "-p").CombinedOutput()
			r.t.Logf("screen:\n%s", screen)
		}
		quit()
	})
	r.quit = quit
	r.press = func(key string) { r.command("tmux", "-S", socket, "send-keys", key).Run() }
}

// blocker is a shell command that marks its start and runs until released.
func (r *rig) blocker() string {
	return fmt.Sprintf("touch %[1]s/started; while [ ! -e %[1]s/release ]; do sleep 0.1; done", r.home)
}

func (r *rig) release() { r.write("release", "") }

// worker starts a worker whose output feeds the returned Worker.
func (r *rig) worker(surface session.Surface, id, name string, args ...string) *message.Worker {
	var w *message.Worker
	ready := make(chan struct{})
	var stdin io.Writer
	stdin = r.stream(func(line []byte) { <-ready; r.answer(line, stdin); w.Observe(line) }, name, args...)
	w, err := message.NewWorker(surface, "", id, stdin)
	if err != nil {
		r.t.Fatal(err)
	}
	close(ready)
	return w
}

// answer approves what Claude Code's permission prompt or an extension of Pi
// asks the worker's host.
func (r *rig) answer(line []byte, stdin io.Writer) {
	var frame struct {
		Type, Method, ID string
		RequestID        string `json:"request_id"`
		Request          struct {
			Subtype string
			Input   json.RawMessage
		}
	}
	json.Unmarshal(line, &frame)
	switch {
	case frame.Type == "control_request" && frame.Request.Subtype == "can_use_tool":
		json.NewEncoder(stdin).Encode(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": frame.RequestID,
			"response": map[string]any{"behavior": "allow", "updatedInput": frame.Request.Input}}})
	case frame.Type == "extension_ui_request" && frame.Method == "confirm":
		json.NewEncoder(stdin).Encode(map[string]any{"type": "extension_ui_response", "id": frame.ID, "confirmed": true})
	default:
		return
	}
	r.asked.Add(1)
}

// acp starts an Agent Client Protocol worker, opens one session, and allows
// every tool it asks about.
func (r *rig) acp(name string, args ...string) *message.Worker {
	var w *message.Worker
	opened, ready := make(chan string, 1), make(chan struct{})
	var send func(any)
	stdin := r.stream(func(line []byte) {
		var frame struct {
			ID     json.RawMessage
			Method string
			Result struct {
				SessionID string `json:"sessionId"`
			}
		}
		json.Unmarshal(line, &frame)
		if frame.Method == "session/request_permission" {
			r.asked.Add(1)
			send(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": "allow"}}})
		}
		if frame.Result.SessionID != "" {
			opened <- frame.Result.SessionID
			<-ready
		}
		if w != nil {
			w.Observe(line)
		}
	}, name, args...)
	send = func(frame any) { json.NewEncoder(stdin).Encode(frame) }
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}})
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": r.work, "mcpServers": []any{}}})
	id := <-opened
	w, err := message.NewWorker(session.AntigravityACP, "", id, stdin)
	if err != nil {
		r.t.Fatal(err)
	}
	close(ready)
	return w
}

func readJSON(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// only keeps one injection timing, which selects it through the production path.
func only(all session.Capabilities, timing message.Timing) session.Capabilities {
	var kept session.Capabilities
	for _, c := range all {
		if c.Protocol != "inject" || c.Feature == string(timing) || c.Feature == "user" || c.Feature == "synthetic" {
			kept = append(kept, c)
		}
	}
	return kept
}

func (r *rig) mustAccept(receipt message.Receipt, err error) message.Receipt {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	if receipt.Outcome != message.Accepted {
		r.t.Fatalf("receipt: %+v", receipt)
	}
	r.t.Logf("receipt: %+v", receipt)
	return receipt
}

func (r *rig) connect(id session.Identity) session.Connection {
	r.t.Helper()
	var c session.Connection
	r.wait("a connectable session", func() bool {
		var err error
		c, err = r.host().Connect(context.Background(), id)
		if err != nil {
			r.t.Fatal(err)
		}
		return c.State == session.Connectable
	})
	return c
}

// has reports whether model request n carries text.
func (m *model) has(n int, text string) bool { return strings.Contains(m.call(n), text) }

// around returns the part of request n near text, to show how it was framed.
func (m *model) around(n int, text string) string {
	body := m.call(n)
	i := strings.LastIndex(body, text)
	if i < 0 {
		return "(absent)"
	}
	return body[max(0, i-300):min(len(body), i+200)]
}
