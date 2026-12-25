package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/hermes"
)

// connectHermes asks the gateway, which holds the sessions of every client.
func connectHermes(ctx context.Context, h Host, c *Connection) {
	c.Route = Route{Address: h.dir("HERMES_HOME", ".hermes"), Env: []string{"HOME=" + h.env("HOME")}}
	gateway, err := hermes.Dial(ctx, c.Route.Address, c.Route.Env)
	if err != nil {
		c.set(Unknown, err.Error())
		return
	}
	defer gateway.Close()
	c.Version = gateway.Version
	open, err := gateway.Sessions(ctx)
	if err != nil {
		c.set(Unknown, err.Error())
		return
	}
	if !slices.ContainsFunc(open, func(s hermes.Session) bool { return s.ID == c.ID }) {
		c.set(Unknown, hermes.ErrUnlisted.Error())
		return
	}
	c.set(Connectable, "")
}

var hermesStatus = map[string]Status{"starting": Working, "working": Working, "waiting": Waiting, "idle": Idle}

// runningHermes lists the sessions that the gateway tells it holds open, for a
// client or for a while after the last one vanished.
func runningHermes(ctx context.Context, h Host) ([]Process, error) {
	gateway, err := hermes.Dial(ctx, h.dir("HERMES_HOME", ".hermes"), []string{"HOME=" + h.env("HOME")})
	if errors.Is(err, hermes.ErrAbsent) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer gateway.Close()
	open, err := gateway.Sessions(ctx)
	var list []Process
	for _, s := range open {
		list = append(list, Process{Identity: Identity{ID: s.ID}, PID: gateway.PID, Status: hermesStatus[s.Status]})
	}
	return list, err
}

// hermesSessions leaves out what no picker of Hermes shows, such as the runs of
// its subagents, and what a compaction continued in another session.
const hermesSessions = `SELECT id, title, cwd, CAST(1000 * COALESCE(last_activity_at, started_at) AS INTEGER) AS at FROM sessions
	WHERE message_count > 0 AND COALESCE(end_reason, '') != 'compression'
	AND source NOT IN ('subagent', 'cron', 'kanban', 'tool', 'oneshot') ORDER BY at DESC LIMIT ?`

func listHermes(ctx context.Context, dir string, limit int) ([]Saved, error) {
	path := filepath.Join(dir, "state.db")
	db, err := openDatabase(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := query(ctx, db, hermesSessions, limit)
	var list []Saved
	for _, r := range rows {
		list = append(list, Saved{Identity: Identity{ID: r.text("id")}, Path: path, Title: r.text("title"), CWD: r.text("cwd"), UpdatedAt: time.UnixMilli(r.integer("at")).UTC()})
	}
	return list, err
}
