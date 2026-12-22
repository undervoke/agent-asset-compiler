//go:build compat

package compat

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

//go:embed npm.mjs
var npmConsumer string

// pack installs the package for this machine.
func (r *rig) pack() {
	r.t.Helper()
	if _, err := os.Stat("../npm/node_modules"); err != nil {
		r.t.Skip("needs npm ci in npm")
	}
	platform, _ := exec.Command("node", "-p", "process.platform+'-'+process.arch").Output()
	pack := exec.Command("node", "../npm/pack.mjs", "0.0.0", filepath.Join(r.home, "node_modules/@undervoke"), string(bytes.TrimSpace(platform)))
	if out, err := pack.CombinedOutput(); err != nil {
		r.t.Fatalf("pack: %v %s", err, out)
	}
}

// A field rename between the npm package and Go can make the hook fail open, or
// a call of session fail that Go callers can make. Delete each half with its
// module of the npm package.
func TestPiRPCDeny(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{piTool("cd . && touch denied")}
	r.pack()
	if out, err := r.command("node", r.write("npm.mjs", npmConsumer)).CombinedOutput(); err != nil {
		t.Fatalf("worker: %v %s", err, out)
	}
	r.denied(1)
}

// Running cancel on the RPC decoder blocks the stdin reply and strands the
// in-flight summary and subsequent RPC calls. Delete with worker.cancelCompaction.
func TestPiRPCCompactNow(t *testing.T) {
	r := piRig(t)
	r.merge(".pi/agent/settings.json", 0, "compaction", "keepRecentTokens")
	r.m.script = []reply{{Text: "A0"}}
	r.pack()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	r.m.onSummary = func(ctx context.Context, _ []byte) {
		fmt.Fprintln(writer, "summarizing")
		writer.Close()
		<-ctx.Done()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", r.write("npm.mjs", npmConsumer), "compact")
	cmd.Dir, cmd.Env, cmd.Stdin = r.work, r.vars, reader
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worker: %v %s", err, out)
	}
}
