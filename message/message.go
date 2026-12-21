// Package message injects input into agent sessions and reports what is known
// about its acceptance.
package message

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/session"
)

// Kind is who the receiving agent sees as the author.
type Kind string

const (
	User      Kind = "user"      // the user's own message
	Synthetic Kind = "synthetic" // input the harness marks as not typed by the user
)

// Preference orders the injection timings.
type Preference string

const (
	Steer Preference = "steer" // also the empty preference
	Queue Preference = "queue"
)

// Timing is when the session takes the input while a turn runs. An idle
// session takes it at once whatever the timing.
type Timing string

const (
	Interrupt     Timing = "interrupt"   // abandon the running action
	NextAction    Timing = "next_action" // at the next input point of the turn, or the next turn when none is left
	NextTurn      Timing = "next_turn"   // only after the running turn ends
	TimingUnknown Timing = "unknown"     // the harness's own default, not known to be any of the above
)

var order = map[Preference][]Timing{
	"":    {NextAction, Interrupt, NextTurn},
	Steer: {NextAction, Interrupt, NextTurn},
	Queue: {NextAction, NextTurn, Interrupt},
}

// Message is one input. ID identifies it in receipts; an empty ID is generated.
type Message struct {
	ID       string     `json:"id,omitempty"` // a UUID
	Kind     Kind       `json:"kind"`
	Text     string     `json:"text"`
	Delivery Preference `json:"delivery,omitempty"`
}

// Outcome is what the evidence says about one submitted message.
type Outcome string

const (
	Accepted Outcome = "accepted"
	Rejected Outcome = "rejected"
	// Unconfirmed means the message may have arrived. Sending it again could
	// deliver it twice; Recheck looks for later evidence instead.
	Unconfirmed Outcome = "unknown"
)

// WakeOutcome is what APK did to make an idle session process the input. It
// says nothing about acceptance.
type WakeOutcome string

const (
	WakeImplicit     WakeOutcome = "implicit"      // accepted input starts an idle session by itself
	WakeRequested    WakeOutcome = "requested"     // a separate wake request was issued after acceptance
	WakeFailed       WakeOutcome = "failed"        // the separate request failed; the input stays queued
	WakeNotAttempted WakeOutcome = "not_attempted" // acceptance is not established, or the surface has no wake
)

type Wake struct {
	Outcome WakeOutcome `json:"outcome"`
	Detail  string      `json:"detail,omitempty"`
}

// Receipt describes one message that Inject handled.
type Receipt struct {
	MessageID string `json:"message_id"`
	// NativeID is the message's ID inside the harness, when it has one.
	NativeID    string     `json:"native_id,omitempty"`
	Kind        Kind       `json:"kind"`
	Preference  Preference `json:"preference"`
	Timing      Timing     `json:"timing"`
	Submitted   bool       `json:"submitted"`
	SubmittedAt time.Time  `json:"submitted_at"`
	Outcome     Outcome    `json:"outcome"`
	Evidence    string     `json:"evidence"`
	Wake        Wake       `json:"wake"`

	text string // what to send
}

func (r *Receipt) set(outcome Outcome, evidence string) { r.Outcome, r.Evidence = outcome, evidence }

// woken returns the receipt with the wake that acceptance implies where the
// surface starts an idle session by itself.
func (r Receipt) woken(supports session.Capabilities) Receipt {
	if r.Outcome == Accepted && supports.Supports("wake", "implicit") {
		r.Wake.Outcome = WakeImplicit
	}
	return r
}

// UnsupportedKindError reports, before anything is sent, that the surface
// cannot deliver the requested kind. The caller chooses another or gives up.
type UnsupportedKindError struct {
	Surface   session.Surface
	Kind      Kind
	Supported []Kind
}

func (e *UnsupportedKindError) Error() string {
	return fmt.Sprintf("%s does not support %q messages; it supports %v", e.Surface, e.Kind, e.Supported)
}

// ErrNotConnectable means the session has no open route, so nothing was sent.
var ErrNotConnectable = errors.New("session is not connectable")

// adapter submits prepared input to one interactive harness and records the
// evidence. An error means nothing was submitted.
type adapter struct {
	submit  func(context.Context, session.Connection, *Receipt) error
	recheck func(context.Context, session.Connection, *Receipt) error
}

var adapters = map[session.Surface]adapter{
	session.OpenCode:       {submitOpenCode, recheckOpenCode},
	session.ClaudeCode:     {submitClaude, recheckClaude},
	session.AntigravityCLI: {submitAntigravity, recheckAntigravity},
	session.CodexDesktop:   {submitCodex, recheckCodex},
	session.Pi:             {submitPi, recheckPi},
}

// Inject delivers one message and starts the session when it is idle. An error
// means nothing was submitted; after submission every outcome is in the
// receipt.
func Inject(ctx context.Context, c session.Connection, m Message) (Receipt, error) {
	r, err := prepare(c.Surface, c.Capabilities, m)
	if err != nil {
		return Receipt{}, err
	}
	if c.State != session.Connectable {
		return Receipt{}, fmt.Errorf("%w: %s %s is %s: %s", ErrNotConnectable, c.Harness, c.ID, c.State, c.Reason)
	}
	if ctx.Err() != nil {
		return Receipt{}, context.Cause(ctx)
	}
	if err := adapters[c.Surface].submit(ctx, c, &r); err != nil {
		return Receipt{}, err
	}
	return r.woken(c.Capabilities), nil
}

// Recheck looks again for evidence of an unconfirmed message. It never sends,
// but wakes a session that turns out to hold the message in its queue.
func Recheck(ctx context.Context, c session.Connection, r Receipt) (Receipt, error) {
	// Without an ID, every record that lacks one would match.
	if r.Outcome != Unconfirmed || r.MessageID == "" {
		return r, nil
	}
	err := adapters[c.Surface].recheck(ctx, c, &r)
	return r.woken(c.Capabilities), err
}

// prepare settles kind and timing before anything is sent.
func prepare(surface session.Surface, supports session.Capabilities, m Message) (Receipt, error) {
	supported := slices.DeleteFunc([]Kind{User, Synthetic}, func(k Kind) bool { return !supports.Supports("inject", string(k)) })
	if !slices.Contains(supported, m.Kind) {
		return Receipt{}, &UnsupportedKindError{surface, m.Kind, supported}
	}
	// A timing such as "interrupt" would otherwise be sent with the harness's
	// default. Delete when Preference is no longer a string.
	timings, ok := order[m.Delivery]
	if !ok {
		return Receipt{}, fmt.Errorf("unknown delivery preference %q", m.Delivery)
	}
	r := Receipt{MessageID: m.ID, Kind: m.Kind, Preference: m.Delivery, Timing: TimingUnknown, text: m.Text,
		SubmittedAt: time.Now(), Outcome: Unconfirmed, Wake: Wake{Outcome: WakeNotAttempted}}
	if r.Preference == "" {
		r.Preference = Steer
	}
	if r.MessageID == "" {
		r.MessageID = newUUID()
	}
	for _, timing := range timings {
		if supports.Supports("inject", string(timing)) {
			r.Timing = timing
			break
		}
	}
	return r, nil
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return strings.ToLower(fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
}

// poll repeats check until it finds evidence or the wait ends.
func poll(ctx context.Context, wait time.Duration, check func() bool) bool {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for !check() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true
}
