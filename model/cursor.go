package model

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// cursorEfforts are the names that others found for the effort. None was tried.
var cursorEfforts = []string{"effort", "reasoning", "reasoning_effort"}

type cursorParam struct{ ID, Value string }

type cursorModel struct {
	ID, DisplayName string
	Parameters      []struct {
		ID     string
		Values []struct{ Value string }
	}
	Variants []struct {
		Params    []cursorParam
		IsDefault bool
	}
}

// FromCursor reads what Cursor.models.list() returned, as JSON, because only a
// process that imports the Cursor SDK with the key of the user can call it. A
// model can have several windows there; the one of its default variant counts.
func FromCursor(listed []byte) ([]Model, error) {
	var models []cursorModel
	if err := json.Unmarshal(listed, &models); err != nil {
		return nil, err
	}
	var list []Model
	for _, m := range models {
		one := Model{ID: m.ID, Name: m.DisplayName}
		// Other parameters can have the effort under a name that is not known here.
		if m.Parameters != nil && len(m.Parameters) == 0 {
			one.Efforts = []string{}
		}
		for _, parameter := range m.Parameters {
			if !slices.Contains(cursorEfforts, parameter.ID) {
				continue
			}
			for _, v := range parameter.Values {
				one.Efforts = append(one.Efforts, v.Value)
			}
		}
		for _, param := range m.defaults() {
			switch {
			case param.ID == "context":
				one.ContextWindow = cursorWindow(param.Value)
			case slices.Contains(cursorEfforts, param.ID):
				one.DefaultEffort = param.Value
			}
		}
		list = append(list, one)
	}
	return list, nil
}

func (m cursorModel) defaults() []cursorParam {
	for _, variant := range m.Variants {
		if variant.IsDefault {
			return variant.Params
		}
	}
	return nil
}

// cursorWindow reads a size such as 272k or 1m, or returns 0.
func cursorWindow(size string) int {
	number, unit := strings.TrimRight(size, "km"), 1
	switch size[len(number):] {
	case "k":
		unit = 1000
	case "m":
		unit = 1000000
	}
	n, _ := strconv.Atoi(number)
	return n * unit
}
