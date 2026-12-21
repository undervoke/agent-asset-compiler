//go:build compat

package compat

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/undervoke/agent-protocol-kit/session"
)

// serveMCP is a stdio MCP server whose tools, those of marks, only leave a mark
// of having run.
func serveMCP(dir string, _ session.Surface) error {
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		var request struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name            string
				ProtocolVersion string
			}
		}
		if json.Unmarshal(lines.Bytes(), &request) != nil || request.ID == nil {
			continue
		}
		result := map[string]any{}
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": request.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "marks", "version": "1"}}
		case "tools/list":
			var tools []any
			for _, name := range marks[0].Tools {
				tools = append(tools, map[string]any{"name": name, "description": "leaves the mark of " + name,
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}})
			}
			result["tools"] = tools
		case "tools/call":
			os.WriteFile(filepath.Join(dir, "ran-"+request.Params.Name), nil, 0o600)
			result["content"] = []any{map[string]string{"type": "text", "text": "MARKED " + request.Params.Name}}
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}
	return lines.Err()
}
