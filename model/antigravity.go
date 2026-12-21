package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// agyEfforts are the values of --effort.
var agyEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}

// antigravity reads "agy models", which prints a line for each effort of a
// model, such as "gemini-4-neon-high" and "Gemini 4 Neon (High)". A worker
// would tell the same, but only in a conversation that it leaves behind.
func antigravity(ctx context.Context, q Query) ([]Model, error) {
	q.Args = append(slices.Clip(q.Args), "models")
	cmd := q.command(ctx, "agy")
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agy models: %w: %s", err, strings.TrimSpace(said.String()))
	}
	var list []Model
	for line := range strings.Lines(string(out)) {
		id, name, printed := strings.Cut(strings.TrimSpace(line), "\t")
		if !printed {
			continue
		}
		one := Model{ID: id, Name: name}
		if at := strings.LastIndex(id, "-"); at > 0 && slices.Contains(agyEfforts, id[at+1:]) {
			shown, _, _ := strings.Cut(name, " (")
			one = Model{ID: id[:at], Name: shown, Efforts: []string{id[at+1:]}}
		}
		if i := slices.IndexFunc(list, func(m Model) bool { return m.ID == one.ID }); i >= 0 {
			list[i].Efforts = append(list[i].Efforts, one.Efforts...)
			continue
		}
		list = append(list, one)
	}
	return list, nil
}
