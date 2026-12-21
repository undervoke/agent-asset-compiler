package session

import (
	"context"
	"os"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
)

// connectCodex checks the thread through a separate App Server on the same
// CODEX_HOME. Whether Desktop has the thread open is not visible from there.
func connectCodex(ctx context.Context, h Host, c *Connection) {
	c.ID = strings.ToLower(c.ID)
	if _, err := os.Stat(codex.Executable); err != nil {
		c.set(Unknown, "Codex Desktop is not installed at "+codex.Desktop)
		return
	}
	c.Route = Route{Executable: codex.Executable, Env: []string{"CODEX_HOME=" + h.dir("CODEX_HOME", ".codex")}}
	client, err := codex.Start(ctx, c.Route.Executable, c.Route.Env)
	if err != nil {
		c.set(Unknown, err.Error())
		return
	}
	defer client.Close()
	c.Version = client.Version
	var thread struct{}
	if err := client.Call("thread/read", map[string]any{"threadId": c.ID}, &thread); err != nil {
		c.set(Unknown, err.Error())
		return
	}
	c.set(Connectable, "")
}
