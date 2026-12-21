// Command agent-protocol-kit reads one skill.Source as JSON from stdin and
// writes its skill directory layout for one target as JSON on stdout.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/undervoke/agent-protocol-kit/skill"
)

func main() {
	target := flag.String("target", "", "claude-code, opencode, codex, pi, antigravity, or cursor")
	scope := flag.String("scope", "", "user or project; also resolves the skill directory")
	var roots skill.Roots
	flag.StringVar(&roots.Home, "home", "", "home directory")
	flag.StringVar(&roots.Project, "project", "", "project root")
	flag.StringVar(&roots.XDGConfigHome, "xdg-config-home", "", "XDG_CONFIG_HOME value")
	flag.StringVar(&roots.CodexHome, "codex-home", "", "CODEX_HOME value")
	flag.StringVar(&roots.ClaudeConfigDir, "claude-config-dir", "", "CLAUDE_CONFIG_DIR value")
	flag.StringVar(&roots.PiCodingAgentDir, "pi-coding-agent-dir", "", "PI_CODING_AGENT_DIR value")
	flag.Parse()
	if *target == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agent-protocol-kit -target TARGET [-scope SCOPE ROOTS...] < source.json")
		os.Exit(2)
	}
	if err := run(*target, *scope, roots); err != nil {
		fmt.Fprintln(os.Stderr, "agent-protocol-kit:", err)
		os.Exit(1)
	}
}

func run(target, scope string, roots skill.Roots) error {
	decoder := json.NewDecoder(os.Stdin)
	decoder.DisallowUnknownFields()
	var src skill.Source
	if err := decoder.Decode(&src); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("trailing data after the source object")
	}
	result, err := skill.Compile(target, src)
	if err != nil {
		return err
	}
	output := struct {
		Dir   string                `json:"dir,omitempty"`
		Files map[string]skill.File `json:"files"`
	}{Files: result.Files()}
	if scope != "" {
		if output.Dir, err = skill.Resolve(target, scope, src.Name, roots); err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(output)
}
