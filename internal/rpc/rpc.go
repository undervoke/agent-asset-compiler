// Package rpc serves this module to the npm package, so that both run the same
// code. The npm package starts one process and exchanges a JSON value per line
// with it. Both sides ship in one release, which alone defines the format.
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/message"
)

// frame is a call when it has a Method, a question to the caller when it has
// To, and otherwise the answer to the call or question with its ID.
type frame struct {
	ID     int             `json:"id"`
	Method string          `json:"method,omitempty"`
	To     int             `json:"to,omitempty"` // the call the question belongs to
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *failure        `json:"error,omitempty"`
}

type failure struct {
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"` // what an error type tells beside its message
}

type server struct {
	mu        sync.Mutex
	out       *json.Encoder
	running   map[int]context.CancelFunc
	questions map[int]chan frame
	asked     int
	workers   map[int]*message.Worker // by the ID of the call that opened them
}

// call is one running call.
type call struct {
	*server
	context.Context
	id int
}

// Serve answers calls until in ends.
func Serve(in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s := &server{out: json.NewEncoder(out), running: map[int]context.CancelFunc{}, questions: map[int]chan frame{}, workers: map[int]*message.Worker{}}
	for decoder := json.NewDecoder(in); ; {
		var f frame
		if err := decoder.Decode(&f); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if f.Method == "" {
			s.settle(f)
			continue
		}
		each, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.running[f.ID] = cancel
		s.mu.Unlock()
		run := func() { s.run(call{s, each, f.ID}, f); cancel() }
		if ordered[f.Method] {
			run()
		} else {
			go run()
		}
	}
}

func (s *server) run(c call, f frame) {
	answer := frame{ID: f.ID}
	result, err := s.invoke(c, f)
	if err == nil {
		answer.Result, err = json.Marshal(result)
	}
	if err != nil {
		answer.Error = describe(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, f.ID)
	s.out.Encode(answer)
}

func (s *server) invoke(c call, f frame) (any, error) {
	method := methods[f.Method]
	if method == nil {
		return nil, fmt.Errorf("no method %q", f.Method)
	}
	return method(c, f.Params)
}

// settle passes on the answer to a question.
func (s *server) settle(f frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if waiting := s.questions[f.ID]; waiting != nil {
		waiting <- f
		delete(s.questions, f.ID)
	}
}

// ask puts a question to the caller of a call and waits for the answer.
func (s *server) ask(to int, params, answer any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	waiting := make(chan frame, 1)
	s.mu.Lock()
	s.asked++
	s.questions[s.asked] = waiting
	err = s.out.Encode(frame{ID: s.asked, To: to, Params: encoded})
	s.mu.Unlock()
	if err != nil {
		return err
	}
	f := <-waiting
	if f.Error != nil {
		return errors.New(f.Error.Message)
	}
	return decode(f.Result, answer)
}

func describe(err error) *failure {
	f := &failure{Message: err.Error()}
	var kind *message.UnsupportedKindError
	var feature *hook.UnsupportedError
	switch {
	case errors.As(err, &kind):
		f.Details = map[string]any{"code": "unsupported_kind", "surface": kind.Surface, "kind": kind.Kind, "supported": list(kind.Supported)}
	case errors.As(err, &feature):
		f.Details = map[string]any{"code": "unsupported", "surface": feature.Surface, "protocol": feature.Protocol, "feature": feature.Feature}
	case errors.Is(err, message.ErrNotConnectable):
		f.Details = map[string]any{"code": "not_connectable"}
	}
	return f
}
