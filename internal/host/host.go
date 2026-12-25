// Package host holds what every protocol shares about the machine a harness
// runs on: the embedded table format, install roots, and version order.
package host

import (
	"crypto/rand"
	"encoding/csv"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Rows reads a rectangular tab-separated table below its header.
func Rows(table string) [][]string {
	reader := csv.NewReader(strings.NewReader(table))
	reader.Comma = '\t'
	records, err := reader.ReadAll()
	if err != nil {
		panic(err)
	}
	return records[1:]
}

// Roots are locations the caller read from its install machine. An empty
// override falls back to its default under Home, as the host does when the
// variable is unset.
type Roots struct {
	Home             string `json:"home"`
	Project          string `json:"project"`
	XDGConfigHome    string `json:"xdg_config_home"`
	CodexHome        string `json:"codex_home"`
	PiCodingAgentDir string `json:"pi_coding_agent_dir"`
	ClaudeConfigDir  string `json:"claude_config_dir"`
	GrokHome         string `json:"grok_home"`
	HermesHome       string `json:"hermes_home"`
}

// Join places a table path under its root, or returns "" when the caller did
// not set that root: joining "" would yield a path relative to the caller's
// working directory.
func (r Roots) Join(root, path string) string {
	base := map[string]string{"home": r.Home, "project": r.Project, "xdg_config_home": r.XDGConfigHome,
		"codex_home": r.CodexHome, "pi_coding_agent_dir": r.PiCodingAgentDir, "claude_config_dir": r.ClaudeConfigDir, "grok_home": r.GrokHome, "hermes_home": r.HermesHome}[root]
	if base == "" {
		return ""
	}
	return filepath.Join(base, filepath.FromSlash(path))
}

// Older reports whether version precedes minimum. Only the numeric
// major.minor.patch counts, so a prerelease such as 0.179.0-alpha.5 passes for
// its release.
func Older(version, minimum string) bool {
	a, b := numbers(version), numbers(minimum)
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func numbers(version string) (n [3]int) {
	core, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), "-")
	for i, part := range strings.SplitN(core, ".", 3) {
		n[i], _ = strconv.Atoi(part)
	}
	return n
}

// Locate returns the first path a table binds to the contract for the harness
// whose root the caller set. Rows are contract, harness, type, root and path,
// where {name} stands for the caller's file name.
func Locate(rows [][]string, contract, harness, name string, roots Roots) (string, error) {
	// An external name such as "../x" would place the file outside the
	// harness's directory. Delete when no path contains {name}.
	if !filePattern.MatchString(name) {
		return "", fmt.Errorf("%q is not a file name", name)
	}
	for _, r := range rows {
		if r[0] != contract || r[1] != harness || r[2] != "path" {
			continue
		}
		if path := roots.Join(r[3], strings.ReplaceAll(r[4], "{name}", name)); path != "" {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s has no %s location under the given roots", harness, contract)
}

var filePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Stop ends a process that finishes when its input ends. A killed one would
// leave its temporary files behind.
func Stop(cmd *exec.Cmd, stdin io.Closer) {
	stdin.Close()
	kill := time.AfterFunc(2*time.Second, func() { cmd.Process.Kill() })
	defer kill.Stop()
	cmd.Wait()
}

// UUID returns a random one, of version 4.
func UUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return strings.ToLower(fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
}
