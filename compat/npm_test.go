//go:build compat

package compat

import (
	"bytes"
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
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
