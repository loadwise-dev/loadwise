package frontendseo

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const nuxtFetchWaterfallRuleID = "nuxt-fetch-waterfall"

// The awaited expression of const x = await …, const { data } = await … or await …;
func awaitedExpression(statement *ast.Node) *ast.Node {
	var expression *ast.Node
	if ast.IsExpressionStatement(statement) {
		expression = statement.Expression()
	} else if ast.IsVariableStatement(statement) {
		if declarations := variableDeclarations(statement); len(declarations) == 1 {
			expression = declarations[0].Initializer()
		}
	}
	awaited := sharedmisc.UnwrapExpression(expression)
	if awaited != nil && ast.IsAwaitExpression(awaited) {
		return sharedmisc.UnwrapExpression(awaited.Expression())
	}
	return nil
}

func keepsBlockingDefault(property *ast.Node) bool {
	if ast.IsSpreadAssignment(property) || property.Name() == nil {
		return false
	}
	name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
	if !ok {
		return false
	}
	var defaultKind ast.Kind
	switch name {
	case "lazy":
		defaultKind = ast.KindFalseKeyword
	case "server", "immediate":
		defaultKind = ast.KindTrueKeyword
	default:
		return true
	}
	return ast.IsPropertyAssignment(property) && sharedmisc.UnwrapExpression(property.Initializer()).Kind == defaultKind
}

// Every options object uses the defaults for the keys that determine request timing.
func blocksOnServer(call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		value := sharedmisc.UnwrapExpression(argument)
		if !ast.IsObjectLiteralExpression(value) {
			continue
		}
		for _, property := range value.Properties() {
			if !keepsBlockingDefault(property) {
				return false
			}
		}
	}
	return true
}

// useAsyncData can wrap writes or an arbitrary side effect. Only a directly
// returned GET is suitable for the concurrency advice.
func asyncDataReads(call *ast.Node, typeChecker *checker.Checker) bool {
	var handler *ast.Node
	args := tsx.Arguments(call)
	for _, argument := range args[:min(2, len(args))] {
		value := sharedmisc.UnwrapExpression(argument)
		if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
			handler = value
			break
		}
	}
	if handler == nil {
		return false
	}
	result := handler.Body()
	if ast.IsBlock(result) {
		statements := tsx.Statements(result)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return false
		}
		result = statements[0].Expression()
	}
	result = sharedmisc.UnwrapExpression(result)
	if result != nil && ast.IsAwaitExpression(result) {
		result = sharedmisc.UnwrapExpression(result.Expression())
	}
	if result == nil || !ast.IsCallExpression(result) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(result.Expression())
	return (coresyntaxast.IsUnshadowedGlobal(callee, "fetch", typeChecker) || isNuxtGlobal(callee, typeChecker, "$fetch")) && evidencefrontendseo.IsGetRequest(tsx.Arguments(result), typeChecker)
}

func dataCall(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if expression == nil || !ast.IsCallExpression(expression) {
		return nil
	}
	args := tsx.Arguments(expression)
	callee := tsx.Unreparse(expression.Expression())
	switch {
	case isNuxtGlobal(callee, typeChecker, "useFetch"):
		if !evidencefrontendseo.IsGetRequest(args, typeChecker) {
			return nil
		}
	case isNuxtGlobal(callee, typeChecker, "useAsyncData"):
		if !asyncDataReads(expression, typeChecker) {
			return nil
		}
	default:
		return nil
	}
	// Options built elsewhere may set lazy or server.
	for _, argument := range args[min(1, len(args)):] {
		value := sharedmisc.UnwrapExpression(argument)
		if !ast.IsObjectLiteralExpression(value) && !ast.IsArrowFunction(value) && !ast.IsFunctionExpression(value) {
			return nil
		}
	}
	if !blocksOnServer(expression) {
		return nil
	}
	return expression
}

// Follow locals derived from a response, including in URL factories. A constant
// locale or query value declared between requests leaves them independent.
func readsEarlierResponse(call, previous *ast.Node, typeChecker *checker.Checker) bool {
	file := ast.GetSourceFileOfNode(call)
	visited := map[*ast.Node]bool{}
	var derives func(*ast.Node) bool
	derives = func(node *ast.Node) bool {
		if visited[node] {
			return false
		}
		visited[node] = true
		if !ast.IsIdentifier(node) {
			return tsx.ForEachChildUntil(node, derives)
		}
		symbol := sharedmisc.SymbolOf(node, typeChecker)
		if symbol == nil {
			return false
		}
		for _, declaration := range symbol.Declarations {
			if ast.GetSourceFileOfNode(declaration) != file {
				continue
			}
			if declaration.Pos() >= previous.Pos() && declaration.End() <= previous.End() {
				return true
			}
			// URL factories can be hoisted or recursive. The visited set breaks cycles.
			if ast.IsFunctionDeclaration(declaration) && derives(declaration) {
				return true
			}
			for ast.IsBindingElement(declaration) {
				declaration = tsx.Parent(tsx.Parent(declaration))
			}
			// A factory can close over a value initialized after its own body
			// was declared but before the second request executes.
			if ast.IsVariableDeclaration(declaration) && declaration.End() <= call.Pos() {
				if initializer := declaration.Initializer(); initializer != nil && derives(initializer) {
					return true
				}
			}
		}
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if derives(tsx.Unreparse(argument)) {
			return true
		}
	}
	return false
}

var clientOnlyComponent = jsre.MustCompile(`(?:^|[\\/])components[\\/].*\.client\.vue$`, "i")

// Only setup code runs per render. Compare the original component and the
// virtual script in UTF-16 units since their byte offsets can differ.
func setupRanges(fileSystem vfs.FS, component string) [][2]int {
	outcome := readTextOutcome(fileSystem, component)
	if outcome.status != "ok" {
		return nil
	}
	var ranges [][2]int
	lastByte, lastUnit := 0, 0
	visitRawBlocks(outcome.text, func(start, bodyStart, bodyEnd, _ int, script bool) {
		if !script {
			return
		}
		// Only parse the opening tag. A large template can dwarf its scripts.
		opening := template.TemplateDocument(component, outcome.text[start:bodyStart], template.DialectHTML, nil)
		if len(opening.Roots) == 0 {
			return
		}
		attribute := template.AttributeNamed(opening.Roots[0], "setup")
		if attribute == nil || attribute.Value.Kind != template.MarkupValueStatic {
			return
		}
		first := lastUnit + tsx.UTF16Len(outcome.text[lastByte:bodyStart])
		lastByte, lastUnit = bodyEnd, first+tsx.UTF16Len(outcome.text[bodyStart:bodyEnd])
		ranges = append(ranges, [2]int{first, lastUnit})
	})
	return ranges
}

// A direct import bypasses Nuxt's client-only wrapper. Exclude only an
// unimported .client.vue component under the components directory.
func autoImportedClientOnly(component string, program *compiler.Program) bool {
	if !clientOnlyComponent.Test(component) {
		return false
	}
	name := tspath.GetBaseFileName(system.NormalizeSlashes(component))
	for _, source := range program.GetSourceFiles() {
		if !strings.Contains(source.Text(), name) {
			continue
		}
		if original, _ := sharedmisc.ComponentOfScript(source.FileName()); original != component {
			return false
		}
	}
	return true
}

// A declaration's initializer can write a variable the next request reads.
func writesInInitializer(statement *ast.Node) bool {
	if !ast.IsVariableStatement(statement) {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		var operator ast.Kind
		switch node.Kind {
		case ast.KindBinaryExpression:
			if ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
				return true
			}
		case ast.KindPrefixUnaryExpression:
			operator = node.AsPrefixUnaryExpression().Operator
		case ast.KindPostfixUnaryExpression:
			operator = node.AsPostfixUnaryExpression().Operator
		}
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken || tsx.ForEachChildUntil(node, visit)
	}
	for _, declaration := range variableDeclarations(statement) {
		if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil && visit(initializer) {
			return true
		}
	}
	return false
}

func hasAwaitedPair(sourceFile *ast.SourceFile) bool {
	found := false
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if call := awaitedExpression(statement); call != nil && ast.IsCallExpression(call) {
			if found {
				return true
			}
			found = true
		}
	}
	return false
}

func CheckNuxtFetchWaterfall(sourceFile *ast.SourceFile, context *rule.Context) {
	component := scriptComponent(context.FS(), sourceFile, ".vue")
	if component == nil || !hasAwaitedPair(sourceFile) || !packageDependsOn(context.FS(), component.component, "nuxt") {
		return
	}
	if autoImportedClientOnly(component.component, context.Program.TS) {
		return
	}
	setup := setupRanges(context.FS(), component.component)
	if len(setup) == 0 {
		return
	}
	page := nuxtPage(context, sourceFile)
	var root string
	var segments []string
	if page != nil {
		root, segments = page.root, page.segments
	} else {
		root, _ = packageRootOf(context.FS(), component.component)
	}
	if root != "" && nuxtSsrDisabled(context, root, segments) {
		return
	}
	var previous *ast.Node
	// Statements and setup spans are ordered, so each byte is counted at most once.
	lastByte, position := 0, 0
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		start := tsx.Start(sourceFile, statement)
		position += tsx.UTF16Len(sourceFile.Text()[lastByte:start])
		lastByte = start
		for len(setup) != 0 && position >= setup[0][1] {
			setup = setup[1:]
			previous = nil
		}
		if len(setup) == 0 {
			break
		}
		if position < setup[0][0] {
			continue
		}
		awaited := awaitedExpression(statement)
		if awaited == nil {
			// Declarations are covered by the dependency check unless an initializer writes
			// what the next request reads. Any other statement may write it too.
			if previous != nil && (!ast.IsVariableStatement(statement) || writesInInitializer(statement)) {
				previous = nil
			}
			continue
		}
		call := dataCall(awaited, context.Checker)
		if call != nil && previous != nil && !readsEarlierResponse(call, previous, context.Checker) {
			context.Report(call, nuxtFetchWaterfallRuleID,
				"This component waits for one `useFetch`/`useAsyncData` before starting another that does not depend on it, so server rendering pays both round trips in a row. If both operations are independent reads, start them concurrently with `Promise.all([useFetch(urlA), useFetch(urlB)])` (or `useRequestFetch()` inside `useAsyncData`) so SSR still forwards request headers.",
				"Keep writes sequential when ordering matters. Check abort and error-handling requirements before starting reads concurrently.", nil)
		}
		// Any other awaited step in between may be what the next request needs.
		if call != nil {
			previous = statement
		} else {
			previous = nil
		}
	}
}
