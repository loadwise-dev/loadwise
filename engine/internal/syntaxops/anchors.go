package syntaxops

import "github.com/loadwise-dev/loadwise/engine/internal/checkrun"

type anchorsInput struct {
	Locations   []checkrun.Location `json:"locations"`
	Texts       map[string]string   `json:"texts"`
	Independent bool                `json:"independent"`
}

func anchors(input anchorsInput) (any, error) {
	return map[string]any{"anchors": checkrun.Anchors(input.Locations, input.Texts, input.Independent)}, nil
}
