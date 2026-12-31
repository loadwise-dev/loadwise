package syntaxops

import "github.com/loadwise-dev/loadwise/engine/internal/finish"

// The names of the declarations around a position, as editor diagnostics index them.

type scopesInput struct {
	File      string `json:"file"`
	Text      string `json:"text"`
	Locations []struct {
		Line   int `json:"line"`
		Column int `json:"column"`
	} `json:"locations"`
}

func scopes(input scopesInput) (any, error) {
	at := finish.ScriptScopes(parse(input.File, input.Text))
	result := make([][]string, len(input.Locations))
	for index, location := range input.Locations {
		result[index] = at(location.Line, location.Column)
	}
	return map[string]any{"scopes": result}, nil
}
