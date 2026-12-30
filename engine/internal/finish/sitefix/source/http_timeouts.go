package source

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Timeout fixes for HTTP calls and the edit helpers they use.

var limitSource = map[string]string{"signal": "AbortSignal.timeout(10_000)", "timeout": "10_000"}

const (
	// got 12 rejects a bare number; the object form also works in got 11.
	gotTimeout        = "{ request: 10_000 }"
	superagentTimeout = ".timeout(10_000)"
	nodeHttpTimeoutMs = "10_000"
	placeholderNote   = "The 10 s limit is a placeholder; tune it to the slowest response this API should ever take."
	slowWorkNote      = "This request sends a body or targets a long-running endpoint (upload, inference, export), so a " +
		"10 s limit can abort work that normally succeeds. Set the limit from the slowest response this endpoint " +
		"should ever take."
	bodyArgumentIndex = 1
)

var (
	longRunningUrl       = jsre.MustCompile(`upload|predict|infer|export|import|download|backup|transcod|render|stream`, "i")
	errorListenerMethods = jskit.NewSet("on", "once")
)

func replaceNode(source *ast.SourceFile, node *ast.Node, text string) sitefix.Edit {
	return sitefix.Edit{Start: nodeStart(source, node), End: node.End(), NewText: text}
}

func spansLines(text string, from int, to int) bool {
	return from < to && strings.Contains(text[from:to], "\n")
}

// addProperty adds property to an object literal, on its own line when the literal is already multi-line.
func addProperty(source *ast.SourceFile, literal *ast.Node, property string, text string) sitefix.Edit {
	properties := literal.AsObjectLiteralExpression().Properties
	if len(properties.Nodes) == 0 {
		start := nodeStart(source, literal)
		if fixkit.HasCommentBetween(text, start, literal.End()) {
			return sitefix.Edit{Start: start + 1, End: start + 1, NewText: " " + property}
		}
		return sitefix.Edit{Start: start, End: literal.End(), NewText: "{ " + property + " }"}
	}
	last := properties.Nodes[len(properties.Nodes)-1]
	trailingComma := properties.HasTrailingComma()
	commaEnd := properties.End()
	if spansLines(text, nodeStart(source, literal), nodeStart(source, last)) {
		lineText := "\n" + indentationAt(text, nodeStart(source, last)) + property
		if trailingComma {
			return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: lineText + ","}
		}
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: "," + lineText}
	}
	if trailingComma {
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: " " + property + ","}
	}
	return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: ", " + property}
}

// addOptionsArgument appends `{ property }` as a new last argument.
func addOptionsArgument(source *ast.SourceFile, call *ast.Node, property string, text string) sitefix.Edit {
	options := "{ " + property + " }"
	arguments := call.ArgumentList()
	if len(arguments.Nodes) == 0 {
		return sitefix.Edit{Start: arguments.Pos(), End: arguments.Pos(), NewText: options}
	}
	last := arguments.Nodes[len(arguments.Nodes)-1]
	trailingComma := arguments.HasTrailingComma()
	commaEnd := arguments.End()
	if spansLines(text, call.Expression().End(), nodeStart(source, last)) {
		lineText := "\n" + indentationAt(text, nodeStart(source, last)) + options
		if trailingComma {
			return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: lineText + ","}
		}
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: "," + lineText}
	}
	if trailingComma {
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: " " + options + ","}
	}
	return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: ", " + options}
}

func isStatementList(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindBlock, ast.KindSourceFile, ast.KindModuleBlock, ast.KindCaseClause, ast.KindDefaultClause:
		return true
	}
	return false
}

// mayHaveProperty is also true when a spread or computed key may supply one of the names.
func mayHaveProperty(literal *ast.Node, names ...string) bool {
	for _, name := range names {
		if property, unknown := coresyntaxast.EffectiveProperty(literal, name, nil, 0); property != nil || unknown {
			return true
		}
	}
	return false
}

// isUnderSatisfies: adding or changing a property under `satisfies` can fail the type check.
func isUnderSatisfies(node *ast.Node, call *ast.Node) bool {
	for current := node; current != nil; current = tsx.Parent(current) {
		if current == call {
			return false
		}
		if current.Kind == ast.KindSatisfiesExpression {
			return true
		}
	}
	return false
}

var nameDeclarationKinds = map[ast.Kind]bool{
	ast.KindVariableDeclaration: true, ast.KindParameter: true, ast.KindBindingElement: true,
	ast.KindFunctionDeclaration: true, ast.KindFunctionExpression: true, ast.KindClassDeclaration: true,
	ast.KindClassExpression: true, ast.KindEnumDeclaration: true, ast.KindModuleDeclaration: true,
	ast.KindImportClause: true, ast.KindImportSpecifier: true, ast.KindNamespaceImport: true,
	ast.KindImportEqualsDeclaration: true,
}

// declaresGlobalName: a local binding, parameter or import of this name would replace the global the edit relies on.
func declaresGlobalName(source *ast.SourceFile, name string) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if nameDeclarationKinds[node.Kind] {
			if declared := node.Name(); declared != nil && declared.Kind == ast.KindIdentifier && declared.Text() == name {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(source.AsNode())
}

// mayRunLong: uploads, inference, exports and other writes can legitimately take longer than the placeholder limit.
func mayRunLong(source *ast.SourceFile, call *ast.Node, target *model.HttpCallDescription, literal *ast.Node) bool {
	if literal != nil && mayHaveProperty(literal, "body", "data") {
		return true
	}
	arguments := call.Arguments()
	if target.Library == model.HttpLibraryAxios && target.OptionsIndex > bodyArgumentIndex &&
		len(arguments) > bodyArgumentIndex {
		return true
	}
	return len(arguments) > 0 && longRunningUrl.Test(nodeText(source, arguments[0]))
}

func withReview(source *ast.SourceFile, edit sitefix.Edit, call *ast.Node, target *model.HttpCallDescription,
	literal *ast.Node) *sitefix.Result {
	if !mayRunLong(source, call, target, literal) {
		return &sitefix.Result{Edits: []sitefix.Edit{edit}, Note: placeholderNote}
	}
	return &sitefix.Result{Edits: []sitefix.Edit{edit}, Note: slowWorkNote, RequiresReview: true}
}

// hasErrorListener: `name.on('error', …)` or `name.once('error', …)` somewhere in scope.
func hasErrorListener(scope *ast.Node, name string) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindPropertyAccessExpression {
			access := node.Expression()
			arguments := node.Arguments()
			if receiver := access.Expression(); receiver.Kind == ast.KindIdentifier && receiver.Text() == name &&
				errorListenerMethods.Has(propertyName(access)) && len(arguments) > 0 &&
				ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "error" {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

// nodeHttpFix destroys a request held in a const once its socket times out, when an error listener exists.
func nodeHttpFix(source *ast.SourceFile, call *ast.Node, target *model.HttpCallDescription, text string) *sitefix.Result {
	expression := call
	for parent := tsx.Parent(expression); parent != nil && parent.Kind == ast.KindParenthesizedExpression; parent = tsx.Parent(expression) {
		expression = parent
	}
	declaration := tsx.Parent(expression)
	if declaration == nil || declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier {
		return nil
	}
	statement := declaration.Parent.Parent
	if statement == nil || statement.Kind != ast.KindVariableStatement ||
		len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	name := declaration.Name().Text()
	if parent := statement.Parent; parent == nil || !isStatementList(parent) || !hasErrorListener(parent, name) {
		return nil
	}
	indentation := indentationAt(text, nodeStart(source, statement))
	line := name + ".setTimeout(" + nodeHttpTimeoutMs + ", () => " + name + ".destroy(new Error('Request timed out')));"
	return withReview(source, sitefix.Edit{Start: statement.End(), End: statement.End(), NewText: "\n" + indentation + line},
		call, target, nil)
}

// importedBindingInFile returns the import or require an identifier names in its own file, read from syntax.
func importedBindingInFile(identifier *ast.Node) *model.ModuleBinding {
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(identifier).AsNode()) {
		if required := requiredBinding(statement, identifier.Text()); required != nil {
			return required
		}
		if statement.Kind != ast.KindImportDeclaration || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
			continue
		}
		module := securitybindings.ModuleName(statement.ModuleSpecifier().Text())
		clause := statement.ImportClause()
		if clause == nil {
			continue
		}
		if clause.Name() != nil && clause.Name().Text() == identifier.Text() {
			return &model.ModuleBinding{Module: module, Exported: new("default")}
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil {
			continue
		}
		if ast.IsNamespaceImport(bindings) && bindings.Name().Text() == identifier.Text() {
			return &model.ModuleBinding{Module: module, Exported: new("*")}
		}
		if !ast.IsNamedImports(bindings) {
			continue
		}
		for _, element := range bindings.AsNamedImports().Elements.Nodes {
			if element.Name().Text() == identifier.Text() {
				return &model.ModuleBinding{Module: module, Exported: new(element.PropertyNameOrName().Text())}
			}
		}
	}
	return nil
}

// requiredModule is the module of a top-level require('module') initializer.
func requiredModule(initializer *ast.Node) string {
	value := sharedmisc.UnwrapExpression(initializer)
	if value == nil || value.Kind != ast.KindCallExpression {
		return ""
	}
	callee := tsx.Unreparse(value.Expression())
	arguments := tsx.Arguments(value)
	if callee.Kind != ast.KindIdentifier || callee.Text() != "require" || len(arguments) != 1 {
		return ""
	}
	specifier := tsx.Unreparse(arguments[0])
	if !ast.IsStringLiteralLike(specifier) {
		return ""
	}
	return securitybindings.ModuleName(specifier.Text())
}

// requiredBinding: const http = require('http') or const { request } = require('undici').
func requiredBinding(statement *ast.Node, name string) *model.ModuleBinding {
	if statement.Kind != ast.KindVariableStatement {
		return nil
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		module := requiredModule(tsx.Unreparse(declaration.Initializer()))
		if module == "" {
			continue
		}
		if declaration.Name().Kind == ast.KindIdentifier && declaration.Name().Text() == name {
			return &model.ModuleBinding{Module: module, Exported: new("*")}
		}
		if declaration.Name().Kind != ast.KindObjectBindingPattern {
			continue
		}
		for _, element := range declaration.Name().Elements() {
			if element.Name().Kind != ast.KindIdentifier || element.Name().Text() != name {
				continue
			}
			if exported := element.PropertyNameOrName(); exported.Kind == ast.KindIdentifier {
				return &model.ModuleBinding{Module: module, Exported: new(exported.Text())}
			}
			break
		}
	}
	return nil
}

func timeoutFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source, text := input.File.Source, input.File.Text
	call := calleeCall(input.Node)
	if call == nil {
		return nil
	}
	arguments := call.Arguments()
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return nil
		}
	}
	// The checker has already verified the receiver for this finding.
	target := queryloopsrequest.DescribeTimeoutCall(call, importedBindingInFile)
	if target == nil {
		target = queryloopsrequest.DescribeCall(call, func(*ast.Node) bool { return true }, nil)
	}
	if target == nil {
		return nil
	}
	if target.Library == model.HttpLibraryHTTP {
		return nodeHttpFix(source, call, target, text)
	}
	if target.Library == model.HttpLibrarySuperagent {
		return withReview(source, sitefix.Edit{Start: call.End(), End: call.End(), NewText: superagentTimeout}, call,
			target, nil)
	}
	if target.LimitProperty == "signal" && declaresGlobalName(source, "AbortSignal") {
		return nil
	}
	value, known := limitSource[target.LimitProperty]
	if target.Library == model.HttpLibraryGot {
		value, known = gotTimeout, true
	}
	if !known {
		value = "undefined"
	}
	property := target.LimitProperty + ": " + value
	if target.OptionsIndex >= 0 && target.OptionsIndex < len(arguments) {
		literal := sharedmisc.UnwrapExpression(arguments[target.OptionsIndex])
		if literal.Kind != ast.KindObjectLiteralExpression {
			return nil
		}
		existing, unknown := coresyntaxast.EffectiveProperty(literal, target.LimitProperty, nil, 0)
		if unknown {
			return nil
		}
		under := existing
		if under == nil {
			under = literal
		}
		if isUnderSatisfies(under, call) {
			return nil
		}
		if existing == nil {
			return withReview(source, addProperty(source, literal, property, text), call, target, literal)
		}
		if existing.Kind != ast.KindPropertyAssignment {
			return nil
		}
		// A void expression may still run code to compute the ineffective value.
		initializer := existing.Initializer()
		if sharedmisc.UnwrapExpression(initializer).Kind == ast.KindVoidExpression {
			return nil
		}
		return withReview(source, replaceNode(source, initializer, value), call, target, literal)
	}
	if len(arguments) != target.OptionsIndex {
		return nil
	}
	return withReview(source, addOptionsArgument(source, call, property, text), call, target, nil)
}
