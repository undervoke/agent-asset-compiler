package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// PiReceivers is where the receiver extension registers each session it
// serves, under the Pi agent directory.
const PiReceivers = "apk/sessions"

// piReceiver is a registration of the receiver extension in message/pi.ts. Pi
// itself opens no route into a running session.
type piReceiver struct {
	Session, Socket, Version string
	PID                      int
}

// piReceivers reads the registrations whose file name starts with the prefix:
// one for each process that has a session open.
func (h Host) piReceivers(prefix string) ([]piReceiver, error) {
	dir := filepath.Join(h.dir("PI_CODING_AGENT_DIR", ".pi/agent"), filepath.FromSlash(PiReceivers))
	names, err := files(dir, ".json")
	if err != nil {
		return nil, err
	}
	var list []piReceiver
	for _, name := range names {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		var receiver piReceiver
		if err := readJSON(filepath.Join(dir, name), &receiver); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		// Receivers up to v0.5.0 tell the session by the file name alone. Such a
		// one can run beside a later one in the same process.
		if receiver.Session == "" {
			receiver.Session = strings.TrimSuffix(name, ".json")
		}
		list = append(list, receiver)
	}
	return list, nil
}

func connectPi(ctx context.Context, h Host, c *Connection) {
	c.set(Unknown, "the session is not running or did not load the APK receiver extension")
	receivers, err := h.piReceivers(c.ID + ".")
	if err != nil {
		c.set(Unknown, err.Error())
	}
	for _, receiver := range receivers {
		if receiver.Session != c.ID {
			continue
		}
		c.Version, c.Route = receiver.Version, Route{Address: receiver.Socket}
		if c.dial(ctx, receiver.Socket); c.State == Connectable {
			return
		}
	}
}

// runningPi returns the processes whose receiver answers. The registration of a
// killed one stays behind, and another process can have its PID by now.
func runningPi(ctx context.Context, h Host) ([]Process, error) {
	receivers, err := h.piReceivers("")
	if err != nil {
		return nil, err
	}
	var list []Process
	for _, receiver := range receivers {
		var c Connection
		c.dial(ctx, receiver.Socket)
		if c.State == Unknown {
			return nil, fmt.Errorf("%s: %s", receiver.Session, c.Reason)
		}
		p := Process{Identity: Identity{ID: receiver.Session}, PID: receiver.PID}
		if c.State == Connectable && !slices.Contains(list, p) {
			list = append(list, p)
		}
	}
	return list, nil
}
