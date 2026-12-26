package frontendfrontend

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var angularBrowser = []string{"@angular/platform-browser"}
var zonelessProviders = jskit.NewSet("provideZonelessChangeDetection", "provideExperimentalZonelessChangeDetection")
var zonelessByProgram = rule.NewKey[*jskit.Map[string, bool]]("frontendfrontend.zonelessByProgram")

var scriptFile = jsre.MustCompile(`\.[cm]?jsx?$`, "i")
var nodeModulesSegment = jsre.MustCompile(`[\\/]node_modules[\\/]`, "i")

// literalValue returns nil where the TS returns undefined.
func literalValue(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if expression == nil {
		return nil
	}
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
		return perfanalysis.InitializerOf(value, typeChecker)
	}
	return value
}

func hasZonelessProvider(config *ast.Node, typeChecker *checker.Checker) bool {
	if config == nil || !ast.IsObjectLiteralExpression(config) || slices.ContainsFunc(config.Properties(), ast.IsSpreadAssignment) {
		return false
	}
	providersIndex := slices.IndexFunc(config.Properties(), func(property *ast.Node) bool {
		name, hasName := perfanalysis.PropertyName(property)
		return hasName && name == "providers"
	})
	if providersIndex == -1 || !ast.IsPropertyAssignment(config.Properties()[providersIndex]) {
		return false
	}
	providers := config.Properties()[providersIndex]
	values := literalValue(providers.Initializer(), typeChecker)
	if values == nil || !ast.IsArrayLiteralExpression(values) || slices.ContainsFunc(values.Elements(), ast.IsSpreadElement) {
		return false
	}
	hasZonelessName := false
	hasZoneChangeDetection := false
	for _, provider := range values.Elements() {
		if !ast.IsCallExpression(provider) {
			continue
		}
		name, hasName := collections.ImportedName(provider.Expression(), typeChecker, collections.ANGULAR_MODULES)
		if !hasName {
			continue
		}
		if name != "" && zonelessProviders.Has(name) {
			hasZonelessName = true
		}
		if name == "provideZoneChangeDetection" {
			hasZoneChangeDetection = true
		}
	}
	return hasZonelessName && !hasZoneChangeDetection
}

// moduleSource returns nil where the TS returns undefined.
func moduleSource(literal *ast.Node, typeChecker *checker.Checker) *ast.SourceFile {
	if literal == nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(literal)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsSourceFile(declaration) && !declaration.AsSourceFile().IsDeclarationFile {
			return declaration.AsSourceFile()
		}
	}
	return nil
}

func isRuntimeExport(literal *ast.Node, typeChecker *checker.Checker) bool {
	statement := tsx.Parent(literal)
	if !ast.IsExportDeclaration(statement) || statement.AsExportDeclaration().ExportClause == nil || !ast.IsNamedExports(statement.AsExportDeclaration().ExportClause) {
		return true
	}
	return slices.ContainsFunc(statement.AsExportDeclaration().ExportClause.Elements(), func(element *ast.Node) bool {
		if element.IsTypeOnly() {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(element.PropertyNameOrName())
		if symbol == nil {
			return true
		}
		value := symbol
		if symbol.Flags&ast.SymbolFlagsAlias != 0 {
			value = typeChecker.GetAliasedSymbol(symbol)
		}
		return len(value.Declarations) == 0 || value.Flags&ast.SymbolFlagsValue != 0
	})
}

// The TS walks bundled nodes when the active compiler is not the bundled one (originalModuleLiterals and
// architectureInput map between the two trees). typescript-go has one tree, so the compiler-owned nodes feed the
// architecture analysis directly, as they do in the TS when the active compiler is the bundled one.

func runtimeDependencies(context *rule.Context) func(source *ast.SourceFile) []*ast.SourceFile {
	options := context.Program.Options
	typeChecker := context.Checker
	cached := map[*ast.SourceFile][]*ast.SourceFile{}
	constEnums := map[*ast.SourceFile][]string{}
	return func(source *ast.SourceFile) []*ast.SourceFile {
		if existing, known := cached[source]; known {
			return existing
		}
		targets := map[string]*ast.SourceFile{}
		preserve := options.VerbatimModuleSyntax == core.TSTrue || scriptFile.Test(source.FileName())
		edges := architecture.CollectEdges(
			source,
			source.FileName(),
			func(_ string, _ string, literal *ast.Node, _ func(location model.UnscannedLocation)) (string, bool) {
				if literal == nil {
					return "", false
				}
				if !preserve && !isRuntimeExport(literal, typeChecker) {
					return "", false
				}
				target := moduleSource(literal, typeChecker)
				if target == nil {
					return "", false
				}
				targets[target.FileName()] = target
				return target.FileName(), true
			},
			options,
		)
		dependencies := []*ast.SourceFile{}
		for _, edge := range edges {
			target := targets[edge.To]
			if target == nil {
				continue
			}
			if len(edge.ConstEnumNames) > 0 {
				enums, known := constEnums[target]
				if !known {
					enums = architecture.ExportedConstEnums(target)
				}
				constEnums[target] = enums
				if !slices.ContainsFunc(edge.ConstEnumNames, func(name string) bool { return !slices.Contains(enums, name) }) {
					continue
				}
			}
			dependencies = append(dependencies, target)
		}
		cached[source] = dependencies
		return dependencies
	}
}

// directFactory returns the ArrowFunction, FunctionExpression or FunctionDeclaration the call invokes, or nil where
// the TS returns undefined.
func directFactory(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsArrowFunction(callee) || ast.IsFunctionExpression(callee) {
		return callee
	}
	if !ast.IsIdentifier(callee) && !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	symbol := perfanalysis.ResolvedSymbol(callee, typeChecker)
	if symbol != nil && symbol.ValueDeclaration != nil && ast.IsFunctionDeclaration(symbol.ValueDeclaration) {
		return symbol.ValueDeclaration
	}
	value := literalValue(callee, typeChecker)
	if value != nil && (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)) {
		return value
	}
	return nil
}

func walkInvokedCalls(source *ast.SourceFile, typeChecker *checker.Checker, visit func(call *ast.Node)) {
	visited := map[*ast.Node]bool{}
	pending := []*ast.Node{source.AsNode()}
	for len(pending) > 0 {
		root := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if root == nil || visited[root] {
			continue
		}
		visited[root] = true
		collections.WalkSkippingFunctions(root, func(node *ast.Node) {
			if !ast.IsCallExpression(node) {
				return
			}
			visit(node)
			factory := directFactory(node, typeChecker)
			if factory == nil || factory.Body() == nil {
				return
			}
			body := ast.SkipOuterExpressions(factory.Body(), ast.OEKAll)
			if ast.GetSourceFileOfNode(body) == source && !ast.IsFunctionLike(body) {
				pending = append(pending, body)
			}
		})
	}
}

// returnedDefault returns nil where the TS returns undefined.
func returnedDefault(call *ast.Node, factory *ast.Node, value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(value) || slices.ContainsFunc(tsx.Arguments(call), ast.IsSpreadElement) {
		return nil
	}
	binding := perfanalysis.ResolvedSymbol(value, typeChecker)
	parameters := tsx.Parameters(factory)
	if len(tsx.Arguments(call)) < len(parameters) {
		parameters = parameters[len(tsx.Arguments(call)):]
	} else {
		parameters = nil
	}
	var bindingDeclaration *ast.Node
	if binding != nil {
		bindingDeclaration = binding.ValueDeclaration
	}
	parameterIndex := slices.IndexFunc(parameters, func(candidate *ast.Node) bool { return candidate == bindingDeclaration })
	if parameterIndex == -1 {
		return nil
	}
	initializer := tsx.Unreparse(parameters[parameterIndex].Initializer())
	if initializer != nil && !collections.MayChange(binding, factory, typeChecker) {
		return initializer
	}
	return nil
}

func plainRoute(argument *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(argument) {
		return false
	}
	return !slices.ContainsFunc(argument.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return true
		}
		value := ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
		return !(ast.IsIdentifier(value) || ast.IsStringLiteralLike(value) || ast.IsArrowFunction(value))
	})
}

// appendedRoutes returns ok=false where the TS returns undefined.
func appendedRoutes(statement *ast.Node, array *ast.Node, typeChecker *checker.Checker) (routes []*ast.Node, ok bool) {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
		return nil, false
	}
	call := statement.Expression()
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "push" || !ast.IsIdentifier(tsx.Unreparse(callee.Expression())) {
		return nil, false
	}
	symbol := perfanalysis.ResolvedSymbol(tsx.Unreparse(callee.Expression()), typeChecker)
	if symbol != nil && symbol.ValueDeclaration == array && !slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool { return !plainRoute(argument) }) {
		return tsx.Arguments(call), true
	}
	return nil, false
}

func returnedArrayAppends(returned *ast.Node, body *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if returned.Expression() == nil {
		return nil
	}
	value := ast.SkipOuterExpressions(returned.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(value) || tsx.Parent(returned) != body {
		return nil
	}
	symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
	if symbol == nil {
		return nil
	}
	array := symbol.ValueDeclaration
	if array == nil || !ast.IsVariableDeclaration(array) ||
		tsx.Unreparse(array.Initializer()) == nil || !ast.IsArrayLiteralExpression(tsx.Unreparse(array.Initializer())) {
		return nil
	}
	declaration := tsx.Parent(array)
	if !ast.IsVariableDeclarationList(declaration) {
		return nil
	}
	statement := tsx.Parent(declaration)
	if !ast.IsVariableStatement(statement) ||
		len(declaration.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		!coresyntaxast.HasBitFlag(declaration.Flags, ast.NodeFlagsConst) ||
		tsx.Parent(statement) != body {
		return nil
	}
	// Other operations could replace or remove routes. Only an uninterrupted series of
	// appends to this literal local array proves the returned values.
	statements := tsx.Statements(body)
	from := slices.Index(statements, statement)
	to := slices.Index(statements, returned)
	var routes []*ast.Node
	for index := from + 1; index < to; index++ {
		items, ok := appendedRoutes(statements[index], array, typeChecker)
		if !ok {
			return nil
		}
		routes = append(routes, items...)
	}
	return routes
}

func addFactoryReturns(call *ast.Node, typeChecker *checker.Checker, pending *[]*ast.Node) bool {
	factory := directFactory(call, typeChecker)
	if factory == nil || factory.Body() == nil || ast.GetSourceFileOfNode(factory.Body()).IsDeclarationFile {
		return false
	}
	body := factory.Body()
	*pending = append(*pending, tsx.Arguments(call)...)
	addReturned := func(expression *ast.Node) {
		value := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if defaulted := returnedDefault(call, factory, value, typeChecker); defaulted != nil {
			*pending = append(*pending, defaulted)
			return
		}
		*pending = append(*pending, value)
	}
	if !ast.IsBlock(body) {
		addReturned(body)
		return true
	}
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if !ast.IsReturnStatement(node) || node.Expression() == nil {
			return
		}
		addReturned(node.Expression())
		*pending = append(*pending, returnedArrayAppends(node, body, typeChecker)...)
	})
	return true
}

func addConfigReference(node *ast.Node, typeChecker *checker.Checker, sources *jskit.Set[*ast.SourceFile], pending *[]*ast.Node) {
	value := perfanalysis.InitializerOf(node, typeChecker)
	if value == nil || ast.GetSourceFileOfNode(value).IsDeclarationFile {
		// A promise method can be declared in a library, but its receiver can be a lazy import.
		if ast.IsPropertyAccessExpression(node) {
			*pending = append(*pending, node.Expression())
		}
		return
	}
	if ast.IsClassDeclaration(value) {
		sources.Add(ast.GetSourceFileOfNode(value))
	} else {
		*pending = append(*pending, value)
	}
}

// addImportedSource adds the module that a dynamic import of a literal specifier loads.
func addImportedSource(node *ast.Node, typeChecker *checker.Checker, sources *jskit.Set[*ast.SourceFile]) {
	if !ast.IsCallExpression(node) || tsx.Unreparse(node.Expression()).Kind != ast.KindImportKeyword {
		return
	}
	callArguments := tsx.Arguments(node)
	if len(callArguments) == 0 || !ast.IsStringLiteralLike(callArguments[0]) {
		return
	}
	if source := moduleSource(callArguments[0], typeChecker); source != nil {
		sources.Add(source)
	}
}

// Shared config and routes modules can describe several apps. Follow only the value used by
// this bootstrap, even when resolving an imported alias.
func configSources(config *ast.Node, typeChecker *checker.Checker) []*ast.SourceFile {
	sources := jskit.NewSet[*ast.SourceFile]()
	visited := map[*ast.Node]bool{}
	pending := []*ast.Node{config}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if node == nil || visited[node] || ast.IsTypeNode(node) {
			continue
		}
		visited[node] = true
		if ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node) {
			addConfigReference(node, typeChecker, sources, &pending)
			continue
		}
		addImportedSource(node, typeChecker, sources)
		if ast.IsCallExpression(node) && addFactoryReturns(node, typeChecker, &pending) {
			continue
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return sources.Values()
}

func reachableSources(roots []*ast.SourceFile, dependencies func(source *ast.SourceFile) []*ast.SourceFile) *jskit.Set[string] {
	visited := jskit.NewSet[string]()
	pending := slices.Clone(roots)
	for len(pending) > 0 {
		source := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if source == nil || visited.Has(source.FileName()) {
			continue
		}
		visited.Add(source.FileName())
		pending = append(pending, dependencies(source)...)
	}
	return visited
}

func bootstrapModes(context *rule.Context) *jskit.Map[string, bool] {
	typeChecker := context.Checker
	return zonelessByProgram.InProgram(context.Program, func() *jskit.Map[string, bool] {
		modes := jskit.NewMap[string, bool]()
		dependencies := runtimeDependencies(context)
		// getToolingSourceFiles of the native adapter: the source inputs outside node_modules.
		for _, source := range context.Program.TS.SourceFiles() {
			if !coresyntaxast.IsSourceInput(source.FileName()) || nodeModulesSegment.Test(source.FileName()) {
				continue
			}
			if source.IsDeclarationFile || !strings.Contains(source.Text(), "bootstrapApplication") {
				continue
			}
			walkInvokedCalls(source, typeChecker, func(call *ast.Node) {
				name, hasName := collections.ImportedName(call.Expression(), typeChecker, angularBrowser)
				if !hasName || name != "bootstrapApplication" {
					return
				}
				callArguments := tsx.Arguments(call)
				var component, config *ast.Node
				if len(callArguments) > 0 {
					component = callArguments[0]
				}
				if len(callArguments) > 1 {
					config = callArguments[1]
				}
				root := literalValue(component, typeChecker)
				if root == nil || !ast.IsClassDeclaration(root) {
					return
				}
				value := literalValue(config, typeChecker)
				roots := []*ast.SourceFile{ast.GetSourceFileOfNode(root)}
				if value != nil {
					roots = append(roots, configSources(value, typeChecker)...)
				}
				zoneless := hasZonelessProvider(value, typeChecker)
				for _, filename := range reachableSources(roots, dependencies).Values() {
					previous, known := modes.Get(filename)
					modes.Set(filename, zoneless && !(known && !previous))
				}
			})
		}
		return modes
	})
}

func InZonelessAngularApp(source *ast.SourceFile, context *rule.Context) bool {
	zoneless, known := bootstrapModes(context).Get(source.FileName())
	return known && zoneless
}
