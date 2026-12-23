package model

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// CompactionQuery asks about one model on the launch described by Query.
type CompactionQuery struct {
	Query // Dir, Env and Args as for List; Windows is unused.
	// Model needs its ID and, for Pi, its ContextWindow from List.
	Model Model
	// AllowProvider lets APK start Claude Code, which contacts the user's
	// provider. It sends no prompt and counts no tokens.
	AllowProvider bool
}

// CompactionStart reports where a fresh session starts to compact by itself
// without a target from CompactAt, in the same tokens as Compaction.Starts.
// It returns nil when unknown, including when automatic compaction is off.
//
// Pi starts one offline process. Extensions named in Args still run.
// Claude Code starts one process only with AllowProvider. A large first
// turn can raise its threshold. It is unknown with a percentage override, and
// after about 5 seconds for a model on its default window without a lower one
// ahead, such as claude-opus-4-6: that may be an answer from too early.
// Other harnesses return nil without starting a process.
func CompactionStart(ctx context.Context, surface session.Surface, q CompactionQuery) (*int, error) {
	probe := adapters[surface.Harness()].starts
	// Capabilities tells a misspelled surface from one that does not tell.
	if _, err := surface.Capabilities(""); err != nil || probe == nil {
		return nil, err
	}
	starts, err := probe(ctx, q)
	if err != nil || starts <= 0 {
		return nil, err
	}
	return &starts, nil
}

// Scope is what a target applies to.
type Scope struct {
	// Launch is one start of the harness, instead of a setting that stays.
	Launch bool `json:"launch"`
	// Model is the ID of one model, as in Model.ID, or "" for every model.
	Model string `json:"model"`
}

// Target is where a harness should start to compact by itself.
type Target struct {
	// Tokens is how full the context should be then. It is no limit: a tool
	// result or a prompt can take the context far beyond it before the harness
	// checks. What the harness keeps beside the summary counts again, so a low
	// target is either missed or met anew with every request.
	Tokens int   `json:"tokens"`
	Scope  Scope `json:"scope"`
	// Window is the context window of the model, as in Model.ContextWindow, or 0
	// if the caller does not know it.
	Window int `json:"window,omitempty"`
}

// Checkpoint is when a harness compares the context with the target.
type Checkpoint string

const (
	// BeforeRequest is before each request to the model, also between the tool
	// calls of a turn.
	BeforeRequest Checkpoint = "before_request"
	// AfterTurn is when a turn ended, before there is another prompt.
	AfterTurn Checkpoint = "after_turn"
)

// Compaction is how a surface can meet a target.
type Compaction struct {
	Settings []tool.Setting    `json:"settings,omitempty"`
	Args     []string          `json:"args,omitempty"` // options to launch with
	Env      map[string]string `json:"env,omitempty"`  // variables to launch with
	// Scope is what the values above apply to: that of the target, or one launch
	// where a surface has no setting that stays.
	Scope Scope `json:"scope"`
	// Starts is the number of tokens where compaction starts with them, by what
	// the last answer reports, cached tokens and output included, and the
	// estimate of the harness for what came after it. It differs from the target
	// where the harness limits it, and is 0 where nothing can meet the target.
	// Without Target.Window it holds for a window that is large enough.
	Starts int          `json:"starts"`
	Checks []Checkpoint `json:"checks,omitempty"`
	Needs  []string     `json:"needs,omitempty"`  // conditions the caller has to meet
	Limits []string     `json:"limits,omitempty"` // what stays without guarantee
}

// CompactAt converts a target. It writes and starts nothing.
func CompactAt(surface session.Surface, t Target) (Compaction, error) {
	// 0 would make some harnesses compact with every request. Delete when
	// callers can no longer pass numbers from a file or a request.
	if t.Tokens <= 0 {
		return Compaction{}, fmt.Errorf("%d tokens is no target", t.Tokens)
	}
	supports, err := surface.Capabilities("")
	if err != nil {
		return Compaction{}, err
	}
	convert := adapters[surface.Harness()].compactAt
	if convert == nil {
		return Compaction{Limits: []string{fmt.Sprintf("%s compacts by itself, and has no option for where", surface)}}, nil
	}
	if only := wider(supports, t.Scope); only != "" {
		return Compaction{Limits: []string{fmt.Sprintf("%s has this only as %s, which covers more than the target; ask for that scope to use it", surface, only)}}, nil
	}
	return convert(t), nil
}

// wider names what a surface has when all of it would change more than the
// scope that was asked for.
func wider(supports session.Capabilities, asked Scope) string {
	launch, model := supports.Supports("auto_compaction", "launch"), supports.Supports("auto_compaction", "model")
	switch {
	case launch && asked.Model != "" && (asked.Launch || !model):
		return "an option for one launch, for every model that it uses"
	case launch:
		return ""
	case asked.Launch && model:
		return "a setting that stays, for one model or every model"
	case asked.Launch || asked.Model != "" && !model:
		return "a setting that stays, for every model"
	}
	return ""
}

// claudeReserve is what Claude Code keeps free below the window it is given:
// 20000 tokens for the summary and 13000 more.
const claudeReserve = 33000

func claudeCompaction(t Target) Compaction {
	if t.Scope.Model == "default" {
		return Compaction{Limits: []string{`Claude Code keeps no setting for "default"; name the model that it stands for`}}
	}
	c := Compaction{Scope: t.Scope, Checks: []Checkpoint{BeforeRequest},
		Needs: []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW and CLAUDE_AUTOCOMPACT_PCT_OVERRIDE are not set, also not by the env of a settings file, because both count more",
			"autoCompactEnabled is not false and DISABLE_AUTO_COMPACT is not set"},
		Limits: []string{"starts up to 20000 tokens later for a model whose answers are limited to fewer than 20000 tokens"}}
	window := t.Tokens + claudeReserve
	if t.Window > 0 && window > t.Window {
		window = t.Window
		c.Limits = append(c.Limits, "Claude Code starts no later than 33000 tokens before the end of the window")
	}
	if window < 100000 {
		window = 100000
		c.Limits = append(c.Limits, "Claude Code takes no window below 100000 tokens, which starts at 67000")
	}
	if t.Window == 0 {
		c.Limits = append(c.Limits, "a model whose window ends less than 33000 tokens after the target starts earlier")
	}
	c.Starts = window - claudeReserve
	if t.Scope.Launch {
		c.Args = []string{"--autocompact", strconv.Itoa(window)}
		return c
	}
	c.Needs = append(c.Needs, "no launch has --autocompact, which counts more")
	key := []string{"autoCompactWindow"}
	if t.Scope.Model == "" {
		c.Limits = append(c.Limits, "the one that modelSettings has for a model, where /autocompact saves it, counts more")
	} else {
		key = []string{"modelSettings", t.Scope.Model, "autoCompactWindow"}
	}
	c.Settings = []tool.Setting{{File: "settings", Key: key, Value: window}}
	return c
}

func codexCompaction(t Target) Compaction {
	c := Compaction{Starts: t.Tokens, Checks: []Checkpoint{BeforeRequest},
		// Codex can also count from the end of the first request on.
		Settings: []tool.Setting{{File: "settings", Key: []string{"model_auto_compact_token_limit"}, Value: t.Tokens},
			{File: "settings", Key: []string{"model_auto_compact_token_limit_scope"}, Value: "total"}},
		Limits: []string{"checked on the App Server of the bundled CLI; when Codex Desktop reads the setting is unknown"}}
	// Codex takes the 90% of the window in its catalog, not of the 95% of it that
	// a thread stores as model_context_window.
	switch most := t.Window / 10 * 9; {
	case t.Window == 0:
		c.Limits = append(c.Limits, "Codex Desktop starts no later than at 90% of the window of a model")
	case t.Tokens > most:
		c.Starts = most
		c.Limits = append(c.Limits, "Codex Desktop starts no later than at 90% of the window")
	}
	return c
}

// openCodeStart is where OpenCode starts with an input limit. It keeps 15% of the
// limit free, and at least 16000 tokens from 32000 on.
func openCodeStart(input int) int {
	free := input * 15 / 100
	if input >= 32000 {
		free = max(free, 16000)
	}
	return input - free
}

func openCodeCompaction(t Target) Compaction {
	c := Compaction{Scope: Scope{Model: t.Scope.Model}, Starts: t.Tokens, Checks: []Checkpoint{BeforeRequest},
		Needs:  []string{"compaction.auto is not false"},
		Limits: []string{"OpenCode writes the summary ahead, up to 60000 tokens earlier, unless compaction.background is false"}}
	if t.Scope.Model == "" {
		return reserve(c, t, "OpenCode", "compaction", "buffer")
	}
	provider, model, _ := strings.Cut(t.Scope.Model, "/")
	// OpenCode would add a model without a name to the settings of the user.
	// Delete when Scope holds the provider by itself.
	if provider == "" || model == "" {
		return Compaction{Limits: []string{fmt.Sprintf("OpenCode names a model as provider/model, not as %q", t.Scope.Model)}}
	}
	if t.Window == 0 {
		return Compaction{Limits: []string{"OpenCode has this only as the input limit of a model, so the target has to tell its window, or this could raise the limit"}}
	}
	input := t.Tokens
	for openCodeStart(input) < t.Tokens {
		input += t.Tokens - openCodeStart(input)
	}
	if input > t.Window {
		input, c.Starts = t.Window, openCodeStart(t.Window)
		c.Limits = append(c.Limits, "OpenCode keeps 15% of the window free, and at least 16000 tokens, unless compaction.buffer sets it for every model")
	}
	c.Settings = []tool.Setting{{File: "settings", Key: []string{"providers", provider, "models", model, "limit", "input"}, Value: input}}
	c.Needs = append(c.Needs, "compaction.buffer is not set, because it then decides how much stays free",
		"OpenCode offers the model, because the setting adds one that it does not know",
		"the window is from before this setting, because model.List then tells the limit that it sets")
	c.Limits = append(c.Limits, "OpenCode shows the use of the context against the input limit that this sets")
	return c
}

func piCompaction(t Target) Compaction {
	c := Compaction{Scope: Scope{Model: t.Scope.Model}, Starts: t.Tokens, Checks: []Checkpoint{BeforeRequest, AfterTurn},
		Needs:  []string{"compaction.enabled is not false"},
		Limits: []string{"Pi compacts nothing while the context has fewer recent tokens than compaction.keepRecentTokens, by default 20000"}}
	if t.Scope.Model == "" {
		c.Limits = append(c.Limits, "the one that compaction.modelOverrides has for a model counts more")
		return reserve(c, t, "Pi", "compaction", "reserveTokens")
	}
	return reserve(c, t, "Pi", "compaction", "modelOverrides", t.Scope.Model, "reserveTokens")
}

// reserve sets what a harness keeps free, because it counts from the end of the
// window.
func reserve(c Compaction, t Target, harness string, key ...string) Compaction {
	if t.Window == 0 {
		return Compaction{Limits: []string{harness + " counts from the end of the window, which the target has to tell"}}
	}
	if t.Tokens > t.Window {
		c.Starts = t.Window
		c.Limits = append(c.Limits, "it starts no later than at the end of the window")
	}
	c.Settings = []tool.Setting{{File: "settings", Key: key, Value: t.Window - c.Starts}}
	if t.Scope.Model == "" {
		c.Limits = append(c.Limits, "a model with another window starts as many tokens before its own end")
	}
	return c
}

func antigravityCompaction(t Target) Compaction {
	c := Compaction{Scope: Scope{Launch: true}, Starts: t.Tokens, Checks: []Checkpoint{BeforeRequest},
		Limits: []string{"whether the variable reaches a shared server of agy that runs already is unknown"}}
	switch {
	case t.Window == 0:
		c.Limits = append(c.Limits, "Antigravity ignores a target above the window of the model, and starts where its service says")
	case t.Tokens > t.Window:
		c.Starts = t.Window
		c.Limits = append(c.Limits, "Antigravity takes no target above the window")
	}
	if c.Starts < 20000 {
		c.Starts = 20000
		c.Limits = append(c.Limits, "Antigravity fails every turn with a target below about 16000 tokens, so this keeps to 20000")
	}
	c.Env = map[string]string{"AGY_CLI_AUTO_COMPACT_OVERRIDE": strconv.Itoa(c.Starts)}
	return c
}
