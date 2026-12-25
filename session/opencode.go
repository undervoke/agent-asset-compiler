package session

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/opencode"
)

// OpenCodePresence is the TUI plugin that records which session an OpenCode
// terminal shows. The caller installs it as plugins/<name>/tui.ts in OpenCode's
// configuration directory.
//
//go:embed opencode.ts
var OpenCodePresence string

// runningOpenCode returns the terminals that recorded a session. The record of a
// killed one stays behind, and a later process with its PID started after it.
func runningOpenCode(ctx context.Context, h Host) ([]Process, error) {
	dir := filepath.Join(h.dir("XDG_STATE_HOME", ".local/state"), "opencode", "apk", "terminals")
	names, err := files(dir, ".json")
	if err != nil {
		return nil, err
	}
	var list []Process
	recorded := map[int]time.Time{}
	for _, name := range names {
		var record struct{ Session string }
		info, err := os.Stat(filepath.Join(dir, name))
		if err == nil {
			err = readJSON(filepath.Join(dir, name), &record)
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		pid, _ := strconv.Atoi(strings.TrimSuffix(name, ".json"))
		recorded[pid] = info.ModTime()
		list = append(list, Process{Identity: Identity{ID: record.Session}, PID: pid})
	}
	if err := begin(ctx, list); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(p Process) bool {
		return p.Started.IsZero() || p.Started.After(recorded[p.PID])
	}), nil
}

// openCodeService is the background service, as it registered itself.
type openCodeService struct {
	opencode.Server
	Version string
}

func (h Host) openCodeService() (service openCodeService, err error) {
	err = readJSON(filepath.Join(h.dir("XDG_STATE_HOME", ".local/state"), "opencode", "service.json"), &service)
	return service, err
}

// connectOpenCode asks the background service that owns every session of this
// user. A session of a standalone or remote server is not registered there.
func connectOpenCode(ctx context.Context, h Host, c *Connection) {
	service, err := h.openCodeService()
	if err != nil {
		c.set(Unknown, "the OpenCode background service is not registered; a standalone server is not discoverable")
		return
	}
	c.Version, c.Route = service.Version, Route{Address: service.URL, Secret: service.Password}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	response, err := service.Do(ctx, http.MethodGet, "/api/session/"+c.ID, nil)
	if err != nil {
		c.set(Unknown, "the registered OpenCode service does not answer")
		return
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		c.set(Connectable, "")
	case http.StatusNotFound:
		c.set(Closed, "the OpenCode service has no such session")
	default:
		var failure struct{ Message string }
		json.NewDecoder(response.Body).Decode(&failure)
		c.set(Unknown, response.Status+" "+failure.Message)
	}
}
