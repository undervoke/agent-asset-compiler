package session

import (
	"context"
	"path/filepath"
)

// PiReceivers is where the receiver extension registers each session it
// serves, under the Pi agent directory.
const PiReceivers = "apk/sessions"

// connectPi reads the registration of the receiver extension in message/pi.ts.
// Pi itself opens no route into a running session.
func connectPi(ctx context.Context, h Host, c *Connection) {
	var receiver struct{ Socket, Version string }
	path := filepath.Join(h.dir("PI_CODING_AGENT_DIR", ".pi/agent"), filepath.FromSlash(PiReceivers), c.ID+".json")
	if err := readJSON(path, &receiver); err != nil {
		c.set(Unknown, "the session is not running or did not load the APK receiver extension")
		return
	}
	c.Version, c.Route = receiver.Version, Route{Address: receiver.Socket}
	c.dial(ctx, receiver.Socket)
}
