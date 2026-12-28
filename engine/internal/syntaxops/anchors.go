package syntaxops

import "github.com/loadwise-dev/loadwise/engine/internal/checkrun"

type anchorsInput struct {
	Locations   []checkrun.Location `json:"locations"`
	Texts       map[string]string   `json:"texts"`
	Independent bool                `json:"independent"`
}

func anchors(input anchorsInput) (any, error) {
	found := checkrun.Anchors(input.Locations, input.Texts, input.Independent)
	sendStatementLinesOnce(input, found)
	return map[string]any{"anchors": found}, nil
}

// sendStatementLinesOnce keeps a line's normalized tokens on its first location only, and on none of a verdict's: a
// minified line holds hundreds of findings and megabytes of tokens, and repeating them outgrows a JavaScript string.
func sendStatementLinesOnce(input anchorsInput, found []checkrun.Anchor) {
	type line struct {
		file   string
		number int
	}
	sent := map[line]bool{}
	for index, location := range input.Locations {
		key := line{location.File, location.Line}
		if input.Independent || sent[key] {
			found[index].StatementLine = nil
		}
		sent[key] = true
	}
}
