//go:build compat

// Package compat exercises APK against installed harnesses. A case goes when
// its harness stops supporting the contract it exercises.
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
	"slices"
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

	asked   atomic.Int32 // permission requests a host answered
	running []*exec.Cmd
	pane    int // PID of the harness that terminal started
}

func newRig(t *testing.T, m *model, vars ...string) *rig {
	// Harnesses resolve symlinks, and socket paths have a short limit, which
	// t.TempDir exceeds on macOS.
	home, err := os.MkdirTemp("/private/tmp", "apk")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, m: m, home: home, work: filepath.Join(home, "work")}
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

func (r *rig) writeJSON(name string, value any) {
	content, _ := json.Marshal(value)
	r.write(name, string(content))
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
}

// terminal runs an interactive harness in a tmux server of its own.
func (r *rig) terminal(name string, args ...string) {
	socket := filepath.Join(r.home, "tmux")
	start := append([]string{"-S", socket, "-f", "/dev/null", "new-session", "-d", "-x", "160", "-y", "50", "--", name}, args...)
	if out, err := r.command("tmux", start...).CombinedOutput(); err != nil {
		r.t.Fatalf("tmux: %v %s", err, out)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(r.tmux("display-message", "-p", "#{pane_pid}")))
	r.pane = pid
	r.t.Cleanup(func() {
		if r.t.Failed() || os.Getenv("APK_TRACE") != "" {
			r.t.Logf("screen:\n%s", r.tmux("capture-pane", "-p"))
		}
		r.tmux("kill-server")
		// The harness still writes into its home while it exits.
		r.wait("the harness to exit", func() bool { return syscall.Kill(pid, 0) != nil })
	})
}

// tmux runs a command on the server of terminal.
func (r *rig) tmux(args ...string) string {
	output, _ := r.command("tmux", append([]string{"-S", filepath.Join(r.home, "tmux")}, args...)...).CombinedOutput()
	return string(output)
}

// prompt starts a turn for cases that exercise the worker's tools or settings.
func (r *rig) prompt(w *message.Worker) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	receipt, err := w.Inject(ctx, message.Message{Text: "OPEN-0"})
	if err != nil || receipt.Outcome == message.Rejected {
		r.t.Fatalf("prompt: %+v %v", receipt, err)
	}
}

// worker starts a worker whose output feeds the returned Worker.
func (r *rig) worker(surface session.Surface, name string, args ...string) *message.Worker {
	var w *message.Worker
	ready := make(chan struct{})
	var stdin io.Writer
	stdin = r.stream(func(line []byte) { <-ready; r.answer(line, stdin); w.Observe(line) }, name, args...)
	w, err := message.NewWorker(surface, "", "", stdin)
	if err != nil {
		r.t.Fatal(err)
	}
	close(ready)
	return w
}

type acpOption struct {
	ID   string `json:"optionId"`
	Kind string
}

// allowed answers a permission request of ACP.
func allowed(request json.RawMessage, options []acpOption) any {
	i := slices.IndexFunc(options, func(o acpOption) bool { return o.Kind == "allow_once" })
	return map[string]any{"jsonrpc": "2.0", "id": request, "result": map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": options[i].ID}}}
}

// acp starts a worker that speaks ACP, opens a new session or the given one, and
// allows every tool it asks about.
func (r *rig) acp(surface session.Surface, resume []string, name string, args ...string) *message.Worker {
	var w *message.Worker
	opened, ready := make(chan string, 1), make(chan struct{})
	var send func(any)
	stdin := r.stream(func(line []byte) {
		var frame struct {
			ID     json.RawMessage
			Method string
			Params struct{ Options []acpOption }
			Result struct {
				SessionID string `json:"sessionId"`
			}
			Error json.RawMessage
		}
		json.Unmarshal(line, &frame)
		if frame.Method == "session/request_permission" {
			r.asked.Add(1)
			send(allowed(frame.ID, frame.Params.Options))
		}
		if string(frame.ID) == "2" && frame.Method == "" {
			id := frame.Result.SessionID
			if len(resume) > 0 && frame.Error == nil {
				id = resume[0]
			}
			opened <- id
			<-ready
		}
		if w != nil {
			w.Observe(line)
		}
	}, name, args...)
	send = func(frame any) { json.NewEncoder(stdin).Encode(frame) }
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}})
	open, params := "session/new", map[string]any{"cwd": r.work, "mcpServers": []any{}}
	if len(resume) > 0 {
		open, params["sessionId"] = "session/load", resume[0]
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": open, "params": params})
	id := <-opened
	if id == "" {
		close(ready)
		r.t.Fatalf("%s did not open the session", name)
	}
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
		r.asked.Add(1)
		json.NewEncoder(stdin).Encode(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": frame.RequestID,
			"response": map[string]any{"behavior": "allow", "updatedInput": frame.Request.Input}}})
	case frame.Type == "extension_ui_request" && frame.Method == "confirm":
		r.asked.Add(1)
		json.NewEncoder(stdin).Encode(map[string]any{"type": "extension_ui_response", "id": frame.ID, "confirmed": true})
	}
}

func readJSON(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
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
