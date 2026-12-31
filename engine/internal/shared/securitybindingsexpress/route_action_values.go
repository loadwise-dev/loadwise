package securitybindingsexpress

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ActionFunction is the FunctionDeclaration | FunctionExpression | ArrowFunction | MethodDeclaration |
// ConstructorDeclaration union.
type ActionFunction = *ast.Node

var knexFilters = map[string]bool{"where": true, "whereIn": true, "andWhere": true}

var knexFilterChain = map[string]bool{
	// A chain may name its columns, table or common table expressions before it filters.
	"select": true, "from": true, "table": true, "with": true, "withRecursive": true,
	"where": true, "whereIn": true, "andWhere": true,
	"whereNot":           true,
	"whereNotIn":         true,
	"whereBetween":       true,
	"whereNotBetween":    true,
	"whereRaw":           true,
	"whereNull":          true,
	"whereNotNull":       true,
	"whereExists":        true,
	"whereNotExists":     true,
	"whereLike":          true,
	"whereILike":         true,
	"andWhereIn":         true,
	"andWhereNot":        true,
	"andWhereNotIn":      true,
	"andWhereBetween":    true,
	"andWhereNotBetween": true,
	"andWhereRaw":        true,
	"andWhereNull":       true,
	"andWhereNotNull":    true,
	"andWhereExists":     true,
	"andWhereNotExists":  true,
	"andWhereLike":       true,
	"andWhereILike":      true,
	"orWhere":            true,
	"orWhereNot":         true,
	"orWhereRaw":         true,
	"orWhereNull":        true,
	"orWhereNotNull":     true,
	"orWhereIn":          true,
	"orWhereNotIn":       true,
	"orWhereBetween":     true,
	"orWhereNotBetween":  true,
	"orWhereExists":      true,
	"orWhereNotExists":   true,
	"orWhereLike":        true,
	"orWhereILike":       true,
	"limit":              true,
	"orderBy":            true,
	"returning":          true,
	"transacting":        true,
	"forUpdate":          true,
	"forShare":           true,
	"clearWhere":         true,
	"clone":              true,
	"modify":             true,
}

const maxValueHops = 16

var nodeModulesPath = jsre.MustCompile(`(?:^|[\\/])node_modules[\\/]`, "")

// ForwardedValue is the { value, anchor } object of forwardedExport.
type ForwardedValue struct {
	Value  *ast.Node
	Anchor *ast.Node
}

// RouteActionValuesActionFunction is the type guard of ActionFunction.
func RouteActionValuesActionFunction(node *ast.Node) bool {
	return node != nil &&
		(ast.IsFunctionDeclaration(node) ||
			ast.IsFunctionExpression(node) ||
			ast.IsArrowFunction(node) ||
			ast.IsMethodDeclaration(node))
}

// hasAsteriskToken is `'asteriskToken' in handler && handler.asteriskToken`.
func hasAsteriskToken(handler *ast.Node) bool {
	switch handler.Kind {
	case ast.KindFunctionDeclaration:
		return handler.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return handler.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return handler.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

func readsDuringModuleInitialization(reference *ast.Node, file *ast.Node) bool {
	if ast.GetSourceFileOfNode(reference).AsNode() != file || tsx.FindAncestor(tsx.Parent(reference), ast.IsFunctionLike) != nil {
		return false
	}
	statement := tsx.FindAncestor(tsx.Parent(reference), func(node *ast.Node) bool {
		return ast.IsVariableStatement(node) || ast.IsExpressionStatement(node)
	})
	return statement != nil && statement.Parent == file
}

func moduleBindingValue(declaration *ast.Node, initial *ast.Node, reference *ast.Node, typeChecker *checker.Checker) *ast.Node {
	isFunction := ast.IsFunctionDeclaration(declaration)
	var file *ast.Node
	if isFunction {
		file = declaration.Parent
	} else {
		file = declaration.Parent.Parent.Parent
	}
	name := declaration.Name()
	if name == nil || !ast.IsIdentifier(name) || !ast.IsSourceFile(file) {
		if isFunction {
			return initial
		}
		return nil
	}
	snapshot := reference != name && readsDuringModuleInitialization(reference, file)
	before := math.MaxInt
	if snapshot {
		before = tsx.Start(ast.GetSourceFileOfNode(reference), reference)
	}
	value := initial
	matching, _ := sharedmisc.IdentifiersByName(file).Get(name.Text())
	for _, occurrence := range matching {
		if tsx.Start(file.AsSourceFile(), occurrence) >= before {
			continue
		}
		symbol := sharedmisc.SymbolOf(occurrence, typeChecker)
		if symbol == nil || symbol.ValueDeclaration != declaration {
			continue
		}
		target := sharedmisc.OutermostExpression(occurrence)
		if !ast.IsAssignmentTarget(target) {
			continue
		}
		assignment := tsx.Parent(target)
		if !ast.IsBinaryExpression(assignment) ||
			assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
			!ast.IsExpressionStatement(tsx.Parent(assignment)) ||
			tsx.Parent(assignment).Parent != file {
			return nil
		}
		value = tsx.Unreparse(assignment.AsBinaryExpression().Right)
	}
	return value
}

// declaredValue: resolve local and project-file imports through the compiler. Mutable values and declarations
// from dependencies are opaque to the route rule.
func declaredValue(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := sharedmisc.SymbolOf(identifier, typeChecker)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	if declaration == nil {
		return nil
	}
	file := ast.GetSourceFileOfNode(declaration)
	if file.IsDeclarationFile || nodeModulesPath.Test(file.FileName()) {
		return nil
	}
	if RouteActionValuesActionFunction(declaration) && declaration.Body() != nil {
		if ast.IsFunctionDeclaration(declaration) {
			return moduleBindingValue(declaration, declaration, identifier, typeChecker)
		}
		return declaration
	}
	if ast.IsVariableDeclaration(declaration) {
		if declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
			return tsx.Unreparse(declaration.Initializer())
		}
		return moduleBindingValue(declaration, tsx.Unreparse(declaration.Initializer()), identifier, typeChecker)
	}
	return nil
}

func singleUseObject(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(receiver)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := sharedmisc.SymbolOf(value, typeChecker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) ||
		ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	object := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	// A const holds the same object, but aliases, exports and other calls can replace its methods.
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(value).AsNode()).Get(value.Text())
	for _, reference := range references {
		if reference != value && reference != declaration.Name() && sharedmisc.SymbolOf(reference, typeChecker) == symbol {
			return nil
		}
	}
	return object
}

func stableMember(access *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return nil
	}
	key, hasKey := coresyntaxast.StaticMemberName(access)
	object := singleUseObject(tsx.Unreparse(access.Expression()), typeChecker)
	if object == nil || !hasKey {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if RouteActionValuesActionFunction(property) {
		return property
	}
	return nil
}

// transparentArgument: a local identity wrapper is provably transparent. Leave other wrappers unresolved because
// their returned function may have added a guard. The second result is false where the TypeScript returns undefined.
func transparentArgument(wrapper *ast.Node, typeChecker *checker.Checker) (int, bool) {
	handler := ResolveRouteValue(wrapper, typeChecker, false, nil)
	if !RouteActionValuesActionFunction(handler) ||
		handler.Body() == nil ||
		(ast.CanHaveModifiers(handler) && coresyntaxast.IsAsyncFunction(handler)) {
		return 0, false
	}
	if hasAsteriskToken(handler) {
		return 0, false
	}
	parameters := tsx.Parameters(handler)
	for _, parameter := range parameters {
		name := parameter.Name()
		if !ast.IsIdentifier(name) ||
			name.Text() == "this" ||
			parameter.Initializer() != nil ||
			parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return 0, false
		}
	}
	body := handler.Body()
	var statement *ast.Node
	if ast.IsBlock(body) {
		if statements := tsx.Statements(body); len(statements) == 1 {
			statement = statements[0]
		}
	}
	var valueSource *ast.Node
	if ast.IsBlock(body) {
		if statement != nil && ast.IsReturnStatement(statement) {
			valueSource = tsx.Unreparse(statement.Expression())
		}
	} else {
		valueSource = body
	}
	value := sharedmisc.UnwrapExpression(valueSource)
	if value == nil || !ast.IsIdentifier(value) {
		return 0, false
	}
	for position, parameter := range parameters {
		name := parameter.Name()
		if ast.IsIdentifier(name) && parameter.AsParameterDeclaration().DotDotDotToken == nil && name.Text() == value.Text() {
			return position, true
		}
	}
	return 0, false
}

// ResolveRouteValue resolves the value of a route. Callers pass followWrappers explicitly. onBudgetExhausted is nil
// when omitted.
func ResolveRouteValue(input *ast.Node, checker *checker.Checker, followWrappers bool, onBudgetExhausted func()) *ast.Node {
	value := sharedmisc.UnwrapExpression(input)
	seen := map[*ast.Node]bool{}
	completed := false
	for len(seen) < maxValueHops && !seen[value] {
		seen[value] = true
		var next *ast.Node
		if ast.IsIdentifier(value) {
			next = declaredValue(value, checker)
		} else if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
			next = stableMember(value, checker)
		} else if followWrappers && ast.IsCallExpression(value) {
			next = forwardedArgument(value, checker)
		}
		if next == nil {
			completed = true
			break
		}
		value = sharedmisc.UnwrapExpression(next)
	}
	if !completed && !seen[value] && len(seen) >= maxValueHops && onBudgetExhausted != nil {
		onBudgetExhausted()
	}
	return value
}

// forwardedArgument is the argument a transparent wrapper call passes through, nil where there is none.
func forwardedArgument(call *ast.Node, checker *checker.Checker) *ast.Node {
	position, ok := transparentArgument(tsx.Unreparse(call.Expression()), checker)
	if !ok || hasSpreadArgument(call) {
		return nil
	}
	arguments := tsx.Arguments(call)
	if position >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[position])
}

// hasSpreadArgument is `call.arguments.some(ts.isSpreadElement)`.
func hasSpreadArgument(call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if ast.IsSpreadElement(tsx.Unreparse(argument)) {
			return true
		}
	}
	return false
}

func isExported(declaration *ast.Node) bool {
	return ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0
}

// recordVariableExports: exported values by name. An export specifier stays anchored at the route, even when the
// checker resolves it to an implementation in a different project file.
func recordVariableExports(statement *ast.Node, exports *jskit.Map[string, *ast.Node]) {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if ast.IsIdentifier(declaration.Name()) && isExported(declaration) {
			exports.Set(declaration.Name().Text(), declaration.Name())
		}
	}
}

func recordNamedExports(statement *ast.Node, exports *jskit.Map[string, *ast.Node]) {
	clause := statement.AsExportDeclaration().ExportClause
	if statement.AsExportDeclaration().IsTypeOnly || clause == nil || !ast.IsNamedExports(clause) {
		return
	}
	for _, element := range clause.AsNamedExports().Elements.Nodes {
		if !element.AsExportSpecifier().IsTypeOnly {
			exports.Set(element.Name().Text(), element.Name())
		}
	}
}

func RouteExports(sourceFile *ast.SourceFile) *jskit.Map[string, *ast.Node] {
	exports := jskit.NewMap[string, *ast.Node]()
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && isExported(statement) {
			exportName := statement.Name().Text()
			if ast.GetCombinedModifierFlags(statement)&ast.ModifierFlagsDefault != 0 {
				exportName = "default"
			}
			exports.Set(exportName, statement.Name())
		} else if ast.IsVariableStatement(statement) {
			recordVariableExports(statement, exports)
		} else if ast.IsExportDeclaration(statement) {
			recordNamedExports(statement, exports)
		}
	}
	return exports
}

// ForwardedExport follows a forwarded export. active is nil for a new set; onBudgetExhausted is nil when omitted. A nil
// result means there is none.
func ForwardedExport(sourceFile *ast.SourceFile, name string, checker *checker.Checker, active *jskit.Set[*ast.SourceFile], onBudgetExhausted func()) *ForwardedValue {
	if active == nil {
		active = jskit.NewSet[*ast.SourceFile]()
	}
	search := forwardedSearch{name: name, checker: checker, active: active, onBudgetExhausted: onBudgetExhausted, known: map[*ast.SourceFile]forwardedExport{}}
	forwarded, _ := search.follow(sourceFile)
	return forwarded
}

// forwardedExport is a remembered answer. height is how many files deep the search went, so that an answer is only
// reused where the same search would stay within the budget.
type forwardedExport struct {
	value  *ForwardedValue
	height int
}

// forwardedSearch looks for one name. Barrels that re-export each other reach a file through many paths, so each
// file's answer is remembered for the length of the search.
type forwardedSearch struct {
	name              string
	checker           *checker.Checker
	active            *jskit.Set[*ast.SourceFile]
	onBudgetExhausted func()
	known             map[*ast.SourceFile]forwardedExport
}

// follow returns the height of the search, or 0 when a cycle or the budget cut it short: such an answer depends on the
// path taken to this file and is not remembered.
func (search *forwardedSearch) follow(sourceFile *ast.SourceFile) (*ForwardedValue, int) {
	name, checker, active, onBudgetExhausted := search.name, search.checker, search.active, search.onBudgetExhausted
	if active.Has(sourceFile) {
		return nil, 0
	}
	if cached, found := search.known[sourceFile]; found && active.Len()+cached.height <= maxValueHops {
		return cached.value, cached.height
	}
	if active.Len() >= maxValueHops {
		if onBudgetExhausted != nil {
			onBudgetExhausted()
		}
		return nil, 0
	}
	active.Add(sourceFile)
	defer active.Delete(sourceFile)
	var result *ForwardedValue
	height, complete := 1, true
	remember := func(value *ForwardedValue) (*ForwardedValue, int) {
		if !complete {
			return value, 0
		}
		search.known[sourceFile] = forwardedExport{value: value, height: height}
		return value, height
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		exportDeclaration := statement.AsExportDeclaration()
		if exportDeclaration.IsTypeOnly || exportDeclaration.ExportClause != nil || exportDeclaration.ModuleSpecifier == nil {
			continue
		}
		project := moduleSourceFile(exportDeclaration.ModuleSpecifier, checker)
		if project == nil || project.IsDeclarationFile || nodeModulesPath.Test(project.FileName()) {
			continue
		}
		value, found := RouteExports(project).Get(name)
		if !found {
			forwarded, below := search.follow(project)
			complete = complete && below > 0
			height = max(height, below+1)
			if forwarded != nil {
				value = forwarded.Value
			}
		}
		if value == nil {
			continue
		}
		if result != nil && ResolveRouteValue(result.Value, checker, true, nil) != ResolveRouteValue(value, checker, true, nil) {
			return remember(nil)
		}
		result = &ForwardedValue{Value: value, Anchor: statement}
	}
	return remember(result)
}

// moduleSourceFile is the file a module specifier resolves to, nil where it names none.
func moduleSourceFile(specifier *ast.Node, checker *checker.Checker) *ast.SourceFile {
	symbol := checker.GetSymbolAtLocation(specifier)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsSourceFile(declaration) {
			return declaration.AsSourceFile()
		}
	}
	return nil
}

func isKnexFactory(value *ast.Node, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ResolveImportedBinding(value, typeChecker, nil)
	if binding == nil {
		binding = coresyntaxast.ResolveRequiredModule(value, typeChecker)
	}
	return binding != nil && binding.Module == "knex"
}

func isKnexBuilder(receiver *ast.Node, typeChecker *checker.Checker) bool {
	builder := receiver
	seen := map[*ast.Node]bool{}
	for ast.IsCallExpression(builder) && !seen[builder] {
		seen[builder] = true
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(builder.Expression()))
		if isKnexFactory(callee, typeChecker) {
			return true
		}
		initializer := ResolveRouteValue(callee, typeChecker, false, nil)
		if ast.IsCallExpression(initializer) && isKnexFactory(sharedmisc.UnwrapExpression(tsx.Unreparse(initializer.Expression())), typeChecker) {
			return true
		}
		if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
			return false
		}
		member, _ := coresyntaxast.StaticMemberName(callee)
		if !knexFilterChain[member] {
			return false
		}
		builder = ResolveRouteValue(tsx.Unreparse(callee.Expression()), typeChecker, false, nil)
	}
	return false
}

func routeLocalsArgument(argument *ast.Node, handler ActionFunction, typeChecker *checker.Checker) bool {
	root := argument
	if ast.IsPropertyAccessExpression(argument) || ast.IsElementAccessExpression(argument) {
		if member, _ := coresyntaxast.StaticMemberName(argument); member != "locals" {
			return false
		}
		root = sharedmisc.UnwrapExpression(tsx.Unreparse(argument.Expression()))
	} else if !ast.IsIdentifier(argument) || argument.Text() != "locals" {
		return false
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(root); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	for declaration != nil && ast.IsBindingElement(declaration) {
		declaration = declaration.Parent.Parent
	}
	return declaration != nil && ast.IsParameterDeclaration(declaration) && declaration.Parent == handler
}
