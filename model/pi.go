package model

import (
	"context"
	"errors"
)

// piLevels are the levels of Pi. One of extra is offered only when a model
// names a value for it, and any other unless the model rules it out.
var piLevels = []struct {
	name  string
	extra bool
}{{"off", false}, {"minimal", false}, {"low", false}, {"medium", false}, {"high", false}, {"xhigh", true}, {"max", true}}

type piModel struct {
	ID, Provider, Name string
	ContextWindow      int
	Reasoning          bool
	ThinkingLevelMap   map[string]*string
}

type piAnswer struct {
	Type, ID, Error string
	Data            struct{ Models []piModel }
}

// pi reads the models as Pi holds them, and works out the levels from that. Pi
// tells them only for the model it has selected, and selecting each one would
// run the handlers of extensions.
func pi(ctx context.Context, q Query) ([]Model, error) {
	p, err := start(q.command(ctx, "pi", "--mode", "rpc", "--no-session", "--no-mcp"))
	if err != nil {
		return nil, err
	}
	defer p.close()
	answer, err := ask(p, map[string]string{"id": "models", "type": "get_available_models"}, func(a piAnswer) bool { return a.Type == "response" && a.ID == "models" })
	if err != nil {
		return nil, err
	}
	if answer.Error != "" {
		return nil, errors.New("pi: " + answer.Error)
	}
	var list []Model
	for _, m := range answer.Data.Models {
		list = append(list, Model{ID: m.Provider + "/" + m.ID, Name: m.Name, ContextWindow: m.ContextWindow, Efforts: m.levels()})
	}
	return list, nil
}

func (m piModel) levels() []string {
	if !m.Reasoning {
		return []string{"off"}
	}
	var list []string
	for _, level := range piLevels {
		if value, named := m.ThinkingLevelMap[level.name]; value != nil || !named && !level.extra {
			list = append(list, level.name)
		}
	}
	return list
}
