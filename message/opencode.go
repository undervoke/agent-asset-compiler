package message

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/session"
)

var openCodeDelivery = map[Timing]string{NextAction: "steer", NextTurn: "queue", TimingUnknown: "steer"}

func openCodeID(r *Receipt) string { return "msg_" + strings.ReplaceAll(r.MessageID, "-", "") }

// submitOpenCode admits the message to the session's inbox. The server starts
// an idle session itself, and treats a repeated ID as the same message.
func submitOpenCode(ctx context.Context, c session.Connection, r *Receipt) error {
	r.NativeID = openCodeID(r)
	body, err := json.Marshal(map[string]string{"id": r.NativeID, "text": r.text, "delivery": openCodeDelivery[r.Timing]})
	if err != nil {
		return err
	}
	status, answer, err := openCode(ctx, c, http.MethodPost, c.ID+"/synthetic", body)
	r.Submitted = true
	switch {
	case err != nil:
		r.set(Unconfirmed, err.Error())
	case status < 300:
		r.set(Accepted, "the server admitted "+r.NativeID+" to the session inbox")
	case status < 500:
		r.set(Rejected, fmt.Sprintf("%d %s", status, answer))
	default:
		r.set(Unconfirmed, fmt.Sprintf("%d %s", status, answer))
	}
	return nil
}

// recheckOpenCode finds the message where it waits or where it was delivered.
func recheckOpenCode(ctx context.Context, c session.Connection, r *Receipt) error {
	r.NativeID = openCodeID(r)
	status, _, err := openCode(ctx, c, http.MethodGet, c.ID+"/message/"+r.NativeID, nil)
	if err != nil {
		return err
	}
	if status < 300 {
		r.set(Accepted, "the session delivered "+r.NativeID)
		return nil
	}
	waits, err := waitsInOpenCode(ctx, c, r.NativeID)
	if waits {
		r.set(Accepted, "the session inbox holds "+r.NativeID)
	}
	return err
}

// waitsInOpenCode reports whether the session's inbox holds an item.
func waitsInOpenCode(ctx context.Context, c session.Connection, id string) (bool, error) {
	status, answer, err := openCode(ctx, c, http.MethodGet, c.ID+"/inbox", nil)
	if err != nil {
		return false, err
	}
	if status >= 300 {
		return false, fmt.Errorf("the session inbox answered %d %s", status, answer)
	}
	var inbox struct{ Data []struct{ ID string } }
	err = json.Unmarshal(answer, &inbox)
	return slices.ContainsFunc(inbox.Data, func(item struct{ ID string }) bool { return item.ID == id }), err
}

func openCode(ctx context.Context, c session.Connection, method, path string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, c.Route.Address+"/api/session/"+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.SetBasicAuth("opencode", c.Route.Secret)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	return response.StatusCode, answer, err
}
