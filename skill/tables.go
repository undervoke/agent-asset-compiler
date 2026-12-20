package skill

import (
	"cmp"
	_ "embed"
	"encoding/csv"
	"fmt"
	"strings"
)

//go:embed contracts.tsv
var contractsTable string

//go:embed capabilities.tsv
var capabilitiesTable string

//go:embed bindings.tsv
var bindingsTable string

// mapped are the support levels at which the compiler applies a contract's bindings.
var mapped = map[string]bool{"native": true, "extension": true}

// binding is a row of bindings.tsv for a contract its harness maps; kind is
// the type column.
type binding struct {
	contract, input, kind, key, value string
}

// harness joins the tables for one target.
type harness struct {
	target   string
	supports map[string]bool // contract -> mapped
	bindings []binding       // in table order
}

var harnesses = join()

// join indexes the tables once. A binding applies only where its contract is
// listed and its harness maps it.
func join() map[string]*harness {
	contracts := map[string]bool{}
	for _, r := range rows(contractsTable) {
		contracts[r[0]] = true
	}
	index := map[string]*harness{}
	for _, r := range rows(capabilitiesTable) {
		if index[r[1]] == nil {
			index[r[1]] = &harness{target: r[1], supports: map[string]bool{}}
		}
		index[r[1]].supports[r[0]] = contracts[r[0]] && mapped[r[2]]
	}
	for _, r := range rows(bindingsTable) {
		if h := index[r[1]]; h != nil && h.supports[r[0]] {
			h.bindings = append(h.bindings, binding{r[0], r[2], r[3], r[4], r[5]})
		}
	}
	return index
}

// rows reads a rectangular tab-separated table below its header.
func rows(table string) [][]string {
	reader := csv.NewReader(strings.NewReader(table))
	reader.Comma = '\t'
	records, err := reader.ReadAll()
	if err != nil {
		panic(err)
	}
	return records[1:]
}

// value returns the target's binding of kind for contract.
func (h *harness) value(contract, kind string) (string, bool) {
	for _, b := range h.bindings {
		if b.contract == contract && b.kind == kind {
			return b.value, true
		}
	}
	return "", false
}

// names are the naming rules a rule binding selects.
var names = map[string]func(id, alias string) string{
	"id":               func(id, _ string) string { return id },
	"alias":            func(id, alias string) string { return cmp.Or(alias, id) },
	"hyphenated-alias": func(id, alias string) string { return strings.ReplaceAll(cmp.Or(alias, id), ":", "-") },
}

// name applies the target's naming rule for contract.
func (h *harness) name(contract, id, alias string) (string, error) {
	rule, _ := h.value(contract, "rule")
	// An unknown capability or a misspelled rule leaves no function, and calling
	// it would panic instead of reporting the unmapped contract. Delete when
	// naming rules no longer come from bindings.tsv.
	if names[rule] == nil {
		return "", fmt.Errorf("%s has no binding for %s", h.target, contract)
	}
	return names[rule](id, alias), nil
}
