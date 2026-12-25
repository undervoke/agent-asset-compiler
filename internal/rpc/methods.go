package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/skill"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// ordered methods finish before the next frame is read: the output of a worker
// has to be observed in order, by a worker that is already open.
var ordered = map[string]bool{"cancel": true, "worker.open": true, "worker.observe": true, "worker.close": true}

// methods are called by npm/src with the same names. No compiler checks that
// the two agree, only the npm case of compat.
var methods = map[string]func(call, json.RawMessage) (any, error){
	"cancel": method(func(c call, p struct{ ID int }) (any, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if cancel := c.running[p.ID]; cancel != nil {
			cancel(errAborted)
		}
		return nil, nil
	}),

	"session.current": method(func(_ call, p struct{ Env environment }) (any, error) {
		return p.Env.host().Current()
	}),
	"session.variables": method(func(call, struct{}) (any, error) { return session.Variables(), nil }),
	"session.running": method(func(c call, p struct{ Env environment }) (any, error) {
		return p.Env.host().Running(c), nil
	}),
	"session.openCodePresence": method(func(call, struct{}) (any, error) { return session.OpenCodePresence, nil }),
	"session.connect": method(func(c call, p struct {
		Env      environment
		Identity session.Identity
	}) (any, error) {
		return p.Env.host().Connect(c, p.Identity)
	}),
	"session.capabilities": method(func(_ call, p struct {
		Surface session.Surface
		Version string
	}) (any, error) {
		return p.Surface.Capabilities(p.Version)
	}),
	"session.store": method(func(_ call, p struct {
		Env     environment
		Surface session.Surface
	}) (any, error) {
		return p.Env.host().Store(p.Surface)
	}),
	"session.list": method(func(c call, p struct {
		Store session.Store
		Limit int
	}) (any, error) {
		saved, err := p.Store.List(c, p.Limit)
		return list(saved), err
	}),
	"session.read": method(func(c call, p struct{ Selection session.Selection }) (any, error) {
		return session.Read(c, p.Selection)
	}),
	"session.mark": method(func(c call, p struct {
		Store     session.Store
		SessionID string `json:"session_id"`
	}) (any, error) {
		return p.Store.Mark(c, p.SessionID)
	}),
	"session.transfer": method(func(c call, p struct {
		From session.Selection
		To   session.Destination
	}) (any, error) {
		return session.Transfer(c, p.From, p.To)
	}),

	"message.inject": connected(func(c call, connection session.Connection, p struct {
		reached
		Message message.Message
	}) (any, error) {
		return message.Inject(c, connection, p.Message)
	}),
	"message.recheck": connected(func(c call, connection session.Connection, p struct {
		reached
		Receipt message.Receipt
	}) (any, error) {
		return message.Recheck(c, connection, p.Receipt)
	}),
	"message.compactIdle": connected(func(c call, connection session.Connection, _ reached) (any, error) {
		return message.CompactIdle(c, connection)
	}),
	"message.claudeCompactor": method(func(call, struct{}) (any, error) { return message.ClaudeCompactor(), nil }),
	"message.piReceiver":      method(func(call, struct{}) (any, error) { return message.PiReceiver, nil }),

	"worker.open": method(func(c call, p struct {
		Surface      session.Surface
		Version      string
		SessionID    string `json:"session_id"`
		Capabilities session.Capabilities
	}) (any, error) {
		// The worker outlives this call and its context.
		writes, stop := context.WithCancel(context.WithoutCancel(c))
		opened, err := message.NewWorker(p.Surface, p.Version, p.SessionID, stdin{call{c.server, writes, c.id}})
		if err != nil {
			stop()
			return nil, err
		}
		if p.Capabilities != nil {
			opened.Restrict(p.Capabilities)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.workers[c.id] = &worker{opened, stop}
		return c.id, nil
	}),
	"worker.inject": method(func(c call, p struct {
		Worker  int
		Message message.Message
	}) (any, error) {
		worker, err := c.worker(p.Worker)
		if err != nil {
			return nil, err
		}
		return worker.Inject(c, p.Message)
	}),
	"worker.recheck": method(func(c call, p struct {
		Worker  int
		Receipt message.Receipt
	}) (any, error) {
		worker, err := c.worker(p.Worker)
		if err != nil {
			return nil, err
		}
		return worker.Recheck(p.Receipt), nil
	}),
	"compact.cursor": method(func(c call, p struct{ Selection session.Selection }) (any, error) {
		before, err := session.Read(c, p.Selection)
		if err != nil {
			return nil, err
		}
		var signals message.CompactSignals
		if err := c.ask(c, c.id, nil, &signals); err != nil {
			return nil, err
		}
		after, err := session.Read(c, p.Selection)
		if err != nil {
			return nil, err
		}
		return message.JudgeCompaction(before, after, signals), nil
	}),
	"worker.observe": method(func(c call, p struct {
		Worker int
		Line   string
	}) (any, error) {
		worker, err := c.worker(p.Worker)
		if err != nil {
			return nil, err
		}
		worker.Observe([]byte(p.Line))
		return nil, nil
	}),
	"worker.close": method(func(c call, p struct{ Worker int }) (any, error) {
		worker, err := c.worker(p.Worker)
		if err != nil {
			return nil, nil
		}
		worker.EndCompactionWait()
		worker.release()
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.workers, p.Worker)
		return nil, nil
	}),

	"skill.compile": method(func(_ call, p struct {
		Target string
		Source skill.Source
	}) (any, error) {
		result, err := skill.Compile(p.Target, p.Source)
		return map[string]any{"preamble": result.Preamble, "body": result.Body, "files": result.Files()}, err
	}),
	"skill.resolve": method(func(_ call, p struct {
		Target, Scope, ID string
		Roots             skill.Roots
	}) (any, error) {
		return skill.Resolve(p.Target, p.Scope, p.ID, p.Roots)
	}),

	"hook.bind": method(func(_ call, p struct {
		Surface session.Surface
		Binding hook.Binding
	}) (any, error) {
		return hook.Bind(p.Surface, p.Binding)
	}),
	"hook.resolve": method(func(_ call, p struct {
		Surface     session.Surface
		Scope, Name string
		Roots       host.Roots
	}) (any, error) {
		return hook.Resolve(p.Surface, p.Scope, p.Name, p.Roots)
	}),
	"hook.check": method(func(c call, p struct {
		Surface session.Surface
		Scope   string
		Binding hook.Binding
		Roots   host.Roots
		CWD     string
	}) (any, error) {
		return hook.Check(c, p.Surface, p.Scope, p.Binding, p.Roots, p.CWD)
	}),
	"hook.serve": method(func(c call, p struct {
		Surface session.Surface
		Input   string
	}) (any, error) {
		var output strings.Builder
		err := hook.Serve(p.Surface, strings.NewReader(p.Input), &output, func(event hook.Event) (reply hook.Reply, err error) {
			err = c.ask(c, c.id, event, &reply)
			return reply, err
		})
		return output.String(), err
	}),
	"hook.guard": method(func(_ call, p struct {
		Surface session.Surface
		Rules   []tool.Rule
		Servers []tool.Server
		Event   hook.Event
	}) (any, error) {
		return hook.Guard(p.Surface, p.Rules, p.Servers)(p.Event)
	}),

	"tool.names": method(func(_ call, p struct {
		Surface session.Surface
		Target  target
		Servers []tool.Server
	}) (any, error) {
		return list(tool.Names(p.Surface, p.Target.Target, p.Servers)), nil
	}),
	"tool.identify": method(func(_ call, p struct {
		Surface session.Surface
		Call    hook.Tool
		Servers []tool.Server
	}) (any, error) {
		return list(tool.Identify(p.Surface, p.Call.Call, p.Servers)), nil
	}),
	"tool.decide": method(func(_ call, p struct {
		Surface session.Surface
		Rules   []tool.Rule
		Call    hook.Tool
		Servers []tool.Server
	}) (any, error) {
		if rule, found := tool.Decide(p.Surface, p.Rules, p.Call.Call, p.Servers); found {
			return rule, nil
		}
		return nil, nil
	}),
	"tool.expose": method(func(_ call, p struct {
		Surface  session.Surface
		Exposure exposure
		Servers  []tool.Server
	}) (any, error) {
		return plan(tool.Expose(p.Surface, p.Exposure.targets(), p.Servers))
	}),
	"tool.configure": method(func(_ call, p struct {
		Surface  session.Surface
		Exposure exposure
		Start    map[string]tool.State
		Servers  []tool.Server
	}) (any, error) {
		return plan(tool.Configure(p.Surface, p.Exposure.targets(), p.Start, p.Servers))
	}),
	"tool.readToggle": method(func(_ call, p struct {
		Surface session.Surface
		Scope   string
		Entry   any
	}) (any, error) {
		return tool.ReadToggle(p.Surface, p.Scope, p.Entry)
	}),
	"tool.permit": method(func(_ call, p struct {
		Surface session.Surface
		Rules   []tool.Rule
		Servers []tool.Server
	}) (any, error) {
		return plan(tool.Permit(p.Surface, p.Rules, p.Servers))
	}),
	"tool.under": method(func(_ call, p struct {
		Result    tool.Result
		Condition tool.Condition
	}) (any, error) {
		return p.Result.Under(p.Condition), nil
	}),
	"tool.through": method(func(_ call, p struct {
		Result    tool.Result
		Condition tool.Condition
	}) (any, error) {
		return p.Result.Through(p.Condition), nil
	}),
	"tool.resolve": method(func(_ call, p struct {
		Surface           session.Surface
		Scope, File, Name string
		Roots             host.Roots
	}) (any, error) {
		return tool.Resolve(p.Surface, p.Scope, p.File, p.Name, p.Roots)
	}),

	"model.list": method(func(c call, p struct {
		Surface session.Surface
		Dir     string
		Env     environment
		Args    []string
		Windows []string
	}) (any, error) {
		return listed(model.List(c, p.Surface, model.Query{Dir: p.Dir, Env: p.Env.list(), Args: p.Args, Windows: p.Windows}))
	}),
	"model.fromCursor": method(func(_ call, p struct{ Listed json.RawMessage }) (any, error) {
		return listed(model.FromCursor(p.Listed))
	}),
	"model.compactionStart": method(func(c call, p struct {
		Surface       session.Surface
		Dir           string
		Env           environment
		Args          []string
		Model         model.Model
		AllowProvider bool `json:"allow_provider"`
	}) (any, error) {
		query := model.Query{Dir: p.Dir, Env: p.Env.list(), Args: p.Args}
		return model.CompactionStart(c, p.Surface, model.CompactionQuery{Query: query, Model: p.Model, AllowProvider: p.AllowProvider})
	}),
	"model.compactAt": method(func(_ call, p struct {
		Surface session.Surface
		Target  model.Target
	}) (any, error) {
		return model.CompactAt(p.Surface, p.Target)
	}),
}

func prepareCompaction(c call, f frame) (func() (any, error), error) {
	var p struct {
		Worker int
		Ask    message.Compaction
	}
	if err := decode(f.Params, &p); err != nil {
		return nil, err
	}
	worker, err := c.worker(p.Worker)
	if err != nil {
		return nil, err
	}
	if f.Method == "worker.compact" {
		wait, err := worker.BeginCompaction(c, p.Ask)
		if err != nil {
			return nil, err
		}
		return func() (any, error) { return wait() }, nil
	}
	write := worker.BeginCompactionCancel(c)
	return func() (any, error) {
		if write == nil {
			return nil, nil
		}
		return nil, write()
	}, nil
}

func method[P any](run func(call, P) (any, error)) func(call, json.RawMessage) (any, error) {
	return func(c call, raw json.RawMessage) (any, error) {
		var params P
		if err := decode(raw, &params); err != nil {
			return nil, err
		}
		return run(c, params)
	}
}

// decode rejects unknown fields: a rule whose "tool" is misspelled would
// otherwise apply to the whole server. Delete when JavaScript callers, which
// nothing type-checks, are no longer supported.
func decode(raw json.RawMessage, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

// environment is that of the calling process, which can change after it
// started this one.
type environment map[string]string

func (e environment) host() session.Host {
	return session.Host{Getenv: func(name string) string { return e[name] }}
}

// list is nil only for a caller that sent none. An empty one stands for a launch
// without any variable, not for that of this process.
func (e environment) list() []string {
	if e == nil {
		return nil
	}
	list := []string{}
	for name, value := range e {
		list = append(list, name+"="+value)
	}
	return list
}

// target also decodes a rule or a result, which name one too, so a caller can
// pass on what another method returned.
type target = tool.Result

func targets(results []target) (list []tool.Target) {
	for _, r := range results {
		list = append(list, r.Target)
	}
	return list
}

type exposure struct {
	Show, Hide []target
	Reach      []tool.Access
}

func (e exposure) targets() tool.Exposure {
	return tool.Exposure{Show: targets(e.Show), Hide: targets(e.Hide), Reach: e.Reach}
}

// reached is a connection as the caller holds it: without its route, which is
// never encoded, so each use finds the route again.
type reached struct {
	Env        environment
	Connection session.Connection
}

func (t reached) connect(c call) (session.Connection, error) {
	connection, err := t.Env.host().Connect(c, t.Connection.Identity)
	if t.Connection.Capabilities != nil {
		connection.Capabilities = t.Connection.Capabilities
	}
	return connection, err
}

// connected runs a method whose parameters embed reached on the connection
// that they name.
func connected[P interface {
	connect(call) (session.Connection, error)
}](run func(call, session.Connection, P) (any, error)) func(call, json.RawMessage) (any, error) {
	return method(func(c call, p P) (any, error) {
		connection, err := p.connect(c)
		if err != nil {
			return nil, err
		}
		return run(c, connection, p)
	})
}

func (s *server) worker(id int) (*worker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if worker := s.workers[id]; worker != nil {
		return worker, nil
	}
	return nil, fmt.Errorf("no open worker %d", id)
}

// stdin is the stdin of a worker, which its owner writes to. Unlike a Writer,
// a Node stream does not count what it wrote before it failed.
type stdin struct{ call }

func (s stdin) Write(line []byte) (int, error) {
	var answer struct {
		Failed string
		Begun  bool // some of the line may have been written
	}
	err := s.ask(s, s.id, string(line), &answer)
	switch {
	case err != nil && s.Err() != nil:
		return 1, err // the owner knows whether it began, and corrects this
	case err != nil:
		return 0, err
	case answer.Failed == "":
		return len(line), nil
	case answer.Begun:
		return 1, errors.New(answer.Failed)
	}
	return 0, errors.New(answer.Failed)
}

// list, plan and listed return empty lists as such, which would become null.
func list[T any](items []T) []T { return append([]T{}, items...) }

func plan(p tool.Plan, err error) (any, error) {
	p.Results = list(p.Results)
	return p, err
}

func listed(models []model.Model, err error) (any, error) { return list(models), err }
