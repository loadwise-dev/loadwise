package syntaxops

import (
	"sort"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// indexScopes of lib/editor/diagnostics.ts: the names of the declarations around a position.

type scopesInput struct {
	File      string `json:"file"`
	Text      string `json:"text"`
	Locations []struct {
		Line   int `json:"line"`
		Column int `json:"column"`
	} `json:"locations"`
}

type scopeBoundary struct {
	offset int
	names  []string
}

func namesScope(node *ast.Node) bool {
	return ast.IsFunctionLike(node) || ast.IsClassLike(node) || node.Kind == ast.KindModuleDeclaration ||
		node.Kind == ast.KindVariableDeclaration || node.Kind == ast.KindPropertyAssignment
}

func scopeBoundaries(source *ast.SourceFile, offsets utf16Offsets) []scopeBoundary {
	var boundaries []scopeBoundary
	var visit func(node *ast.Node, names []string)
	visit = func(node *ast.Node, names []string) {
		var name *ast.Node
		if node.Kind != ast.KindSourceFile && namesScope(node) {
			name = node.Name()
		}
		inner := names
		if name != nil {
			start := scanner.GetTokenPosOfNode(node, source, false)
			inner = append(append([]string{}, names...), source.Text()[scanner.GetTokenPosOfNode(name, source, false):name.End()])
			boundaries = append(boundaries, scopeBoundary{offsets.at(start), inner})
		}
		for _, child := range childrenOf(node) {
			visit(child, inner)
		}
		if name != nil {
			boundaries = append(boundaries, scopeBoundary{offsets.at(node.End()), names})
		}
	}
	visit(source.AsNode(), []string{})
	return boundaries
}

func scopes(input scopesInput) (any, error) {
	source := parse(input.File, input.Text)
	offsets := utf16OffsetsOf(input.Text)
	boundaries := scopeBoundaries(source, offsets)
	starts := source.ECMALineMap()
	result := make([][]string, len(input.Locations))
	for index, location := range input.Locations {
		result[index] = []string{}
		if location.Line < 1 || location.Line > len(starts) {
			continue
		}
		offset := tsx.UTF16Offset(input.Text, int(starts[location.Line-1])) + location.Column - 1
		if after := sort.Search(len(boundaries), func(at int) bool { return boundaries[at].offset > offset }); after > 0 {
			result[index] = boundaries[after-1].names
		}
	}
	return map[string]any{"scopes": result}, nil
}
