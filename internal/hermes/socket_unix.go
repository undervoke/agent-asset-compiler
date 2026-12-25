//go:build unix

package hermes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func fromSocket(ctx context.Context, home string) (access, error) {
	for _, at := range servers(home) {
		socket, err := controlSocket(at)
		if err == nil {
			var in access
			if in, err = admit(ctx, socket, home); err == nil {
				return in, nil
			}
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, ErrAbsent) {
			return access{}, err
		}
	}
	return access{}, ErrAbsent
}

// admit gets a ticket for the WebSocket of the gateway that listens on a
// socket.
func admit(ctx context.Context, socket, home string) (in access, err error) {
	var self struct {
		PID     int
		Version string `json:"code_version"`
	}
	if err := control(ctx, socket, "identify", struct{}{}, &self); err != nil {
		return in, err
	}
	for range 2 { // a gateway that restarted meanwhile has another instance
		var found struct {
			State, Message string
			Reason         string `json:"reason_code"`
			Attachable     bool
			Endpoint       struct {
				Profile  string `json:"profile_id"`
				Instance string `json:"instance_id"`
				URL      string `json:"ws_url"`
				Protocol string `json:"ws_protocol"`
				Prefix   string `json:"ticket_protocol_prefix"`
			}
		}
		err = control(ctx, socket, "resolve-profile", map[string]any{"home": home}, &found)
		switch {
		case err != nil && strings.HasPrefix(err.Error(), "unknown verb"):
			return in, errUseCommand
		case err != nil:
			return in, err
		case found.State == "absent" || found.Reason == "profile_mismatch":
			return in, ErrAbsent
		case !found.Attachable:
			return in, fmt.Errorf("the Hermes gateway is %s: %s", found.State, found.Message)
		}
		at := found.Endpoint
		// A gateway that is about to restart would otherwise wait for this client.
		wanted := map[string]any{"profile_id": at.Profile, "instance_id": at.Instance, "purpose": "interactive", "restart_wait": "refuse"}
		var granted struct {
			Ticket   string
			Profile  string `json:"profile_id"`
			Instance string `json:"instance_id"`
			Runtime  int    `json:"runtime_protocol"`
		}
		err = control(ctx, socket, "session-ticket", wanted, &granted)
		if err != nil && strings.Contains(err.Error(), "invalid bootstrap parameters") {
			delete(wanted, "restart_wait") // which an older one does not know
			err = control(ctx, socket, "session-ticket", wanted, &granted)
		}
		switch {
		case err != nil && strings.Contains(err.Error(), "stale runtime instance"):
			continue
		case err != nil:
			return in, err
		case granted.Profile != at.Profile || granted.Instance != at.Instance || granted.Runtime != 1:
			// Delete with the checks of controlSocket.
			return in, fmt.Errorf("the Hermes gateway gave a ticket for profile %q, instance %q and runtime protocol %d, not for %q, %q and 1",
				granted.Profile, granted.Instance, granted.Runtime, at.Profile, at.Instance)
		}
		return access{at.URL, []string{at.Protocol, at.Prefix + granted.Ticket}, self.PID, self.Version}, nil
	}
	return in, err
}

// control sends one line and reads one.
func control(ctx context.Context, socket, verb string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })()
	if err := json.NewEncoder(conn).Encode(map[string]any{"protocol": 1, "id": 1, "verb": verb, "params": params}); err != nil {
		return err
	}
	var answer struct {
		OK     bool
		Error  string
		Result json.RawMessage
	}
	if err := json.NewDecoder(io.LimitReader(conn, 512<<10)).Decode(&answer); err != nil {
		return fmt.Errorf("the control socket of Hermes: %w", err)
	}
	if !answer.OK {
		return errors.New(answer.Error)
	}
	return json.Unmarshal(answer.Result, result)
}

// controlSocket returns the socket of a home once nobody else could have put
// it there: whoever answers on it learns what is sent to the session. Delete
// the checks when Hermes offers a client that makes them.
func controlSocket(home string) (string, error) {
	info, err := os.Lstat(home)
	switch {
	case err != nil:
		return "", err
	case !info.IsDir() || !mine(info) || info.Mode()&0o002 != 0:
		return "", fmt.Errorf("others can replace the control socket in %s", home)
	case info.Mode()&0o020 != 0:
		// Safe when the group has no other member, which Hermes finds out.
		return "", errUseCommand
	}
	direct := filepath.Join(home, "gateway.sock")
	info, err = os.Lstat(direct)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return pointed(home)
	case err != nil:
		return "", err
	case private(info, fs.ModeSocket):
		return direct, nil
	case info.Mode().Type() == fs.ModeSocket && mine(info):
		// A mount can leave one behind that cannot be removed.
		if target, err := pointed(home); err == nil {
			return target, nil
		}
	}
	return "", fmt.Errorf("%s is %s, not a socket private to this user", direct, info.Mode())
}

// pointed returns the socket that a home whose path is too long for one points
// to.
func pointed(home string) (string, error) {
	path := filepath.Join(home, "gateway.sock.path")
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	content, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", err
	}
	target := strings.TrimSpace(string(content))
	dir, name := filepath.Split(target)
	if !private(info, 0) || len(content) > 4096 || !filepath.IsAbs(target) || name != "control.sock" ||
		filepath.Base(dir) != fmt.Sprintf("hermes-gw-%.8x", sha256.Sum256([]byte(home))) {
		return "", fmt.Errorf("%s does not point to a socket of this home", path)
	}
	for at, kind := range map[string]fs.FileMode{filepath.Clean(dir): fs.ModeDir, target: fs.ModeSocket} {
		if info, err := os.Lstat(at); err != nil {
			return "", err
		} else if !private(info, kind) {
			return "", fmt.Errorf("%s is %s, not private to this user", at, info.Mode())
		}
	}
	return target, nil
}

func mine(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

func private(info fs.FileInfo, kind fs.FileMode) bool {
	return info.Mode().Type() == kind && mine(info) && info.Mode()&0o077 == 0
}
