package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// idTable is what the scripts of a page keep under one property: its literal values and the literals that hold them.
type idTable struct {
	values []string
	tables []*ast.Node
}

type idTablesKey struct{}

// tableHolds is true when one table alone uses the property and one of its entries has the id. With a second table
// nobody can tell which of them a lookup such as `getElementById(entry.inputId)` goes through.
func tableHolds(context *RuleContext, property, id string) bool {
	known := context.Document.Memo(idTablesKey{}, func() any { return map[string]*idTable{} }).(map[string]*idTable)
	table := known[property]
	if table == nil {
		table = &idTable{}
		for _, source := range writerSources(context) {
			if !strings.Contains(source.text, property) {
				continue
			}
			if reading := source.read(context.FileSystem); reading != nil {
				table.add(source.script.root, property)
			}
		}
		known[property] = table
	}
	return len(table.tables) == 1 && slices.Contains(table.values, id)
}

func (table *idTable) add(root *ast.Node, property string) {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsPropertyAssignment(node) && isNamed(node.Name(), property) {
			if value := literalText(node.AsPropertyAssignment().Initializer); value != "" {
				table.values = append(table.values, value)
				if outer := outermostLiteral(node); !slices.Contains(table.tables, outer) {
					table.tables = append(table.tables, outer)
				}
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(root)
}

func isNamed(name *ast.Node, text string) bool {
	return (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) && name.Text() == text
}

func outermostLiteral(node *ast.Node) *ast.Node {
	outer := node
	for ; node != nil; node = node.Parent {
		switch {
		case ast.IsObjectLiteralExpression(node) || ast.IsArrayLiteralExpression(node):
			outer = node
		case ast.IsPropertyAssignment(node), ast.IsParenthesizedExpression(node), node.Kind == ast.KindAsExpression,
			node.Kind == ast.KindSatisfiesExpression:
		default:
			return outer
		}
	}
	return outer
}
