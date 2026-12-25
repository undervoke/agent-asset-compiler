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
	list = slices.DeleteFunc(list, func(p Process) bool {
		return p.Started.IsZero() || p.Started.After(recorded[p.PID])
	})
	if service, err := h.openCodeService(); err == nil && len(list) > 0 {
		service.setStatus(ctx, list)
	}
	return list, nil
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

// setStatus sets what each session is doing, where the service tells. A
// subagent has a session of its own, which counts for the one that started it
// too: the terminal of that one shows what the subagent asks, and the end of
// the subagent wakes it.
func (s openCodeService) setStatus(ctx context.Context, list []Process) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var active map[string]any
	if s.Get(ctx, "/api/session/active", &active) != nil {
		return
	}
	doing, traced := map[string][]Status{}, true
	for id := range active {
		for status := s.activeStatus(ctx, id); id != ""; {
			doing[id] = append(doing[id], status)
			var session openCodeSession
			if s.Get(ctx, "/api/session/"+id, &session) != nil {
				traced = false
			}
			id = session.ParentID
		}
	}
	for i, p := range list {
		switch all := doing[p.ID]; {
		case slices.Contains(all, Waiting):
			list[i].Status = Waiting
		case !traced || slices.Contains(all, ""):
			// The service left out something that can count for this session.
		case len(all) > 0:
			list[i].Status = Working
		case s.rests(ctx, p.ID):
			list[i].Status = Idle
		}
	}
}

// activeStatus tells whether an active session waits for the user, or nothing
// when the service does not answer. It is for active ones only: asked about
// another, the service first loads the project with its plugins.
func (s openCodeService) activeStatus(ctx context.Context, id string) Status {
	for _, kind := range []string{"/permission", "/form"} {
		var pending []any
		if s.Get(ctx, "/api/session/"+id+kind, &pending) != nil {
			return ""
		} else if len(pending) > 0 {
			return Waiting
		}
	}
	return Working
}

type openCodeSession struct {
	ParentID string `json:"parentID"`
	// Time tells when the session last began and ceased to work.
	Time struct{ Busy, Idle float64 }
}

// rests reports whether neither the session nor one of the subagents that
// changed last works. A terminal with --standalone runs them in a server of its
// own, whose sessions the background service does not list as active, although
// both use one database.
func (s openCodeService) rests(ctx context.Context, id string) bool {
	var session openCodeSession
	var subagents []openCodeSession
	if s.Get(ctx, "/api/session/"+id, &session) != nil || s.Get(ctx, "/api/session?parentID="+id, &subagents) != nil {
		return false
	}
	return !slices.ContainsFunc(append(subagents, session), func(s openCodeSession) bool { return s.Time.Busy > s.Time.Idle })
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
