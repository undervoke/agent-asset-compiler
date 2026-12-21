package tool

import (
	_ "embed"
	"maps"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// Outcome is what a rule comes to when a call it covers is made. A sandbox can
// still stop a call that runs.
type Outcome string

const (
	// Prompt waits for a decision by the person at the terminal or, for a
	// worker, by its host.
	Prompt Outcome = "prompt"
	// Review leaves the decision to a model of the harness.
	Review Outcome = "review"
	// Run runs the call without a decision by anyone.
	Run     Outcome = "run"
	Reject  Outcome = "reject"
	Unknown Outcome = "unknown"
)

// Condition is what a session is launched with that decides about calls, such
// as {"approval_policy": "never"}. conditions.tsv has the names and values. An
// option that sets one stands for it: --dangerously-skip-permissions is the
// toolPermission always-proceed of Antigravity.
type Condition map[string]string

// Resolution is what a rule comes to under a condition.
type Resolution struct {
	// When lists the values that lead to the outcome. Empty means any launch.
	When    map[string][]string `json:"when,omitempty"`
	Outcome Outcome             `json:"outcome"`
	// VerifiedVersion is the version a call was made on. It is empty for what
	// only the documentation of the harness says.
	VerifiedVersion string `json:"verified_version,omitempty"`
	// Needs tells what an unknown outcome depends on.
	Needs []string `json:"needs,omitempty"`
	Note  string   `json:"note,omitempty"`
}

//go:embed conditions.tsv
var conditionsTable string

type conditionRow struct {
	effect  Effect
	targets []string
	Resolution
}

// conditions reads the table anew, because a plan passes what it holds on to a
// caller that can change it. The note of an unknown outcome tells what it
// depends on.
func conditions(surface session.Surface) (list []conditionRow) {
	for _, r := range host.Rows(conditionsTable) {
		if r[2] != string(surface) {
			continue
		}
		row := conditionRow{Effect(r[0]), strings.Split(r[1], ","), Resolution{When: whenOf(r[3]), Outcome: Outcome(r[4]), VerifiedVersion: r[5], Note: r[6]}}
		if row.Outcome == Unknown {
			row.Needs, row.Note = []string{r[6]}, ""
		}
		list = append(list, row)
	}
	return list
}

// kind is how conditions.tsv names what a target is.
func (t Target) kind() string {
	switch {
	case t.Server != "":
		return "mcp"
	case t.Command != "":
		return "command"
	}
	return t.Builtin
}

// resolutions returns what a rule comes to beside the others of the request.
func (p *planner) resolutions(r Rule) []Resolution {
	if p.applied[r] == "" {
		return nil
	}
	for _, other := range p.rules {
		if p.applied[other] != "" && slices.Index(strictness, other.Effect) < slices.Index(strictness, r.Effect) && other.covers(r.Target) {
			r = other
		}
	}
	switch {
	case r.Effect == Deny:
		return []Resolution{{Outcome: Reject, VerifiedVersion: p.supports.Find("tool_permission", string(Deny)).VerifiedVersion}}
	case p.applied[r] == hookHeld:
		return p.outcomes(r.Effect, "hook")
	}
	return p.outcomes(r.Effect, r.kind())
}

// outcomes returns what the table has for a kind of target. Its hook decides
// alike about every target.
func (p *planner) outcomes(effect Effect, kind string) []Resolution {
	for _, kind := range []string{kind, "*"} {
		var list []Resolution
		for _, row := range conditions(p.surface) {
			if row.effect == effect && slices.Contains(row.targets, kind) {
				list = append(list, row.Resolution)
			}
		}
		if list != nil {
			return append(list, unchecked(p.surface, list)...)
		}
	}
	return []Resolution{{Outcome: Unknown, Needs: []string{"a check of this tool on " + string(p.surface)}}}
}

// unchecked returns the values of a surface that a list does not mention for a
// name it depends on.
func unchecked(surface session.Surface, list []Resolution) (rest []Resolution) {
	known, all := map[string][]string{}, map[string][]string{}
	for _, resolution := range list {
		known = values(known, resolution.When)
	}
	for _, row := range conditions(surface) {
		all = values(all, row.When)
	}
	for _, name := range slices.Sorted(maps.Keys(known)) {
		missing := slices.DeleteFunc(all[name], func(value string) bool { return slices.Contains(known[name], value) })
		if len(missing) > 0 {
			rest = append(rest, Resolution{When: map[string][]string{name: missing}, Outcome: Unknown, Needs: []string{"a check under this condition"}})
		}
	}
	return rest
}

// Under returns what the rule comes to under the condition a caller launches
// with. The outcome is unknown when the condition leaves out something whose
// values do not all lead to the same one, or has a value nobody checked.
func (r Result) Under(condition Condition) Resolution {
	fits, needs := settle(r.Resolutions, condition, func(r Resolution) map[string][]string { return r.When },
		func(a, b Resolution) bool { return a.Outcome == b.Outcome })
	if needs != nil {
		return Resolution{Outcome: Unknown, Needs: needs}
	}
	result := fits[0]
	var notes []string
	for _, other := range fits {
		if other.VerifiedVersion != result.VerifiedVersion {
			result.VerifiedVersion = ""
		}
		if other.Note != "" && !slices.Contains(notes, other.Note) {
			notes = append(notes, other.Note)
		}
	}
	if len(fits) > 1 {
		result.When = nil
	}
	result.Note = strings.Join(notes, "; ")
	return result
}

// settle returns the cases a condition can lead to when they are the same for
// every value of what it leaves out, and otherwise what that depends on.
func settle[T any](cases []T, condition Condition, when func(T) map[string][]string, same func(a, b T) bool) (fits []T, needs []string) {
	all := map[string][]string{}
	for _, one := range cases {
		all = values(all, when(one))
	}
	absent := map[string][]string{} // the names the outcome depends on
	unchecked := []string{"a check under this condition"}
	for _, one := range cases {
		if !fit(when(one), condition) {
			continue
		}
		fits = append(fits, one)
		for name := range when(one) {
			if _, given := condition[name]; !given {
				absent[name] = all[name]
			}
		}
	}
	if len(fits) == 0 {
		return nil, unchecked
	}
	covered := func(launch Condition) bool {
		return slices.ContainsFunc(fits, func(one T) bool { return fit(when(one), launch) })
	}
	differs := slices.ContainsFunc(fits, func(other T) bool { return !same(fits[0], other) })
	switch {
	case differs && len(absent) == 0:
		return nil, unchecked // cases overlap, so none of them is the answer
	case differs || slices.ContainsFunc(launches(condition, absent), func(launch Condition) bool { return !covered(launch) }):
		return nil, slices.Sorted(maps.Keys(absent))
	}
	return fits, nil
}

// launches returns the condition with each combination of the absent values.
func launches(condition Condition, absent map[string][]string) []Condition {
	list := []Condition{condition}
	for name, values := range absent {
		var set []Condition
		for _, launch := range list {
			for _, value := range values {
				one := Condition{name: value}
				maps.Copy(one, launch)
				set = append(set, one)
			}
		}
		list = set
	}
	return list
}

// values adds the values that a case mentions for a name.
func values(all, when map[string][]string) map[string][]string {
	for name, list := range when {
		for _, value := range list {
			if !slices.Contains(all[name], value) {
				all[name] = append(all[name], value)
			}
		}
	}
	return all
}

// fit reports whether the condition can lead to a case.
func fit(when map[string][]string, condition Condition) bool {
	for name, values := range when {
		if given, ok := condition[name]; ok && !slices.Contains(values, given) {
			return false
		}
	}
	return true
}

// whenOf reads a condition column, such as "auto=true;client=tui|run".
func whenOf(column string) map[string][]string {
	when := map[string][]string{}
	for _, part := range strings.FieldsFunc(column, func(c rune) bool { return c == ';' }) {
		name, values, _ := strings.Cut(part, "=")
		when[name] = strings.Split(values, "|")
	}
	return when
}
