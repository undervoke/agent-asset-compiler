package message

import (
	"context"
	_ "embed"
	"encoding/json"
	"net"
	"time"

	"github.com/undervoke/agent-protocol-kit/session"
)

// PiReceiver is the extension that gives a Pi session a route for messages.
// The caller installs it in Pi's extensions directory.
//
//go:embed pi.ts
var PiReceiver string

var piDelivery = map[Timing]string{NextAction: "steer", NextTurn: "followUp", TimingUnknown: "steer"}

type piAnswer struct {
	Accepted bool
	Error    string
}

func submitPi(ctx context.Context, c session.Connection, r *Receipt) error {
	r.NativeID = r.MessageID
	answer, sent, err := callPi(ctx, c, map[string]any{"id": r.MessageID, "kind": r.Kind, "text": r.text, "deliverAs": piDelivery[r.Timing]})
	if err != nil && !sent {
		return err
	}
	r.Submitted = true
	switch {
	case err != nil:
		r.set(Unconfirmed, err.Error())
	case answer.Accepted:
		r.set(Accepted, "the receiver extension handed "+r.MessageID+" to Pi")
	default:
		r.set(Rejected, answer.Error)
	}
	return nil
}

func recheckPi(ctx context.Context, c session.Connection, r *Receipt) error {
	answer, _, err := callPi(ctx, c, map[string]any{"id": r.MessageID, "query": true})
	if err == nil && answer.Accepted {
		r.set(Accepted, "the receiver extension handed "+r.MessageID+" to Pi")
	}
	return err
}

// callPi exchanges one line each way. sent reports whether any of the request
// may have reached the extension.
func callPi(ctx context.Context, c session.Connection, request any) (answer piAnswer, sent bool, err error) {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", c.Route.Address)
	if err != nil {
		return answer, false, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return answer, true, err
	}
	return answer, true, json.NewDecoder(conn).Decode(&answer)
}
