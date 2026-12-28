package coreautofocus

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Obsidian's setTooltip writes the element's aria-label. Its setIcon draws an icon and names nothing.
var hostTooltip = importedComponent{"obsidian", "setTooltip"}

type hostNamesKey struct{}

// hostNames are the functions of this document that give an element its name, by their local name: the host's helper,
// and functions of a neighbouring module that hand their parameters on to it.
func hostNames(context *RuleContext, code *componentCode) map[string]rendererArguments {
	return context.Document.Memo(hostNamesKey{}, func() any {
		names := map[string]rendererArguments{}
		for local, imported := range code.imports {
			if imported == hostTooltip {
				names[local] = rendererArguments{node: 0, text: 1}
			} else if strings.HasPrefix(imported.module, ".") {
				if places, found := helperNames(context, imported); found {
					names[local] = places
				}
			}
		}
		return names
	}).(map[string]rendererArguments)
}

var helperEndings = []string{".ts", ".tsx", "/index.ts", ".js"}

func helperNames(context *RuleContext, imported importedComponent) (places rendererArguments, found bool) {
	if context.FileSystem == nil {
		return places, false
	}
	// The document of a script component is named relative to the scanned folder.
	file := system.AbsolutePath(context.FileSystem, context.Document.File)
	if !tspath.IsRootedDiskPath(file) {
		return places, false
	}
	stem := tspath.NormalizePath(tspath.CombinePaths(tspath.GetDirectoryPath(file), imported.module))
	for _, ending := range helperEndings {
		source, err := system.ReadBoundedSource(context.FileSystem, stem+ending, "Name helper")
		if err != nil {
			continue
		}
		if !strings.Contains(source, "setTooltip") {
			return places, false
		}
		return handedToTooltip(parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: stem + ending}, source, core.GetScriptKindFromFileName(stem+ending)), imported.name)
	}
	return places, false
}

// handedToTooltip finds `name(element, ..., text) { setTooltip(element, text) }` in a module that takes setTooltip
// from the host.
func handedToTooltip(file *ast.SourceFile, name string) (places rendererArguments, found bool) {
	helper := &componentCode{variables: map[string][]*ast.Node{}, members: map[string][]*ast.Node{}, assigned: map[string][]*ast.Node{}, imports: map[string]importedComponent{}}
	tsx.ForEachDescendant(file.AsNode(), helper.declare)
	if helper.imports["setTooltip"] != hostTooltip || len(helper.variables[name]) != 1 {
		return places, false
	}
	function := helper.variables[name][0]
	if ast.IsVariableDeclaration(function) {
		function = bareExpression(function.Initializer())
	}
	if function == nil || !ast.IsFunctionLike(function) {
		return places, false
	}
	parameters := map[string]int{}
	for index, parameter := range function.Parameters() {
		parameters[declaredIdentifier(parameter)] = index
	}
	tsx.ForEachDescendant(function, func(node *ast.Node) {
		if !isCallOfIdentifier(node, "setTooltip") || len(tsx.Arguments(node)) < 2 {
			return
		}
		element, text := tsx.Arguments(node)[0], tsx.Arguments(node)[1]
		// A call inside a listener of the helper names nothing until the event.
		if !ast.IsIdentifier(element) || !ast.IsIdentifier(text) || scopeOf(node) != function {
			return
		}
		elementPlace, takesElement := parameters[element.Text()]
		textPlace, takesText := parameters[text.Text()]
		if takesElement && takesText {
			places, found = rendererArguments{node: elementPlace, text: textPlace}, true
		}
	})
	return places, found
}

func isCallOfIdentifier(node *ast.Node, name string) bool {
	return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == name
}

// hostWrite reads a call of one of the host name functions.
func hostWrite(node *ast.Node, names map[string]rendererArguments) (refWrite, bool) {
	if !ast.IsCallExpression(node) || !ast.IsIdentifier(node.Expression()) {
		return refWrite{}, false
	}
	places, known := names[node.Expression().Text()]
	arguments := tsx.Arguments(node)
	if !known || len(arguments) <= max(places.text, places.node) {
		return refWrite{}, false
	}
	return refWrite{node, arguments[places.node], arguments[places.text]}, true
}

// hasHostNamedCallback is true for `ref={(element) => { setTooltip(element, label) }}`, which runs as the button mounts.
func hasHostNamedCallback(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if len(element.Children) > 0 || !isScriptFile(document.File) || !strings.Contains(document.Text, "setTooltip") {
		return false
	}
	code := codeOf(context)
	names := hostNames(context, code)
	file := componentFile(context)
	if len(names) == 0 || file == nil {
		return false
	}
	start := len(document.Text) - len(template.TextFrom(document, element.Line, element.Column))
	named := false
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if (ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node)) && tsx.Start(file, node) == start {
			tsx.ForEachDescendant(node, func(attribute *ast.Node) {
				named = named || ast.IsJsxAttribute(attribute) && attribute.Name().Text() == "ref" && callbackNames(attribute, names)
			})
		}
	})
	return named
}

func callbackNames(attribute *ast.Node, names map[string]rendererArguments) bool {
	value := attribute.Initializer()
	if value == nil || !ast.IsJsxExpression(value) || value.Expression() == nil {
		return false
	}
	callback := bareExpression(value.Expression())
	if !ast.IsArrowFunction(callback) || len(callback.Parameters()) != 1 || !ast.IsBlock(callback.Body()) {
		return false
	}
	node := declaredIdentifier(callback.Parameters()[0])
	for _, statement := range callback.Body().Statements() {
		if !ast.IsExpressionStatement(statement) {
			if mayReturnEarly(statement, node) {
				return false
			}
			continue
		}
		write, writes := hostWrite(bareExpression(statement.Expression()), names)
		if writes && isNamed(write.target, node) && !mayBeBlank(write.text) {
			return true
		}
	}
	return false
}

// mayReturnEarly allows only the return for a missing element, as in `if (!element) return`.
func mayReturnEarly(statement *ast.Node, node string) bool {
	return leavesFunction(statement) && !(&refFills{}).returnsWithoutNode(statement, node)
}
