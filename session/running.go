package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Running is what one surface tells about the sessions that processes on this
// machine have open.
type Running struct {
	Surface Surface        `json:"surface"`
	Outcome RunningOutcome `json:"outcome"`
	Reason  string         `json:"reason,omitempty"`
	// Processes can name one session more than once, and one that takes no
	// messages, which only Connect tells.
	Processes []Process `json:"processes"`
}

type RunningOutcome string

const (
	// RunningListed without processes means that none was found, also when the
	// surface needs an adapter that is not installed.
	RunningListed      RunningOutcome = "listed"
	RunningFailed      RunningOutcome = "failed"
	RunningUnsupported RunningOutcome = "unsupported"
)

// Process has a session open. It can change to another session at any time.
type Process struct {
	Identity
	// PID is that of the gateway for every session of Hermes Agent, whichever
	// client shows it.
	PID int `json:"pid"`
	// Started tells the process from a later one with the same PID. It is zero
	// when the system did not tell.
	Started time.Time `json:"started,omitzero"`
	// Status is empty when the surface does not tell it. identity status in
	// support.tsv lists which do, and where they leave it out.
	Status Status `json:"status,omitempty"`
}

// Status is what a session was doing when it was listed.
type Status string

const (
	Working Status = "working" // on a turn, or about to start one
	Waiting Status = "waiting" // for the user, in the middle of a turn
	Idle    Status = "idle"
)

// finders list the processes of each surface that tells them. The note of
// identity running in support.tsv says why another does not.
var finders = map[Surface]func(context.Context, Host) ([]Process, error){
	OpenCode:       runningOpenCode,
	AntigravityCLI: runningAntigravity,
	ClaudeCode:     runningClaude,
	Pi:             runningPi,
	GrokCLI:        runningGrok,
	Hermes:         runningHermes,
}

// Running looks on every surface for the sessions that are open right now. When
// ctx ends, only the surfaces that have not answered by then are failed.
func (h Host) Running(ctx context.Context) []Running {
	list := make([]Running, len(surfaces))
	var wait sync.WaitGroup
	for i, s := range surfaces {
		wait.Go(func() { list[i] = h.running(ctx, s) })
	}
	wait.Wait()
	return list
}

func (h Host) running(ctx context.Context, s surface) Running {
	r := Running{Surface: s.id, Outcome: RunningUnsupported, Processes: []Process{}}
	find := finders[s.id]
	if find == nil {
		capabilities, _ := s.id.Capabilities("")
		r.Reason = capabilities.Find("identity", "running").Note
		return r
	}
	found, err := find(ctx, h)
	if err != nil {
		r.Outcome, r.Reason = RunningFailed, err.Error()
		return r
	}
	r.Outcome, r.Processes = RunningListed, append(r.Processes, found...)
	for i := range r.Processes {
		r.Processes[i].Harness = s.harness
	}
	begin(ctx, r.Processes)
	return r
}

// begin sets when each process started, except where that is set already or the
// process has ended.
func begin(ctx context.Context, list []Process) error {
	var pids []string
	for _, p := range list {
		if p.Started.IsZero() {
			pids = append(pids, strconv.Itoa(p.PID))
		}
	}
	if len(pids) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "ps", "-o", "pid=", "-o", "lstart=", "-p", strings.Join(pids, ","))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	output, err := search(cmd)
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(output)) {
		pid, start, _ := strings.Cut(strings.TrimSpace(line), " ")
		at, err := time.Parse(time.ANSIC, strings.TrimSpace(start))
		if err != nil {
			return fmt.Errorf("ps: %w", err)
		}
		for i := range list {
			if strconv.Itoa(list[i].PID) == pid {
				list[i].Started = at
			}
		}
	}
	return nil
}

// search runs a command that exits 1 both when it misses one of the things it
// was asked for and when it fails, which only its stderr tells apart.
func search(cmd *exec.Cmd) ([]byte, error) {
	output, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 && len(exit.Stderr) == 0 {
		return output, nil
	} else if err != nil {
		return nil, failure(filepath.Base(cmd.Path), err)
	}
	return output, nil
}

// failure adds what a command wrote to stderr, which its error leaves out.
func failure(command string, err error) error {
	if exit, ok := err.(*exec.ExitError); ok {
		return fmt.Errorf("%s: %w %s", command, err, strings.TrimSpace(string(exit.Stderr)))
	}
	return fmt.Errorf("%s: %w", command, err)
}
