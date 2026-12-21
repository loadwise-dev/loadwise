package polyglot

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The limits of lib/maintainability/polyglot-duplicates.ts.
const (
	minimumCharacters = 80
	maximumCharacters = 4096
	minimumLineSpan   = 4
)

// duplicateLanguages are the languages with a duplicate-body grammar.
var duplicateLanguages = map[string]bool{"Python": true, "Go": true, "Java": true, "C#": true, "Rust": true}

type location struct {
	file         string
	line, column int
}

// duplicateIndex is createDuplicateIndex of polyglot-duplicates.ts: identical function bodies across files.
type duplicateIndex struct {
	groups map[string][]location
	order  []string
}

func newDuplicateIndex() *duplicateIndex {
	return &duplicateIndex{groups: map[string][]location{}}
}

func (index *duplicateIndex) add(language string, file string, parsed *match) {
	body := parsed.Text
	start, end := parsed.Range.Start, parsed.Range.End
	length := jskit.Length(body)
	if !duplicateLanguages[language] || body == "" || end.Line-start.Line < minimumLineSpan ||
		length < minimumCharacters || length > maximumCharacters*2 {
		return
	}
	// The Python block begins at the first statement token; its initial indentation is outside the match.
	prefix := language
	if language == "Python" {
		prefix = language + ":" + strconv.Itoa(start.Column)
	}
	key := prefix + "\x00" + body
	if _, found := index.groups[key]; !found {
		index.order = append(index.order, key)
	}
	index.groups[key] = append(index.groups[key], location{file: file, line: start.Line + 1, column: start.Column + 1})
}

func compareLocations(first, second location) int {
	if order := jskit.CompareStrings(first.file, second.file); order != 0 {
		return order
	}
	if first.line != second.line {
		return first.line - second.line
	}
	return first.column - second.column
}

func (index *duplicateIndex) results() []finding {
	var results []finding
	var firsts []location
	for _, key := range index.order {
		locations := index.groups[key]
		if len(locations) < 2 {
			continue
		}
		sorted := append([]location{}, locations...)
		jskit.SortStable(sorted, compareLocations)
		first := sorted[0]
		others := make([]related, 0, len(sorted)-1)
		for _, other := range sorted[1:] {
			others = append(others, related{File: other.file, Line: other.line, Column: other.column})
		}
		results = append(results, finding{File: first.file, Line: first.line, Column: first.column,
			RuleID: "duplicate-implementation",
			Message: "These " + strconv.Itoa(len(locations)) + " functions have identical body text. If they implement " +
				"the same contract, extract one shared function, call it from each listed location, and test it once. " +
				"Changes to one copy will otherwise miss the others. Compare input, error and boundary behavior first, " +
				"since similar-looking copies can differ on purpose.",
			Related: others})
		firsts = append(firsts, first)
	}
	order := make([]int, len(results))
	for position := range order {
		order[position] = position
	}
	jskit.SortStable(order, func(left, right int) int { return compareLocations(firsts[left], firsts[right]) })
	sorted := make([]finding, len(results))
	for position, original := range order {
		sorted[position] = results[original]
	}
	return sorted
}
