package injection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// PlaceholderContext is Pick<RuleContext, 'checker'> & { libraryCall?: SecurityRuleContext['libraryCall'] }:
// LibraryCall is nil when the TypeScript leaves it out.
type PlaceholderContext struct {
	Checker     *checker.Checker
	LibraryCall libraryCallOf
	// WholeText also reads the forms of whole_text.go.
	WholeText bool
	// ReachesRequest, when set, keeps a number unresolved if request data reaches it: `req.body.limit as number` is a
	// number only by assertion.
	ReachesRequest func(part *ast.Node) bool
	insideQuotes   bool
	reading        map[*ast.Symbol]bool
}

const MaxVariableDepth = 4

// Private fields whose writes are being checked, so `this.x = this.x + 'a'` does not recurse
// forever. The TypeScript keeps one module-level Set; it is transient state of one analysis, so it lives with the
// program (programs run on parallel goroutines).
var fieldsInProgressKey = rule.NewKey[map[*ast.Symbol]bool]("injection.fieldsInProgress")

// SequelizeModules is read-only; it only answers membership questions.
var SequelizeModules = map[string]bool{"sequelize": true, "sequelize-typescript": true}

// The methods that can put a new value into the array; `pop`, `sort` and the like only remove or
// reorder its literal elements.
var arrayMutatingMethods = map[string]bool{"push": true, "unshift": true, "splice": true, "fill": true}

// fieldsInProgress is the set of private fields whose writes are being checked under this checker's program.
func fieldsInProgress(typeChecker *checker.Checker) map[*ast.Symbol]bool {
	return fieldsInProgressKey.InProgram(rule.ProgramOfChecker(typeChecker), func() map[*ast.Symbol]bool {
		return map[*ast.Symbol]bool{}
	})
}

// HasModule: module is "" when the TypeScript passes undefined.
func HasModule(modules map[string]bool, module string) bool {
	return module != "" && modules[module]
}

func isAssembled(node *ast.Node) bool {
	return ast.IsTemplateExpression(node) ||
		(ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken)
}

func isFixedPart(part *ast.Node, call *ast.Node, context PlaceholderContext) bool {
	typeChecker := context.Checker
	if requestnode.AnalyzeFragment(part, typeChecker) != nil || isEscapedIdentifier(part, context) || isBeingRead(part, context) {
		return true
	}
	if taintpath.IsPrunedType(part, typeChecker) && !(context.ReachesRequest != nil && context.ReachesRequest(part)) {
		return true
	}
	if IsPlaceholderList(part, call, context) || isSequelizeEscape(part, context) || isMysqlEscape(part, context) {
		return true
	}
	if ast.IsIdentifier(part) && isLiteralLoopElement(part, typeChecker) {
		return true
	}
	if isFixedPrivateField(part, call, context) || seccore.IsFixedMapLookup(part, typeChecker) {
		return true
	}
	return ast.IsIdentifier(part) &&
		(seccore.IsValidatedIdentifier(part, call, typeChecker) || isKeyOfFixedObject(part, call, typeChecker))
}

// Fixed text, or text assembled only from fixed parts.
func isFixedText(value *ast.Node, call *ast.Node, context PlaceholderContext, depth int) bool {
	if isFixedPart(value, call, context) {
		return true
	}
	parts, resolved := UnresolvedParts(value, call, context, depth+1)
	return resolved && len(parts) == 0
}

func isFixedPlaceholderCallback(callbackNode *ast.Node, call *ast.Node, context PlaceholderContext) bool {
	callback := skipOuterExpressions(callbackNode)
	if !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return false
	}
	var body *ast.Node
	if ast.IsBlock(callback.Body()) {
		statements := tsx.Statements(callback.Body())
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			body = statements[0].Expression()
		}
	} else {
		body = callback.Body()
	}
	if body == nil {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) > 0 {
		element := parameters[0]
		if !(ast.IsIdentifier(element.Name()) && !isNameUsedIn(element.Name(), body)) {
			return false
		}
	}
	if isFixedPart(body, call, context) {
		return true
	}
	// The second parameter is the element's index, a number even when the array is typed `any`.
	var index *ast.Node
	if len(parameters) > 1 {
		index = parameters[1]
	}
	isIndex := func(part *ast.Node) bool {
		if index == nil || !ast.IsIdentifier(part) {
			return false
		}
		symbol := context.Checker.GetSymbolAtLocation(part)
		return symbol != nil && symbol.ValueDeclaration == index
	}
	parts, resolved := UnresolvedParts(body, call, context, MaxVariableDepth-1)
	if !resolved {
		return false
	}
	for _, part := range parts {
		if !isIndex(part) {
			return false
		}
	}
	return true
}

// `ids.map(() => '?').join(', ')`, `Array(n).fill('?').join(', ')`,
// `Array.from({ length: n }, () => '?').join(', ')`, or `ids.map((_, i) => '$' + (i + 1))`:
// one placeholder per value, built without reading dynamic element values.
// IsPlaceholderList: node is an Expression, call a CallExpression.
func IsPlaceholderList(node *ast.Node, call *ast.Node, context PlaceholderContext) bool {
	list := skipOuterExpressions(node)
	if ast.IsCallExpression(list) && MethodName(list) == "join" {
		arguments := tsx.Arguments(list)
		if len(arguments) > 0 && !isFixedPart(arguments[0], call, context) {
			return false
		}
		joined := ReceiverOf(list)
		if joined == nil {
			return false
		}
		list = skipOuterExpressions(joined)
	}
	if !ast.IsCallExpression(list) {
		return false
	}
	method := MethodName(list)
	listArguments := tsx.Arguments(list)
	if (method == "fill" || method == "map") && !IsBuiltInArrayReceiver(list, context) {
		return false
	}
	if method == "fill" && len(listArguments) == 1 {
		return isFixedPart(listArguments[0], call, context)
	}
	if method == "from" && len(listArguments) == 2 {
		receiver := ReceiverOf(list)
		var root *ast.Node
		if receiver != nil {
			root = skipOuterExpressions(receiver)
		}
		if root != nil && ast.IsIdentifier(root) && root.Text() == "Array" && isBuiltInArrayFrom(list, root, context) {
			return isFixedPlaceholderCallback(listArguments[1], call, context)
		}
	}
	if method != "map" || len(listArguments) != 1 {
		return false
	}
	return isFixedPlaceholderCallback(listArguments[0], call, context)
}

// A custom `map` or `fill` can return runtime text without calling its callback, so a method the
// project or a package declares loses the placeholder-list exemption; the language's own array
// methods and an unresolved call (plain JavaScript, loose request types) keep it.
// IsBuiltInArrayReceiver: list is a CallExpression.
func IsBuiltInArrayReceiver(list *ast.Node, context PlaceholderContext) bool {
	callee := skipOuterExpressions(list.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	method := context.Checker.GetSymbolAtLocation(callee.Name())
	if method == nil {
		return true
	}
	// IsDefaultLibrary only reads the program of the context.
	libraryContext := &rule.Context{Program: rule.ProgramOfChecker(context.Checker)}
	for _, declaration := range method.Declarations {
		if !reportcontextunit.IsDefaultLibrary(libraryContext, ast.GetSourceFileOfNode(declaration)) {
			return false
		}
	}
	return true
}

// A project-declared `Array` or `from` can return runtime text without calling its callback.
func isBuiltInArrayFrom(list *ast.Node, array *ast.Node, context PlaceholderContext) bool {
	isProjectDeclared := func(symbol *ast.Symbol) bool {
		if symbol == nil {
			return false
		}
		for _, declaration := range symbol.Declarations {
			if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
				return true
			}
		}
		return false
	}
	return !isProjectDeclared(context.Checker.GetSymbolAtLocation(array)) && IsBuiltInArrayReceiver(list, context)
}

// Any identifier with the same text counts as a use, shadowed or not, so the answer errs towards
// "used".
func isNameUsedIn(name *ast.Node, body *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		return (ast.IsIdentifier(node) && node.Text() == name.Text()) || tsx.ForEachChildUntil(node, visit)
	}
	return visit(body)
}

// `sequelize.escape(value)` quotes the value as an SQL literal.
func isSequelizeEscape(node *ast.Node, context PlaceholderContext) bool {
	if context.LibraryCall == nil {
		return false
	}
	escape := skipOuterExpressions(node)
	return ast.IsCallExpression(escape) &&
		MethodName(escape) == "escape" &&
		IsSequelizeInstance(ReceiverOf(escape), context.LibraryCall(escape), context)
}

// An array literal of string and number literals, or of tuples of them.
func isLiteralArray(node *ast.Node) bool {
	if node == nil {
		return false
	}
	array := skipOuterExpressions(node)
	if !ast.IsArrayLiteralExpression(array) {
		return false
	}
	for _, element := range array.Elements() {
		value := skipOuterExpressions(element)
		if !(ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || isLiteralArray(value)) {
			return false
		}
	}
	return true
}

// isConstDeclaration is `declaration.parent.flags & ts.NodeFlags.Const` of a VariableDeclaration.
func isConstDeclaration(declaration *ast.Node) bool {
	return coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst)
}

// isThisKeyword is `expression.kind === ts.SyntaxKind.ThisKeyword` for an expression slot.
func isThisKeyword(expression *ast.Node) bool {
	return tsx.Unreparse(expression).Kind == ast.KindThisKeyword
}

// isAssignmentTarget is ts.isAssignmentTarget(node) on the tree TypeScript sees: the casts typescript-go synthesizes
// from JSDoc in JavaScript files stand in no parent chain.
func isAssignmentTarget(node *ast.Node) bool {
	for {
		parent := tsx.Parent(node)
		if parent == nil {
			return false
		}
		switch parent.Kind {
		case ast.KindBinaryExpression:
			binary := parent.AsBinaryExpression()
			return ast.IsAssignmentOperator(binary.OperatorToken.Kind) && tsx.Unreparse(binary.Left) == node
		case ast.KindPrefixUnaryExpression:
			operator := parent.AsPrefixUnaryExpression().Operator
			return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
		case ast.KindPostfixUnaryExpression:
			operator := parent.AsPostfixUnaryExpression().Operator
			return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
		case ast.KindForInStatement, ast.KindForOfStatement:
			return tsx.Unreparse(parent.Initializer()) == node
		case ast.KindParenthesizedExpression, ast.KindArrayLiteralExpression, ast.KindSpreadElement, ast.KindNonNullExpression:
			node = parent
		case ast.KindSpreadAssignment:
			node = parent.Parent
		case ast.KindShorthandPropertyAssignment:
			if parent.Name() != node {
				return false
			}
			node = parent.Parent
		case ast.KindPropertyAssignment:
			if parent.Name() == node {
				return false
			}
			node = parent.Parent
		default:
			return false
		}
	}
}

// The array a `for...of` iterates: an array literal, a `const` bound to one, or a `readonly` field
// initialised with one. nil is the TypeScript's undefined.
func iteratedArray(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	iterated := skipOuterExpressions(expression)
	if ast.IsArrayLiteralExpression(iterated) {
		return iterated
	}
	isField := ast.IsPropertyAccessExpression(iterated) && isThisKeyword(iterated.Expression())
	if !ast.IsIdentifier(iterated) && !isField {
		return nil
	}
	named := iterated
	if isField {
		named = iterated.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(named)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(declaration) && isConstDeclaration(declaration) {
		if hasElementWrites(declaration, symbol, typeChecker) {
			return nil
		}
		return declaration.Initializer()
	}
	if !ast.IsPropertyDeclaration(declaration) {
		return nil
	}
	if !tsx.HasModifier(declaration, ast.KindReadonlyKeyword) || hasElementWrites(declaration, symbol, typeChecker) {
		return nil
	}
	return declaration.Initializer()
}

// mutatingMethodName is the method an access names: `push` of `TABLES.push`, `TABLES['push']`; ok is false where the
// TypeScript returns undefined.
func mutatingMethodName(access *ast.Node) (name string, ok bool) {
	if ast.IsPropertyAccessExpression(access) {
		return access.Name().Text(), true
	}
	if !ast.IsElementAccessExpression(access) {
		return "", false
	}
	key := skipOuterExpressions(access.AsElementAccessExpression().ArgumentExpression)
	if ast.IsStringLiteralLike(key) {
		return key.Text(), true
	}
	return "", false
}

// `const` and `readonly` only pin the binding: `TABLES[0] = x`, `TABLES.push(x)` or
// `TABLES['push'](x)` still changes the elements, as does a write through `const alias = TABLES`, so
// an alias counts as a write. Passing the array to another function is not tracked.
func hasElementWrites(declaration *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	refersToSymbol := func(node *ast.Node) bool {
		target := skipOuterExpressions(node)
		named := target
		if ast.IsPropertyAccessExpression(target) && isThisKeyword(target.Expression()) {
			named = target.Name()
		}
		return typeChecker.GetSymbolAtLocation(named) == symbol
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsElementAccessExpression(node) && isAssignmentTarget(node) && refersToSymbol(node.Expression()) {
			return true
		}
		method, named := mutatingMethodName(node)
		if (ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
			named &&
			arrayMutatingMethods[method] &&
			refersToSymbol(node.Expression()) {
			return true
		}
		if isAliasing(node) && refersToSymbol(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(ast.GetSourceFileOfNode(declaration).AsNode())
}

// `const alias = value` or `alias = value`: the value gets a second name that can be mutated.
func isAliasing(node *ast.Node) bool {
	if !(ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node)) {
		return false
	}
	// `const alias = (TABLES)` and `TABLES as string[]` still alias the array.
	aliased := node
	for {
		parent := tsx.Parent(aliased)
		if parent == nil || !isTransparentWrapper(parent) {
			break
		}
		aliased = parent
	}
	parent := tsx.Parent(aliased)
	if parent == nil {
		return false
	}
	if ast.IsVariableDeclaration(parent) {
		return tsx.Unreparse(parent.Initializer()) == aliased
	}
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsToken && tsx.Unreparse(binary.Right) == aliased
}

func isTransparentWrapper(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) ||
		ast.IsAsExpression(node) ||
		ast.IsSatisfiesExpression(node) ||
		ast.IsNonNullExpression(node) ||
		ast.IsTypeAssertion(node)
}

// `for (const table of ['a', 'b'])` and `for (const [table, policy] of POLICIES)`: each value is a
// literal.
func isLiteralLoopElement(identifier *ast.Node, typeChecker *checker.Checker) bool {
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	for declaration != nil && ast.IsBindingElement(declaration) {
		declaration = tsx.Parent(tsx.Parent(declaration))
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !isConstDeclaration(declaration) {
		return false
	}
	loop := tsx.Parent(tsx.Parent(declaration))
	return ast.IsForOfStatement(loop) && isLiteralArray(iteratedArray(loop.Expression(), typeChecker))
}

// `this.table` for a private field whose initializer and every `=` or `+=` in its class are fixed
// text. Any other write (`++`, destructuring) leaves it unresolved.
func isFixedPrivateField(node *ast.Node, call *ast.Node, context PlaceholderContext) bool {
	access := skipOuterExpressions(node)
	if !ast.IsPropertyAccessExpression(access) || !isThisKeyword(access.Expression()) {
		return false
	}
	typeChecker := context.Checker
	symbol := typeChecker.GetSymbolAtLocation(access.Name())
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsPropertyDeclaration(symbol.ValueDeclaration) {
		return false
	}
	declaration := symbol.ValueDeclaration
	isPrivate := ast.IsPrivateIdentifier(declaration.Name()) || tsx.HasModifier(declaration, ast.KindPrivateKeyword)
	if !isPrivate {
		return false
	}
	inProgress := fieldsInProgress(typeChecker)
	if inProgress[symbol] {
		return false
	}
	inProgress[symbol] = true
	defer delete(inProgress, symbol)
	return fieldValuesAreFixed(declaration, symbol, call, context)
}

func fieldValuesAreFixed(declaration *ast.Node, symbol *ast.Symbol, call *ast.Node, context PlaceholderContext) bool {
	typeChecker := context.Checker
	values := []*ast.Node{}
	if declaration.Initializer() != nil {
		values = append(values, declaration.Initializer())
	}
	otherWrite := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if ast.IsPropertyAccessExpression(child) && typeChecker.GetSymbolAtLocation(child.Name()) == symbol {
			if isAssignmentTarget(child) {
				assignment := tsx.Parent(child)
				if ast.IsBinaryExpression(assignment) &&
					tsx.Unreparse(assignment.AsBinaryExpression().Left) == child &&
					isPlainOrAppend(assignment) {
					values = append(values, assignment.AsBinaryExpression().Right)
				} else {
					otherWrite = true
				}
			}
		}
		// `this['table'] = x` writes the field without a property access; a computed key may name any field.
		if ast.IsElementAccessExpression(child) && isThisKeyword(child.Expression()) {
			key := child.AsElementAccessExpression().ArgumentExpression
			namesOtherField := ast.IsStringLiteralLike(key) && key.Text() != symbol.Name
			// A computed key cannot name an ECMAScript `#private` field.
			canWriteField := !ast.IsPrivateIdentifier(declaration.Name()) && !namesOtherField
			if isAssignmentTarget(child) && canWriteField {
				otherWrite = true
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(tsx.Parent(declaration))
	if otherWrite || len(values) == 0 {
		return false
	}
	for _, value := range values {
		if !isFixedText(value, call, context, 0) {
			return false
		}
	}
	return true
}

func isPlainOrAppend(assignment *ast.Node) bool {
	kind := assignment.AsBinaryExpression().OperatorToken.Kind
	return kind == ast.KindEqualsToken || kind == ast.KindPlusEqualsToken
}

// Every value a local variable can hold: its initializer and, for `let` and `var`, each `=` and
// `+=` in its scope.
// LocalValues returns ok false where the TypeScript returns undefined (an empty slice with ok true is the
// TypeScript's `[]`, which callers tell apart).
func LocalValues(identifier *ast.Node, typeChecker *checker.Checker) (values []*ast.Node, ok bool) {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil, false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil, false
	}
	values = []*ast.Node{}
	if declaration.Initializer() != nil {
		values = append(values, declaration.Initializer())
	}
	if isConstDeclaration(declaration) {
		return values, true
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if scope == nil {
		return values, true
	}
	for _, assignment := range taint.AssignmentsTo(declaration, scope, typeChecker) {
		values = append(values, assignment.AsBinaryExpression().Right)
	}
	return values, true
}

// The runtime parts of SQL text that are not provably fixed, or undefined when the text is not
// assembled here.
// UnresolvedParts returns ok false where the TypeScript returns undefined (the text is not assembled here).
// node is an Expression, call a CallExpression.
func UnresolvedParts(node *ast.Node, call *ast.Node, context PlaceholderContext, depth int) (parts []*ast.Node, ok bool) {
	text := skipOuterExpressions(node)
	// unresolvedOr is `unresolvedParts(part, ...) ?? [part]` appended to the result unless the part is fixed.
	unresolvedOr := func(result []*ast.Node, part *ast.Node, context PlaceholderContext) []*ast.Node {
		if isFixedPart(part, call, context) {
			return result
		}
		if nested, resolved := UnresolvedParts(part, call, context, depth+1); resolved {
			return append(result, nested...)
		}
		return append(result, part)
	}
	if isAssembled(text) {
		parts = []*ast.Node{}
		for _, part := range seccore.OperandsOf(text) {
			parts = unresolvedOr(parts, part, operandContext(text, part, context))
		}
		return parts, true
	}
	if context.WholeText {
		pieces, joined := joinedPieces(text, context.Checker)
		// A choice between two unknown values is not text assembled here, unless it is part of such text.
		if !joined && (depth > 0 || buildsText(text, context)) {
			pieces = alternatives(text)
		}
		if joined || len(pieces) > 0 {
			parts = []*ast.Node{}
			for _, piece := range pieces {
				parts = unresolvedOr(parts, piece, piecesContext(pieces, context))
			}
			return parts, true
		}
	}
	if !ast.IsIdentifier(text) || depth >= MaxVariableDepth {
		return nil, false
	}
	values, hasValues := LocalValues(text, context.Checker)
	valuesContext := readingVariable(text, piecesContext(values, context))
	// `let scope = 'SELECT ...'; scope += ' OR ...'`: every value the variable can hold is fixed.
	if hasValues && len(values) > 0 {
		allFixed := true
		// `const cycle = cycle` names no value at all.
		namesValue := false
		for _, value := range values {
			if !isFixedPart(value, call, valuesContext) {
				allFixed = false
				break
			}
			namesValue = namesValue || !isBeingRead(value, valuesContext)
		}
		if allFixed && namesValue {
			return []*ast.Node{}, true
		}
	}
	anyAssembled := false
	if hasValues {
		for _, value := range values {
			if buildsText(value, context) {
				anyAssembled = true
				break
			}
		}
	}
	if !anyAssembled && !(context.WholeText && isAppendedTo(text, context.Checker)) {
		return nil, false
	}
	if isFixedPart(text, call, context) {
		return []*ast.Node{}, true
	}
	parts = []*ast.Node{}
	for _, value := range values {
		parts = unresolvedOr(parts, value, valuesContext)
	}
	return parts, true
}

// ReceiverOf returns nil where the TypeScript returns undefined. call is a CallExpression.
func ReceiverOf(call *ast.Node) *ast.Node {
	callee := skipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

// `sequelize.query(...)`: the receiver is named `sequelize`, is typed or imported from Sequelize,
// or was created with `new Sequelize(...)`.
// IsSequelizeInstance: receiver may be nil; library may be nil.
func IsSequelizeInstance(receiver *ast.Node, library *model.LibraryCall, context PlaceholderContext) bool {
	if HasModule(SequelizeModules, moduleOf(library)) {
		return true
	}
	if receiver == nil {
		return false
	}
	node := skipOuterExpressions(receiver)
	name := ""
	if ast.IsIdentifier(node) {
		name = node.Text()
	} else if ast.IsPropertyAccessExpression(node) {
		name = node.Name().Text()
	}
	if name == "sequelize" {
		return true
	}
	return CreatedBy(node, func(created *ast.Node) bool {
		if !ast.IsNewExpression(created) || context.LibraryCall == nil {
			return false
		}
		return HasModule(SequelizeModules, moduleOf(context.LibraryCall(created)))
	}, context.Checker, 0)
}
