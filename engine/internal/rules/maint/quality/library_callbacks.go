package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	rendererReason      = "Handsontable calls a cell renderer with this fixed list of arguments, so their number and order are not this function's to change."
	errorListenerReason = "ANTLR calls this method of an error listener with a fixed list of arguments, so their number and order are not this method's to change."
)

var (
	// The names Handsontable's documentation gives the arguments of a renderer, one set for each position.
	rendererParameters = []*jskit.Set[string]{
		jskit.NewSet("instance", "hotInstance", "hot"), jskit.NewSet("td", "TD"), jskit.NewSet("row"),
		jskit.NewSet("col", "column"), jskit.NewSet("prop"), jskit.NewSet("value"), jskit.NewSet("cellProperties"),
	}
	errorListenerMethods = jskit.NewSet("syntaxError", "reportAmbiguity", "reportAttemptingFullContext", "reportContextSensitivity")
	antlrPackages        = []string{"antlr4", "antlr4ts", "antlr4ng"}
)

// libraryCallbackContext is for a function that a widely used library calls with a list of its own.
func libraryCallbackContext(source *ast.SourceFile, node *ast.Node) string {
	switch {
	case isHandsontableRenderer(source, node):
		return rendererReason
	case isAntlrListenerMethod(source, node):
		return errorListenerReason
	}
	return ""
}

func isHandsontableRenderer(source *ast.SourceFile, node *ast.Node) bool {
	parameters := tsx.Parameters(node)
	if len(parameters) != len(rendererParameters) {
		return false
	}
	for index, parameter := range parameters {
		if !ast.IsIdentifier(parameter.Name()) || !rendererParameters[index].Has(parameter.Name().Text()) {
			return false
		}
	}
	return strings.Contains(source.Text(), "Handsontable")
}

// isAntlrListenerMethod is for `class X extends antlr4.error.ErrorListener { syntaxError(...) {} }`.
func isAntlrListenerMethod(source *ast.SourceFile, node *ast.Node) bool {
	if !ast.IsMethodDeclaration(node) || !ast.IsClassLike(tsx.Parent(node)) || !ast.IsIdentifier(node.Name()) ||
		!errorListenerMethods.Has(node.Name().Text()) || !importsAntlr(source) {
		return false
	}
	heritage := tsx.Parent(node).ClassLikeData().HeritageClauses
	return heritage != nil && slices.ContainsFunc(heritage.Nodes, func(clause *ast.Node) bool {
		return strings.Contains(tsx.Text(source, clause), "ErrorListener")
	})
}

func importsAntlr(source *ast.SourceFile) bool {
	text := source.Text()
	return slices.ContainsFunc(antlrPackages, func(name string) bool {
		return strings.Contains(text, "'"+name+"'") || strings.Contains(text, `"`+name+`"`)
	})
}

// references are the places that name something, without the given one and without properties of the same name.
func references(source *ast.SourceFile, name *ast.Node) []*ast.Node {
	var found []*ast.Node
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if node == name || !ast.IsIdentifier(node) || node.Text() != name.Text() {
			return
		}
		parent := tsx.Parent(node)
		if ast.IsPropertyAccessExpression(parent) && parent.Name() == node {
			return
		}
		found = append(found, node)
	})
	return found
}

// isLastArgumentSomewhere reads only the text, so that a file with many long lists is not walked for each of them.
func isLastArgumentSomewhere(text, name string) bool {
	for {
		_, rest, found := strings.Cut(text, name)
		if !found {
			return false
		}
		before := strings.TrimRight(text[:len(text)-len(rest)-len(name)], " \t\r\n")
		after := strings.TrimLeft(rest, " \t\r\n,")
		if strings.HasSuffix(before, ",") && strings.HasPrefix(after, ")") {
			return true
		}
		text = rest
	}
}

// registeredByName is for `contents.addListener('did-fail-load', handleFailure)` with a function declared in this file.
// When the file declares the name twice, the listener can be the other one.
func registeredByName(source *ast.SourceFile, node *ast.Node, events *jskit.Set[string]) bool {
	name := boundName(node)
	if name == nil || !isLastArgumentSomewhere(source.Text(), name.Text()) {
		return false
	}
	uses := references(source, name)
	return !slices.ContainsFunc(uses, declaresItsParent) && slices.ContainsFunc(uses, func(use *ast.Node) bool {
		return registersListener(tsx.Parent(use), use, events)
	})
}

func declaresItsParent(name *ast.Node) bool {
	parent := tsx.Parent(name)
	return bindsValue(parent) && parent.Name() == name
}
