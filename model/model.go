// Package model lists the models a harness offers, reports its automatic
// compaction threshold and plans how to change it.
package model

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// Model is a model a harness offers. What the harness does not tell stays
// empty, which never stands for "none", "off" or a default.
type Model struct {
	// ID is what the harness takes as a model: provider/model for OpenCode and
	// Pi.
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// ContextWindow is what the harness takes for the window, in tokens, before
	// a setting narrows it. Claude Code and Pi also have a number for a model
	// they do not know. See Query.Windows for Claude Code. OpenCode counts from
	// the input limit of a model that has one, so that is the window there, also
	// when a setting gave it, as those of CompactAt do.
	ContextWindow int `json:"context_window,omitempty"`
	// Efforts are the values the harness takes for this model, by its own names.
	// Empty means that the model takes none, and nil that the harness does not
	// tell. On OpenCode they are the variants of the model.
	Efforts []string `json:"efforts"`
	// DefaultEffort is the one of the model itself, which a setting can replace.
	DefaultEffort string `json:"default_effort,omitempty"`
	// Condition is what the model decides about the paths to MCP tools, for
	// Result.Through of package tool. Only Codex Desktop leaves that to the
	// model. Needs tells what decides a name that is not there.
	Condition tool.Condition `json:"condition,omitempty"`
	Needs     []string       `json:"needs,omitempty"`
}

// Query is the launch to ask for, because its settings and sign-in decide what
// a harness offers.
type Query struct {
	Dir  string   // where the session would start, or "" for the current directory
	Env  []string // its environment, also when empty, or nil for that of this process
	Args []string // its options
	// Windows are the IDs of the models whose window is wanted on Claude Code,
	// which sends about ten requests for each to its provider to tell. The
	// others tell every window without a request, except Grok Build, which tells
	// none.
	Windows []string
}

type adapter struct {
	list      func(context.Context, Query) ([]Model, error)
	compactAt func(Target) Compaction
	starts    func(context.Context, CompactionQuery) (int, error)
}

var adapters = map[string]adapter{
	"claude-code": {claude, claudeCompaction, claudeStarts},
	"codex":       {codexDesktop, codexCompaction, nil},
	"opencode":    {openCode, openCodeCompaction, nil},
	"pi":          {pi, piCompaction, piStarts},
	"antigravity": {antigravity, antigravityCompaction, nil},
	"grok":        {grok, grokCompaction, nil},
}

// List starts a process of the harness, asks it, and ends it. No session and no
// setting changes, but the process keeps its logs and caches where the harness
// has them. It runs no hooks of Claude Code, unless Args has --settings of its
// own. It does run the extensions of Pi and the plugins of OpenCode, which can
// add models; --no-extensions leaves out those of Pi.
func List(ctx context.Context, surface session.Surface, q Query) ([]Model, error) {
	list := adapters[surface.Harness()].list
	if list == nil {
		return nil, fmt.Errorf("%s has no command that lists models; FromCursor reads what the Cursor SDK returns", surface)
	}
	return list(ctx, q)
}

func (q Query) environment() []string {
	if q.Env == nil {
		return os.Environ()
	}
	return slices.Clip(q.Env)
}

func (q Query) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, append(args, q.Args...)...)
	cmd.Dir, cmd.Env = q.Dir, q.environment()
	return cmd
}

// printed returns what the models command of a harness prints.
func (q Query) printed(ctx context.Context, name string) (string, error) {
	q.Args = append(slices.Clip(q.Args), "models")
	cmd := q.command(ctx, name)
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s models: %w: %s", name, err, strings.TrimSpace(said.String()))
	}
	return string(out), nil
}

// process is a harness that answers on stdout until its stdin ends.
type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr strings.Builder
}

func start(cmd *exec.Cmd) (*process, error) {
	p := &process{cmd: cmd}
	cmd.Stderr = &p.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p.stdin, p.stdout = stdin, bufio.NewReader(stdout)
	return p, cmd.Start()
}

// ask writes a request and reads up to the line that answers it.
func ask[T any](p *process, request any, answers func(T) bool) (T, error) {
	if err := json.NewEncoder(p.stdin).Encode(request); err != nil {
		return *new(T), p.failed(err)
	}
	for {
		line, err := p.stdout.ReadBytes('\n')
		if err != nil {
			return *new(T), p.failed(err)
		}
		var said T
		if json.Unmarshal(line, &said) == nil && answers(said) {
			return said, nil
		}
	}
}

// failed adds what a process said before it ended.
func (p *process) failed(err error) error {
	p.close()
	return fmt.Errorf("%s: %w: %s", p.cmd.Args[0], err, strings.TrimSpace(p.stderr.String()))
}

func (p *process) close() { host.Stop(p.cmd, p.stdin) }
