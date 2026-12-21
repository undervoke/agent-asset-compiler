//go:build compat

package compat

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// The npm package names methods and fields of this module in TypeScript, where
// no compiler sees that a rename here breaks it. These cases go when its types
// are generated from the Go ones.

//go:embed npm.mjs
var npmConsumer string

// npm installs the package for this machine and returns what a case of npm.mjs
// prints.
func (r *rig) npm(args ...string) []byte {
	r.t.Helper()
	if _, err := os.Stat("../npm/node_modules"); err != nil {
		r.t.Skip("needs npm ci in npm")
	}
	platform, _ := exec.Command("node", "-p", "process.platform+'-'+process.arch").Output()
	pack := exec.Command("node", "../npm/pack.mjs", "0.0.0", filepath.Join(r.home, "node_modules/@undervoke"), string(bytes.TrimSpace(platform)))
	if out, err := pack.CombinedOutput(); err != nil {
		r.t.Fatalf("pack: %v %s", err, out)
	}
	run := r.command("node", append([]string{r.write("npm.mjs", npmConsumer)}, args...)...)
	run.Stderr = os.Stderr
	out, err := run.Output()
	if err != nil {
		r.t.Fatal(err)
	}
	return bytes.TrimSpace(out)
}

func TestNPMWorker(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{piTool("touch " + r.home + "/ran"), {Text: "one"}}
	accepted(t, r.npm("worker"))
	if !r.m.has(0, "WORKER-1") || !r.m.has(1, "DENIED") || r.exists("ran") {
		t.Fatal("the worker missed the message or the denial")
	}
}

func TestNPMSession(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{{Text: "one"}}
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	id := session.Identity{Harness: "pi", ID: "6f1f1a52-0000-4000-8000-000000000003"}
	r.terminal("pi", "--session-id", id.ID)
	r.connect(id)
	accepted(t, r.npm("session", id.ID))
	if !r.m.has(0, "SESSION-1") {
		t.Fatal("the session missed the message")
	}
}

func accepted(t *testing.T, encoded []byte) {
	t.Helper()
	var receipt message.Receipt
	if err := json.Unmarshal(encoded, &receipt); err != nil || receipt.Outcome != message.Accepted {
		t.Fatalf("receipt: %s", encoded)
	}
}

func TestNPMMapping(t *testing.T) {
	got := string(newRig(t, nil).npm("mapping"))
	want := `["s",true,true,"---\nname: greet\ndescription: \"Greet.\"\n---\n\nHello.\n","/h/.pi/agent/skills/greet",["bash"],"touch x","DENIED",true,"/h/.codex/config.toml","/h/.pi/agent/extensions/x.ts"]`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
