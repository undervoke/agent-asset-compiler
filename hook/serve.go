package hook

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// Serve answers one hook invocation: it reads the event the surface wrote to
// the command's stdin and writes the reply the surface expects on stdout. On
// an error it writes nothing, and the command should exit non-zero, which the
// harness treats as a failed hook.
//
// Serve passes without calling handle what is no event of the surface: Grok
// Build also runs the hooks of Claude Code, and its own Stop once more when a
// session closes.
func Serve(surface session.Surface, in io.Reader, out io.Writer, handle func(Event) (Reply, error)) error {
	supports, err := surface.Capabilities("")
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	event, native, err := decode(surface.Harness(), raw)
	if errors.Is(err, errNoEvent) {
		return json.NewEncoder(out).Encode(object{})
	}
	if err != nil {
		return err
	}
	reply, err := handle(event)
	if err != nil {
		return err
	}
	if err := reply.check(surface, supports, event.Name); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(encode(event, native, reply))
}

var errNoEvent = errors.New("the hook ran for no event of the surface")

// payload joins the input fields of every harness that runs commands itself.
// Claude Code, Codex, Cursor and Hermes Agent use snake case, Antigravity camel
// case and Grok Build both.
type payload struct {
	HookEventName      string          `json:"hook_event_name"`
	SessionID          string          `json:"session_id"`
	ConversationID     string          `json:"conversation_id"`
	CWD                string          `json:"cwd"`
	WorkspaceRoots     []string        `json:"workspace_roots"`
	ToolName           string          `json:"tool_name"`
	ToolUseID          string          `json:"tool_use_id"`
	ToolInput          json.RawMessage `json:"tool_input"`
	ToolResponse       json.RawMessage `json:"tool_response"`
	ToolOutput         json.RawMessage `json:"tool_output"`
	Error              json.RawMessage `json:"error"`
	ErrorMessage       json.RawMessage `json:"error_message"`
	Source             string          `json:"source"`
	Reason             string          `json:"reason"`
	StopHookActive     bool            `json:"stop_hook_active"`
	LoopCount          int             `json:"loop_count"`
	AgyEvent           string          `json:"hookEventName"`
	AgyConversation    string          `json:"conversationId"`
	ContinuationActive bool            `json:"continuationActive"`
	Result             json.RawMessage `json:"result"`
	ToolCall           *struct {
		ID, Name string
		Args     json.RawMessage
	} `json:"toolCall"`
	Extra struct { // of Hermes Agent
		ToolCallID   string          `json:"tool_call_id"`
		Result       json.RawMessage `json:"result"`
		ErrorMessage json.RawMessage `json:"error_message"`
	} `json:"extra"`
}

// decode reads a native event. OpenCode and Pi run APK's own adapter, which
// already sends an Event.
func decode(harness string, raw []byte) (Event, payload, error) {
	var p payload
	if harness == "opencode" || harness == "pi" {
		var event Event
		return event, p, json.Unmarshal(raw, &event)
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return Event{}, p, err
	}
	if harness == "claude-code" && p.AgyEvent != "" { // Grok Build ran it
		return Event{}, p, errNoEvent
	}
	if harness == "hermes" {
		p.CWD = "" // that of the gateway, wherever the session works
	}
	p.HookEventName = cmp.Or(p.HookEventName, p.AgyEvent)
	event := Event{Identity: session.Identity{Harness: harness, ID: cmp.Or(p.SessionID, p.ConversationID, p.AgyConversation)}, CWD: p.CWD}
	for _, row := range bindings {
		if row.harness == harness && row.key == p.HookEventName {
			event.Name = Name(row.contract)
		}
	}
	if event.CWD == "" && len(p.WorkspaceRoots) > 0 {
		event.CWD = p.WorkspaceRoots[0]
	}
	switch event.Name {
	case BeforeTool, AfterTool:
		event.Tool = p.tool(harness)
		event.Permission = p.HookEventName == "PermissionRequest"
		failure := first(p.Error, p.ErrorMessage, p.Extra.ErrorMessage)
		event.Failed = len(failure) > 0
		event.Result = first(failure, p.ToolResponse, p.ToolOutput, p.Result, p.Extra.Result)
	case SessionStart:
		if p.Source != "" {
			resumed := p.Source != "startup" && p.Source != "clear" && p.Source != "new"
			event.Resumed = &resumed
		}
	case Stop:
		if harness == "grok" && p.Reason != "end_turn" { // the session closed
			return Event{}, p, errNoEvent
		}
		event.Continued = p.StopHookActive || p.ContinuationActive || p.LoopCount > 0
	default:
		return Event{}, p, fmt.Errorf("%s event %q is not bound", harness, p.HookEventName)
	}
	return event, p, nil
}

func (p payload) tool(harness string) *Tool {
	if p.ToolCall != nil {
		return &Tool{tool.Call{Name: p.ToolCall.Name, Input: p.ToolCall.Args}, p.ToolCall.ID}
	}
	call := tool.Call{Name: p.ToolName, Input: p.ToolInput}
	if harness == "grok" && strings.Contains(p.ToolName, "__") {
		call.Input = unwrapped(call)
	}
	return &Tool{call, cmp.Or(p.ToolUseID, p.Extra.ToolCallID)}
}

// unwrapped returns the arguments of an MCP tool, which Grok Build puts beside
// its name.
func unwrapped(call tool.Call) json.RawMessage {
	var wrapper struct {
		Name  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(call.Input, &wrapper) != nil || wrapper.Name != call.Name || wrapper.Input == nil {
		return call.Input
	}
	return wrapper.Input
}

// first returns the first value that carries something: harnesses send empty
// strings and nulls for absent fields.
func first(values ...json.RawMessage) json.RawMessage {
	for _, v := range values {
		if len(v) > 0 && !bytes.Equal(v, []byte(`""`)) && !bytes.Equal(v, []byte("null")) {
			return v
		}
	}
	return nil
}

type object = map[string]any

func encode(event Event, native payload, reply Reply) any {
	switch event.Harness {
	case "antigravity":
		return encodeAntigravity(event, native, reply)
	case "cursor":
		return encodeCursor(reply)
	case "hermes":
		return encodeHermes(reply)
	case "opencode", "pi":
		return reply
	}
	return encodeClaude(event, native, reply)
}

// encodeClaude also serves Codex, which adopted the same format but grants
// permission only in answer to its PermissionRequest.
func encodeClaude(event Event, native payload, reply Reply) object {
	// Codex runs the call when a denial gives no reason.
	if event.Harness == "codex" && reply.Decision == Deny && strings.TrimSpace(reply.Reason) == "" {
		reply.Reason = "denied by a hook"
	}
	output := object{"hookEventName": native.HookEventName}
	switch {
	case event.Permission && reply.Decision == Approve:
		output["decision"] = object{"behavior": "allow"}
	case event.Permission && reply.Decision == Deny:
		output["decision"] = object{"behavior": "deny", "message": reply.Reason}
	case reply.Decision == Deny || reply.Decision == Ask:
		output["permissionDecision"], output["permissionDecisionReason"] = reply.Decision, reply.Reason
	case reply.Decision == Approve && event.Harness == "claude-code":
		output["permissionDecision"], output["permissionDecisionReason"] = "allow", reply.Reason
	case reply.Context != "":
		output["additionalContext"] = reply.Context
	case reply.Continue != "":
		return object{"decision": "block", "reason": reply.Continue}
	default:
		return object{}
	}
	return object{"hookSpecificOutput": output}
}

func encodeAntigravity(event Event, native payload, reply Reply) object {
	switch {
	case reply.Decision == Deny:
		return object{"decision": "deny", "reason": reply.Reason}
	case reply.Decision == Ask:
		return object{"decision": "force_ask", "reason": reply.Reason}
	case reply.Decision == Approve:
		// "allow" still shows the permission prompt.
		return object{"decision": "auto_approve", "reason": reply.Reason}
	case reply.Continue != "":
		return object{"decision": "continue", "reason": reply.Continue}
	case reply.Context != "" && event.Name == SessionStart:
		return object{"injectSteps": []any{object{"systemMessage": object{"systemMessage": reply.Context}}}}
	case reply.Context != "":
		// The result can only be replaced, so the original goes back with it.
		var result string
		json.Unmarshal(native.Result, &result)
		return object{"overwriteResult": result + "\n\n" + reply.Context}
	}
	return object{}
}

func encodeCursor(reply Reply) object {
	switch {
	case reply.Decision == Deny:
		return object{"permission": "deny", "user_message": reply.Reason, "agent_message": reply.Reason}
	case reply.Context != "":
		return object{"additional_context": reply.Context}
	case reply.Continue != "":
		return object{"followup_message": reply.Continue}
	}
	return object{}
}

func encodeHermes(reply Reply) object {
	switch reply.Decision {
	case Deny:
		return object{"action": "block", "message": reply.Reason}
	case Ask:
		// Its approve asks the user.
		return object{"action": "approve", "message": reply.Reason}
	}
	return object{}
}
