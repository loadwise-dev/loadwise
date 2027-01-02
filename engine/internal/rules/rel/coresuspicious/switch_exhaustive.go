// A `switch` over a union of string or number literals, or over an enum, that names only some members and has no
// `default`. The rule fires only where the gap shows: the function falls off its end after returning a value in other
// branches, or a variable declared without a value is read after the switch. Elsewhere a missing case may be meant.
package coresuspicious

import (
	"cmp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	sharedcoreresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const minimumLiteralMembers = 2

const (
	literalFlags            = checker.TypeFlagsStringLiteral | checker.TypeFlagsNumberLiteral
	emptyValueFlags         = checker.TypeFlagsVoid | checker.TypeFlagsUndefined | checker.TypeFlagsNever
	undefinedAdmittingFlags = checker.TypeFlagsUndefined | checker.TypeFlagsUnknown
)

// literalMemberValue is `LiteralMember`.
type literalMemberValue struct {
	key       string
	label     string
	sortValue any
}

// `Color.Blue` for an enum member, which reads better than its value (`2`). ok is false where TypeScript returns
// undefined.
func enumMemberLabel(literalType *checker.Type) (label string, ok bool) {
	symbol := literalType.Symbol()
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	declaration := symbol.Declarations[0]
	if declaration == nil || declaration.Kind != ast.KindEnumMember || declaration.Name().Kind != ast.KindIdentifier {
		return "", false
	}
	return declaration.Parent.Name().Text() + "." + declaration.Name().Text(), true
}

// literalMember returns nil where TypeScript returns undefined.
func literalMember(literalType *checker.Type) *literalMemberValue {
	if literalType.Flags()&checker.TypeFlagsNull != 0 {
		return &literalMemberValue{key: "null", label: "null"}
	}
	if literalType.Flags()&checker.TypeFlagsUndefined != 0 {
		return &literalMemberValue{key: "undefined", label: "undefined"}
	}
	if literalType.Flags()&literalFlags == 0 {
		return nil
	}
	var typeName string
	var text string
	var label string
	sortValue := literalType.AsLiteralType().Value()
	switch value := sortValue.(type) {
	case string:
		typeName = "string"
		text = value
		label = jskit.JSONStringify(value)
	case jsnum.Number:
		typeName = "number"
		text = jskit.NumberToString(float64(value))
		label = jskit.JSONStringify(float64(value))
	default:
		return nil
	}
	if enumLabel, ok := enumMemberLabel(literalType); ok {
		label = enumLabel
	}
	if literalType.IsEnumLiteral() {
		sortValue = nil
	}
	return &literalMemberValue{key: typeName + ":" + text, label: label, sortValue: sortValue}
}

// Compare only raw literals of one kind. JSON escaping can change the order of string labels.
func sortMissingCases[Value any](missing []*literalMemberValue, compare func(Value, Value) int) {
	for _, member := range missing {
		if _, ok := member.sortValue.(Value); !ok {
			return
		}
	}
	jskit.SortStable(missing, func(left, right *literalMemberValue) int {
		return compare(left.sortValue.(Value), right.sortValue.(Value))
	})
}

// The members of the switched value, or nil when the type is not a plain union of string or number literals
// (so booleans, bigints and mixed object unions are left alone).
func literalMembers(unionType *checker.Type) []*literalMemberValue {
	if !unionType.IsUnion() {
		return nil
	}
	members := []*literalMemberValue{}
	for _, member := range unionType.Types() {
		literal := literalMember(member)
		if literal == nil {
			return nil
		}
		members = append(members, literal)
	}
	if len(members) >= minimumLiteralMembers {
		return members
	}
	return nil
}

// coveredKeys returns nil where TypeScript returns undefined.
func coveredKeys(context *rule.Context, statement *ast.Node) map[string]bool {
	covered := map[string]bool{}
	for _, clause := range statement.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
		if clause.Kind != ast.KindCaseClause {
			return nil
		}
		caseType := context.Checker.GetTypeAtLocation(clause.Expression())
		literal := literalMember(caseType)
		// A case that is not a literal (a variable, a call) could cover anything.
		if literal == nil {
			return nil
		}
		covered[literal.key] = true
	}
	return covered
}

func statementsOf(clauses []*ast.Node) []*ast.Node {
	var statements []*ast.Node
	for _, clause := range clauses {
		statements = append(statements, tsx.Statements(clause)...)
	}
	return statements
}

// A returned value that is itself void, undefined or never (a call to a `Promise<void>` helper or one that always throws)
// makes the fall-off harmless. `null` is a real value, so falling off the end instead of returning it is a gap.
func returnsValueWithin(context *rule.Context, root *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return
		}
		if node.Kind == ast.KindReturnStatement && tsx.Unreparse(node.Expression()) != nil {
			found = !isEmptyValue(context, tsx.Unreparse(node.Expression()))
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	tsx.ForEachChild(root, visit)
	return found
}

func unionAdmitsUndefined(unionType *checker.Type) bool {
	if !unionType.IsUnion() {
		return false
	}
	for _, member := range unionType.Types() {
		if member.Flags()&checker.TypeFlagsUndefined != 0 {
			return true
		}
	}
	return false
}

func hasAsyncModifier(node *ast.Node) bool {
	return coresyntaxast.IsAsyncFunction(node)
}

// Only an async function unwraps a returned promise; a plain function hands the promise itself to its caller.
func isInsideAsyncFunction(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			return hasAsyncModifier(current)
		}
	}
	return false
}

func isEmptyValue(context *rule.Context, expression *ast.Node) bool {
	expressionType := context.Checker.GetTypeAtLocation(expression)
	awaited := expressionType
	if isInsideAsyncFunction(expression) {
		if unwrapped := context.Checker.LoadwiseGetAwaitedType(expressionType); unwrapped != nil {
			awaited = unwrapped
		}
	}
	return awaited.Flags()&emptyValueFlags != 0
}

// enclosingFunctionBody returns nil where TypeScript returns undefined.
func enclosingFunctionBody(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			if body := current.Body(); body != nil && body.Kind == ast.KindBlock {
				return body
			}
			return nil
		}
	}
	return nil
}

// A `finally` block that always returns or throws replaces whatever the try and catch blocks did.
func finallyAlwaysExits(statement *ast.Node) bool {
	finallyBlock := statement.AsTryStatement().FinallyBlock
	if finallyBlock == nil {
		return false
	}
	for _, inner := range tsx.Statements(finallyBlock) {
		if inner.Kind == ast.KindReturnStatement || inner.Kind == ast.KindThrowStatement {
			return true
		}
	}
	return false
}

// Whether nothing runs after the statement before the function ends: it closes its block, or the branch or try block
// that does.
func endsFunctionBody(statement *ast.Node, body *ast.Node) bool {
	current := statement
	for current != body {
		parent := tsx.Parent(current)
		if parent.Kind == ast.KindBlock && last(tsx.Statements(parent)) != current {
			return false
		}
		if parent.Kind == ast.KindTryStatement && (parent.AsTryStatement().FinallyBlock == current || finallyAlwaysExits(parent)) {
			return false
		}
		passesThrough := parent.Kind == ast.KindBlock || parent.Kind == ast.KindIfStatement || parent.Kind == ast.KindTryStatement ||
			parent.Kind == ast.KindCatchClause
		if !passesThrough {
			return false
		}
		current = parent
	}
	return true
}

func isEmptyTypeNode(node *ast.Node, unwrapPromise bool) bool {
	if node.Kind == ast.KindUndefinedKeyword || node.Kind == ast.KindVoidKeyword {
		return true
	}
	if node.Kind == ast.KindParenthesizedType {
		return isEmptyTypeNode(node.Type(), unwrapPromise)
	}
	if node.Kind == ast.KindUnionType {
		for _, member := range node.AsUnionTypeNode().Types.Nodes {
			if isEmptyTypeNode(member, unwrapPromise) {
				return true
			}
		}
		return false
	}
	if !unwrapPromise || node.Kind != ast.KindTypeReference || !isIdentifierNamed(node.AsTypeReferenceNode().TypeName, "Promise") {
		return false
	}
	typeArguments := node.TypeArguments()
	return len(typeArguments) == 1 && isEmptyTypeNode(typeArguments[0], true)
}

// A declared return type such as `Label | undefined` says falling off the end is the intended "no value" result.
// The annotation is read as written first: an unresolved `Label` makes the whole union `any`.
func declaredReturnAdmitsUndefined(context *rule.Context, statement *ast.Node) bool {
	owner := tsx.FindAncestor(tsx.Parent(statement), ast.IsFunctionLike)
	if owner == nil || tsx.DeclaredType(owner) == nil {
		return false
	}
	ownerType := tsx.DeclaredType(owner)
	if isEmptyTypeNode(ownerType, hasAsyncModifier(owner)) {
		return true
	}
	declared := context.Checker.GetTypeAtLocation(ownerType)
	returned := declared
	if hasAsyncModifier(owner) {
		if awaited := context.Checker.LoadwiseGetAwaitedType(declared); awaited != nil {
			returned = awaited
		}
	}
	admitsEmpty := func(candidate *checker.Type) bool {
		return candidate.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsVoid) != 0
	}
	if admitsEmpty(returned) {
		return true
	}
	if !returned.IsUnion() {
		return false
	}
	for _, member := range returned.Types() {
		if admitsEmpty(member) {
			return true
		}
	}
	return false
}

// The switch can be the last thing the function runs, so a value that matches no case leaves the function without a
// return value.
func fallsOffFunctionEnd(context *rule.Context, statement *ast.Node) bool {
	body := enclosingFunctionBody(statement)
	return body != nil &&
		endsFunctionBody(statement, body) &&
		returnsValueWithin(context, statement) &&
		!declaredReturnAdmitsUndefined(context, statement)
}

func isPlainAssignment(node *ast.Node) bool {
	return node.Kind == ast.KindBinaryExpression && binaryOperator(node) == ast.KindEqualsToken
}

// The variable declarations an assignment target writes, including those inside destructuring patterns and wrappers
// such as `(value)` or `value!`.
func assignedDeclarations(context *rule.Context, written *ast.Node) []*ast.Node {
	target := sharedmisc.UnwrapExpression(written)
	switch {
	case target.Kind == ast.KindIdentifier:
		if symbol := context.Checker.GetSymbolAtLocation(target); symbol != nil && symbol.ValueDeclaration != nil {
			return []*ast.Node{symbol.ValueDeclaration}
		}
		return nil
	case target.Kind == ast.KindShorthandPropertyAssignment:
		if symbol := context.Checker.GetShorthandAssignmentValueSymbol(target); symbol != nil && symbol.ValueDeclaration != nil {
			return []*ast.Node{symbol.ValueDeclaration}
		}
		return nil
	case target.Kind == ast.KindPropertyAssignment:
		return assignedDeclarations(context, tsx.Unreparse(target.Initializer()))
	case target.Kind == ast.KindSpreadAssignment || target.Kind == ast.KindSpreadElement:
		return assignedDeclarations(context, expressionOf(target))
	case isPlainAssignment(target):
		return assignedDeclarations(context, binaryLeft(target))
	case target.Kind == ast.KindObjectLiteralExpression:
		var declarations []*ast.Node
		for _, property := range target.AsObjectLiteralExpression().Properties.Nodes {
			declarations = append(declarations, assignedDeclarations(context, property)...)
		}
		return declarations
	case target.Kind == ast.KindArrayLiteralExpression:
		var declarations []*ast.Node
		for _, element := range target.AsArrayLiteralExpression().Elements.Nodes {
			declarations = append(declarations, assignedDeclarations(context, element)...)
		}
		return declarations
	}
	return nil
}

func assignedWithin(context *rule.Context, statement *ast.Node) *jskit.Set[*ast.Node] {
	declarations := jskit.NewSet[*ast.Node]()
	walkNodes(statement.AsSwitchStatement().CaseBlock, func(node *ast.Node) bool {
		if !isPlainAssignment(node) {
			return false
		}
		for _, declaration := range assignedDeclarations(context, binaryLeft(node)) {
			declarations.Add(declaration)
		}
		return false
	})
	return declarations
}

// Kinds are read when called: the native compiler numbers them differently and is selected after this module loads.
func isConditionalFlow(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindIfStatement, ast.KindConditionalExpression, ast.KindForStatement, ast.KindForInStatement,
		ast.KindForOfStatement, ast.KindWhileStatement, ast.KindDoStatement, ast.KindCaseClause, ast.KindDefaultClause,
		ast.KindTryStatement, ast.KindCatchClause:
		return true
	}
	return false
}

func isShortCircuit(node *ast.Node) bool {
	kind := binaryOperator(node)
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken
}

// The condition of an `if` or a ternary is evaluated on every path; only its branches are conditional.
func isConditionOf(statement *ast.Node, child *ast.Node) bool {
	if statement.Kind == ast.KindIfStatement {
		return expressionOf(statement) == child
	}
	return statement.Kind == ast.KindConditionalExpression && tsx.Unreparse(statement.AsConditionalExpression().Condition) == child
}

// A default of an immediately called function runs when no argument, spread or not, can reach its parameter.
func alwaysUsesDefault(parameter *ast.Node, child *ast.Node) bool {
	owner := tsx.Parent(parameter)
	if tsx.Unreparse(parameter.Initializer()) != child || (owner.Kind != ast.KindArrowFunction && owner.Kind != ast.KindFunctionExpression) {
		return false
	}
	invocation := tsx.FindAncestor(tsx.Parent(owner), func(candidate *ast.Node) bool { return candidate.Kind == ast.KindCallExpression })
	if invocation == nil || inlineFunction(expressionOf(invocation)) != owner {
		return false
	}
	// An explicit `this` parameter comes first and takes no argument.
	parameters := tsx.Parameters(owner)
	first := elementAt(parameters, 0)
	hasThisParameter := first != nil && isIdentifierNamed(first.Name(), "this")
	position := indexOf(parameters, parameter)
	if hasThisParameter {
		position--
	}
	arguments := tsx.Arguments(invocation)
	if len(arguments) > position {
		return false
	}
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return false
		}
	}
	return true
}

// Whether a node that runs with `root` (see forEachExecutedNode) runs on every path through it: not behind a branch,
// a loop, a short-circuit or a class.
func runsUnconditionally(node *ast.Node, root *ast.Node) bool {
	for current := node; current != root; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if ast.IsClassLike(parent) {
			return false
		}
		// A supplied argument can skip a default.
		if parent.Kind == ast.KindParameter && !alwaysUsesDefault(parent, current) {
			return false
		}
		// `use?.(argument)` evaluates its arguments only when `use` is there.
		if ast.IsOptionalChain(parent) && expressionOf(parent) != current {
			return false
		}
		if isConditionalFlow(parent) && !isConditionOf(parent, current) {
			return false
		}
		if parent.Kind == ast.KindBinaryExpression && binaryRight(parent) == current && isShortCircuit(parent) {
			return false
		}
	}
	return true
}

// `value = 1`, `(value) = 1` or `value! = 1`.
func isAssignmentTarget(identifier *ast.Node) bool {
	target := identifier
	for sharedmisc.UnwrapExpression(tsx.Parent(target)) == identifier {
		target = tsx.Parent(target)
	}
	parent := tsx.Parent(target)
	return isPlainAssignment(parent) && binaryLeft(parent) == target
}

// The declaration a read of the identifier resolves to. A declaration's own name is not a read, and a shorthand
// `{ value }` reads the variable `value` unless it sits in a destructuring target such as `({ value } = box)`. Nil
// where TypeScript returns undefined.
func readDeclaration(context *rule.Context, identifier *ast.Node) *ast.Node {
	parent := tsx.Parent(identifier)
	if parent.Kind == ast.KindVariableDeclaration && parent.Name() == identifier {
		return nil
	}
	if parent.Kind == ast.KindShorthandPropertyAssignment && parent.Name() == identifier {
		isDestructuringTarget := tsx.FindAncestor(parent, func(ancestor *ast.Node) bool {
			return isPlainAssignment(ancestor) && sharedcoreresource.Within(parent, binaryLeft(ancestor))
		})
		if isDestructuringTarget != nil {
			return nil
		}
		if symbol := context.Checker.GetShorthandAssignmentValueSymbol(parent); symbol != nil {
			return symbol.ValueDeclaration
		}
		return nil
	}
	if symbol := context.Checker.GetSymbolAtLocation(identifier); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}

// The arrow or non-generator function expression a callee spells out; nil where TypeScript returns undefined.
func inlineFunction(callee *ast.Node) *ast.Node {
	target := sharedmisc.UnwrapExpression(callee)
	if target.Kind == ast.KindArrowFunction || (target.Kind == ast.KindFunctionExpression && target.AsFunctionExpression().AsteriskToken == nil) {
		return target
	}
	return nil
}

func invokedFunction(node *ast.Node) *ast.Node {
	if node.Kind != ast.KindCallExpression {
		return nil
	}
	return inlineFunction(expressionOf(node))
}

// A return leaves an invoked function; so does a throw from an async one, which only rejects its promise.
func leavesFunction(node *ast.Node, owner *ast.Node) bool {
	return node.Kind == ast.KindReturnStatement || (node.Kind == ast.KindThrowStatement && hasAsyncModifier(owner))
}

func mayExit(statement *ast.Node, invoked *ast.Node) bool {
	exits := false
	walkNodes(statement, func(node *ast.Node) bool {
		if !exits {
			exits = leavesFunction(node, invoked) && tsx.FindAncestor(node, ast.IsFunctionLike) == invoked
		}
		return false
	})
	return exits
}

// How a statement of an invoked function leaves the variable: every path through it assigns, some path can leave the
// function without assigning, or execution may reach the next statement still unassigned.
type pathOutcome string

const (
	outcomeAssigns   pathOutcome = "assigns"
	outcomeExits     pathOutcome = "exits"
	outcomeContinues pathOutcome = "continues"
)

func branchOutcome(statement *ast.Node, invoked *ast.Node, assigns func(root *ast.Node) bool) pathOutcome {
	ifStatement := statement.AsIfStatement()
	if assigns(tsx.Unreparse(ifStatement.Expression)) {
		return outcomeAssigns
	}
	whenTrue := statementOutcome(ifStatement.ThenStatement, invoked, assigns)
	whenFalse := outcomeContinues
	if ifStatement.ElseStatement != nil {
		whenFalse = statementOutcome(ifStatement.ElseStatement, invoked, assigns)
	}
	if whenTrue == outcomeExits || whenFalse == outcomeExits {
		return outcomeExits
	}
	if whenTrue == whenFalse {
		return whenTrue
	}
	return outcomeContinues
}

func statementOutcome(statement *ast.Node, invoked *ast.Node, assigns func(root *ast.Node) bool) pathOutcome {
	switch statement.Kind {
	case ast.KindBlock:
		return sequenceOutcome(tsx.Statements(statement), invoked, assigns)
	case ast.KindExpressionStatement:
		if assigns(expressionOf(statement)) {
			return outcomeAssigns
		}
		return outcomeContinues
	case ast.KindVariableStatement:
		if assigns(statement.AsVariableStatement().DeclarationList) {
			return outcomeAssigns
		}
		return outcomeContinues
	case ast.KindReturnStatement:
		if expression := tsx.Unreparse(statement.Expression()); expression != nil && assigns(expression) {
			return outcomeAssigns
		}
		return outcomeExits
	case ast.KindThrowStatement:
		// A synchronous throw leaves the caller too, so no read follows that unassigned path.
		if leavesFunction(statement, invoked) {
			return outcomeExits
		}
		return outcomeAssigns
	case ast.KindIfStatement:
		return branchOutcome(statement, invoked, assigns)
	}
	if mayExit(statement, invoked) {
		return outcomeExits
	}
	return outcomeContinues
}

func sequenceOutcome(statements []*ast.Node, invoked *ast.Node, assigns func(root *ast.Node) bool) pathOutcome {
	for _, statement := range statements {
		outcome := statementOutcome(statement, invoked, assigns)
		if outcome != outcomeContinues {
			return outcome
		}
	}
	return outcomeContinues
}

// Whether the node writes the declaration: an assignment, or a call of a function expression that assigns it on every
// path. `executed` holds what has run by the time the code after the enclosing statements does.
func writesDeclaration(context *rule.Context, node *ast.Node, declaration *ast.Node, executed map[*ast.Node]bool) bool {
	if isPlainAssignment(node) {
		for _, assigned := range assignedDeclarations(context, binaryLeft(node)) {
			if assigned == declaration {
				return true
			}
		}
		return false
	}
	invoked := invokedFunction(node)
	if invoked == nil {
		return false
	}
	assigns := func(root *ast.Node) bool {
		found := false
		walkNodes(root, func(inner *ast.Node) bool {
			if !found {
				found = executed[inner] &&
					tsx.FindAncestor(tsx.Parent(inner), ast.IsFunctionLike) == invoked &&
					runsUnconditionally(inner, root) &&
					writesDeclaration(context, inner, declaration, executed)
			}
			return false
		})
		return found
	}
	body := invoked.Body()
	if body.Kind != ast.KindBlock {
		return assigns(body)
	}
	return sequenceOutcome(tsx.Statements(body), invoked, assigns) == outcomeAssigns
}

// The assignments through which a candidate supplies the value: itself, or those a called function expression runs.
func suppliedBy(context *rule.Context, candidate *ast.Node, declaration *ast.Node, executed map[*ast.Node]bool) []*ast.Node {
	if !writesDeclaration(context, candidate, declaration, executed) {
		return nil
	}
	invoked := invokedFunction(candidate)
	if invoked == nil {
		return []*ast.Node{candidate}
	}
	var assignments []*ast.Node
	walkNodes(invoked.Body(), func(node *ast.Node) bool {
		if executed[node] && isPlainAssignment(node) && writesDeclaration(context, node, declaration, executed) {
			assignments = append(assignments, node)
		}
		return false
	})
	return assignments
}

// Source order, except that a call or `new` evaluates its arguments before the body of the function expression it runs.
func runsBefore(read *ast.Node, write *ast.Node) bool {
	shared := tsx.FindAncestor(read, func(ancestor *ast.Node) bool { return sharedcoreresource.Within(write, ancestor) })
	if shared != nil && (shared.Kind == ast.KindCallExpression || shared.Kind == ast.KindNewExpression) && inlineFunction(expressionOf(shared)) != nil {
		isReadInCallee := sharedcoreresource.Within(read, expressionOf(shared))
		if isReadInCallee != sharedcoreresource.Within(write, expressionOf(shared)) {
			return !isReadInCallee
		}
	}
	return read.End() <= write.Pos()
}

// `<p>{note}</p>`: React renders an undefined child as nothing, so reading the unset value there is the intended
// "show nothing" case.
func isRenderedJsxChild(identifier *ast.Node) bool {
	container := tsx.Parent(identifier)
	return container.Kind == ast.KindJsxExpression &&
		tsx.Unreparse(container.Expression()) == identifier &&
		(tsx.Parent(container).Kind == ast.KindJsxElement || tsx.Parent(container).Kind == ast.KindJsxFragment)
}

// Whether the declaration has no value of its own and the code after the switch reads it before any assignment outside
// the switch is sure to supply one.
func leavesUnsetValueRead(context *rule.Context, declaration *ast.Node, statement *ast.Node, body *ast.Node) bool {
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Name().Kind != ast.KindIdentifier || tsx.Unreparse(declaration.Initializer()) != nil {
		return false
	}
	if !sharedcoreresource.Within(declaration, body) {
		return false
	}
	// A type that admits undefined says the code already handles the unset case.
	declaredType := context.Checker.GetTypeAtLocation(declaration.Name())
	if declaredType.Flags()&undefinedAdmittingFlags != 0 || unionAdmitsUndefined(declaredType) {
		return false
	}
	var reads []*ast.Node
	executed := map[*ast.Node]bool{}
	var writeCandidates []*ast.Node
	firstExitEnds := map[*ast.Node]int{}
	caseBlock := statement.AsSwitchStatement().CaseBlock
	coresyntaxast.ForEachExecutedNode(body, func(node *ast.Node) {
		executed[node] = true
		owner := tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
		if _, seen := firstExitEnds[owner]; owner != nil && owner != tsx.Parent(body) && leavesFunction(node, owner) && !seen {
			firstExitEnds[owner] = node.End()
		}
		// An exit from an invoked function can skip what follows it while execution continues after the call.
		isSkippable := func() bool {
			if !runsUnconditionally(node, body) {
				return true
			}
			return tsx.FindAncestor(node, func(parent *ast.Node) bool {
				end, exited := firstExitEnds[parent]
				return exited && end <= node.Pos()
			}) != nil
		}
		mayWrite := isPlainAssignment(node) || invokedFunction(node) != nil
		if mayWrite && !sharedcoreresource.Within(node, caseBlock) && !isSkippable() {
			writeCandidates = append(writeCandidates, node)
		}
		if node.Kind != ast.KindIdentifier || context.Start(node) < statement.End() || isAssignmentTarget(node) {
			return
		}
		// `typeof value` in a type position names the variable without reading it.
		if tsx.FindAncestor(node, func(candidate *ast.Node) bool { return candidate.Kind == ast.KindTypeQuery }) != nil || isRenderedJsxChild(node) {
			return
		}
		if readDeclaration(context, node) == declaration && !isSkippable() {
			reads = append(reads, node)
		}
	})
	// Judged after the walk, which has by then collected everything a candidate call runs.
	var writes []*ast.Node
	for _, node := range writeCandidates {
		writes = append(writes, suppliedBy(context, node, declaration, executed)...)
	}
	for _, read := range reads {
		allBefore := true
		for _, write := range writes {
			if !runsBefore(read, write) {
				allBefore = false
				break
			}
		}
		if allBefore {
			return true
		}
	}
	return false
}

func firstUnsetVariable(context *rule.Context, statement *ast.Node) *ast.Node {
	body := enclosingFunctionBody(statement)
	if body == nil {
		return nil
	}
	for _, declaration := range assignedWithin(context, statement).Values() {
		if leavesUnsetValueRead(context, declaration, statement, body) {
			return declaration
		}
	}
	return nil
}

// directArgumentValue returns nil where TypeScript returns undefined; an empty property is the omitted one.
func directArgumentValue(call *ast.Node, index int, property string) *ast.Node {
	if call.Kind != ast.KindCallExpression {
		return nil
	}
	arguments := tsx.Arguments(call)
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return nil
		}
	}
	var argument *ast.Node
	if entry := elementAt(arguments, index); entry != nil {
		argument = sharedmisc.UnwrapExpression(entry)
	}
	if argument == nil || property == "" {
		return argument
	}
	if argument.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	properties := argument.AsObjectLiteralExpression().Properties.Nodes
	for _, entry := range properties {
		if entry.Kind != ast.KindPropertyAssignment && entry.Kind != ast.KindShorthandPropertyAssignment {
			return nil
		}
	}
	for position := len(properties) - 1; position >= 0; position-- {
		entry := properties[position]
		name, ok := coresyntaxast.StaticPropertyName(entry.Name(), nil)
		if !ok {
			return nil
		}
		if name == property {
			if entry.Kind == ast.KindPropertyAssignment {
				return tsx.Unreparse(entry.Initializer())
			}
			return entry.Name()
		}
	}
	return nil
}

func isUnescapedCollection(context *rule.Context, reference *ast.Node, declaration *ast.Node) bool {
	source := ast.GetSourceFileOfNode(reference)
	if ast.GetSourceFileOfNode(declaration) != source {
		return false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if statement.Kind == ast.KindVariableStatement && statement.Modifiers() != nil {
		for _, modifier := range statement.Modifiers().Nodes {
			if modifier.Kind == ast.KindExportKeyword {
				return false
			}
		}
	}
	escaped := false
	walkNodes(source.AsNode(), func(node *ast.Node) bool {
		if escaped || node.Kind != ast.KindIdentifier || node == reference || node.Text() != reference.Text() {
			return false
		}
		parent := tsx.Parent(node)
		if parent.Kind == ast.KindExportSpecifier {
			exported := parent.AsExportSpecifier().PropertyName
			if exported == nil {
				exported = parent.Name()
			}
			if exported == node {
				escaped = true
				return false
			}
		}
		escaped = readDeclaration(context, node) == declaration
		return false
	})
	return !escaped
}

// The declaration an imported binding names. Another module's `const list: readonly Member[]` cannot be changed
// through the import without a cast, so its literal elements are all the loop can yield. Nil where TypeScript returns
// undefined.
func importedDeclaration(context *rule.Context, identifier *ast.Node) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.Flags&ast.SymbolFlagsAlias == 0 {
		return nil
	}
	declaration := context.Checker.GetAliasedSymbol(symbol).ValueDeclaration
	if declaration != nil && ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(identifier) {
		return declaration
	}
	return nil
}

// iterationArgumentValues returns nil where TypeScript returns undefined.
func iterationArgumentValues(context *rule.Context, value *ast.Node) []*ast.Node {
	identifier := sharedmisc.UnwrapExpression(value)
	if identifier.Kind != ast.KindIdentifier {
		return nil
	}
	declaration := readDeclaration(context, identifier)
	if declaration == nil || declaration.Kind != ast.KindVariableDeclaration || tsx.Parent(declaration).Kind != ast.KindVariableDeclarationList {
		return nil
	}
	bindings := tsx.Parent(declaration)
	loop := tsx.Parent(bindings)
	if bindings.Flags&ast.NodeFlagsConst == 0 || loop.Kind != ast.KindForOfStatement || tsx.Unreparse(loop.Initializer()) != bindings {
		return nil
	}
	collection := sharedmisc.UnwrapExpression(expressionOf(loop))
	if collection.Kind == ast.KindIdentifier {
		imported := importedDeclaration(context, collection)
		declared := imported
		if declared == nil {
			declared = readDeclaration(context, collection)
		}
		if declared == nil || declared.Kind != ast.KindVariableDeclaration || tsx.Unreparse(declared.Initializer()) == nil ||
			tsx.Parent(declared).Kind != ast.KindVariableDeclarationList || tsx.Parent(declared).Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		declaredTypeNode := tsx.DeclaredType(declared)
		if declaredTypeNode == nil || declaredTypeNode.Kind != ast.KindTypeOperator ||
			declaredTypeNode.AsTypeOperatorNode().Operator != ast.KindReadonlyKeyword ||
			(imported == nil && !isUnescapedCollection(context, collection, declared)) {
			return nil
		}
		collection = sharedmisc.UnwrapExpression(tsx.Unreparse(declared.Initializer()))
	}
	if collection.Kind != ast.KindArrayLiteralExpression || len(collection.AsArrayLiteralExpression().Elements.Nodes) == 0 {
		return nil
	}
	elements := collection.AsArrayLiteralExpression().Elements.Nodes
	for _, element := range elements {
		if !ast.IsStringLiteralLike(element) && element.Kind != ast.KindNumericLiteral {
			return nil
		}
	}
	return elements
}

// reachableMembers returns nil where TypeScript returns undefined.
func reachableMembers(context *rule.Context, statement *ast.Node) map[string]bool {
	owner := tsx.FindAncestor(statement, ast.IsFunctionLike)
	if owner == nil || owner.Kind != ast.KindFunctionDeclaration || owner.Name() == nil || owner.Body() == nil {
		return nil
	}
	if tsx.Parent(owner).Kind != ast.KindSourceFile {
		return nil
	}
	if owner.Modifiers() != nil {
		for _, modifier := range owner.Modifiers().Nodes {
			if modifier.Kind == ast.KindExportKeyword || modifier.Kind == ast.KindDefaultKeyword {
				return nil
			}
		}
	}
	name := owner.Name()
	body := owner.Body()
	sourceStatements := tsx.Statements(context.File.AsNode())
	// File-local declarations in a script may have callers elsewhere. A named re-export also exposes the function.
	hasModuleSyntax := false
	for _, node := range sourceStatements {
		if node.Kind == ast.KindImportDeclaration || node.Kind == ast.KindExportDeclaration || hasExportModifier(node) {
			hasModuleSyntax = true
			break
		}
	}
	if !hasModuleSyntax {
		return nil
	}
	for _, node := range sourceStatements {
		if node.Kind != ast.KindExportDeclaration {
			continue
		}
		declaration := node.AsExportDeclaration()
		if declaration.ModuleSpecifier != nil || declaration.ExportClause == nil || declaration.ExportClause.Kind != ast.KindNamedExports {
			continue
		}
		for _, element := range declaration.ExportClause.AsNamedExports().Elements.Nodes {
			exported := element.AsExportSpecifier().PropertyName
			if exported == nil {
				exported = element.Name()
			}
			if exported.Text() == name.Text() {
				return nil
			}
		}
	}

	expression := sharedmisc.UnwrapExpression(expressionOf(statement))
	property := ""
	receiver := expression
	if expression.Kind == ast.KindPropertyAccessExpression {
		property = expression.Name().Text()
		receiver = sharedmisc.UnwrapExpression(expressionOf(expression))
	}
	if receiver.Kind != ast.KindIdentifier {
		return nil
	}
	parameter := readDeclaration(context, receiver)
	parameters := tsx.Parameters(owner)
	runtimeStart := 0
	if first := elementAt(parameters, 0); first != nil && isIdentifierNamed(first.Name(), "this") {
		runtimeStart = 1
	}
	declarationIndex := -1
	for position, candidate := range parameters {
		if candidate == parameter && candidate.AsParameterDeclaration().DotDotDotToken == nil {
			declarationIndex = position
			break
		}
	}
	if declarationIndex < runtimeStart {
		return nil
	}
	index := declarationIndex - runtimeStart
	// Outside a loop, a case runs after the switched value was read, so what it does with the receiver cannot change it.
	isLooped := ast.FindAncestorOrQuit(statement, func(node *ast.Node) ast.FindAncestorResult {
		if node == body {
			return ast.FindAncestorQuit
		}
		return ast.ToFindAncestorResult(ast.IsIterationStatement(node, false))
	}) != nil
	caseBlock := statement.AsSwitchStatement().CaseBlock
	runsAfterRead := func(node *ast.Node) bool { return !isLooped && sharedcoreresource.Within(node, caseBlock) }
	keys := map[string]bool{}
	unproven := false
	walkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if unproven || node.Kind != ast.KindIdentifier || node == name || node == receiver {
			return false
		}
		if node.Text() == receiver.Text() &&
			sharedcoreresource.Within(node, body) &&
			!runsAfterRead(node) &&
			readDeclaration(context, node) == parameter {
			var accessed *ast.Node
			if parent := tsx.Parent(node); parent.Kind == ast.KindPropertyAccessExpression && expressionOf(parent) == node {
				accessed = parent
			}
			if ast.IsAssignmentTarget(node) ||
				(property != "" && (accessed == nil || ast.IsAssignmentTarget(accessed) || tsx.Parent(accessed).Kind == ast.KindDeleteExpression)) {
				unproven = true
			}
		}
		if node.Text() != name.Text() || readDeclaration(context, node) != owner {
			return false
		}
		call := tsx.Parent(node)
		var value *ast.Node
		if call.Kind == ast.KindCallExpression && expressionOf(call) == node {
			value = directArgumentValue(call, index, property)
		}
		if value == nil {
			unproven = true
			return false
		}
		actuals := iterationArgumentValues(context, value)
		if actuals == nil {
			actuals = []*ast.Node{value}
		}
		for _, actual := range actuals {
			actualType := context.Checker.GetTypeAtLocation(actual)
			var members []*literalMemberValue
			if single := literalMember(actualType); single != nil {
				members = []*literalMemberValue{single}
			} else {
				members = literalMembers(actualType)
			}
			if members == nil || (actualType.IsUnion() && len(actualType.Types()) != len(members)) {
				unproven = true
				return false
			}
			for _, member := range members {
				keys[member.key] = true
			}
		}
		return false
	})
	if !unproven && len(keys) > 0 {
		return keys
	}
	return nil
}

// hasExportModifier is `ts.canHaveModifiers(node) && ts.getModifiers(node)?.some(export)`.
func hasExportModifier(node *ast.Node) bool {
	if !ast.CanHaveModifiers(node) || node.Modifiers() == nil {
		return false
	}
	for _, modifier := range node.Modifiers().Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// checkSwitch returns nil where TypeScript returns undefined.
func checkSwitch(context *rule.Context, statement *ast.Node, file string) *rule.Finding {
	clauses := statement.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	for _, clause := range clauses {
		if clause.Kind == ast.KindDefaultClause {
			return nil
		}
	}
	members := literalMembers(context.Checker.GetTypeAtLocation(expressionOf(statement)))
	if members == nil {
		return nil
	}
	covered := coveredKeys(context, statement)
	if covered == nil || len(statementsOf(clauses)) == 0 {
		return nil
	}
	var uncovered []*literalMemberValue
	for _, member := range members {
		if !covered[member.key] {
			uncovered = append(uncovered, member)
		}
	}
	if len(uncovered) == 0 {
		return nil
	}
	var unset *ast.Node
	if !fallsOffFunctionEnd(context, statement) {
		unset = firstUnsetVariable(context, statement)
		if unset == nil {
			return nil
		}
	}
	reachable := reachableMembers(context, statement)
	var missing []*literalMemberValue
	for _, member := range uncovered {
		if reachable == nil || reachable[member.key] {
			missing = append(missing, member)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if len(missing) > 1 {
		switch missing[0].sortValue.(type) {
		case string:
			sortMissingCases(missing, jskit.CompareStrings)
		case jsnum.Number:
			sortMissingCases(missing, cmp.Compare[jsnum.Number])
		}
	}
	line, character := tsx.ECMALineAndCharacter(context.File, context.Start(statement))
	labels := make([]string, 0, len(missing))
	for _, member := range missing {
		labels = append(labels, member.label)
	}
	finding := rule.NewFinding(file, line+1, character+1, "switch-not-exhaustive",
		"This switch has no case for "+strings.Join(labels, ", ")+" and no default, so that value leaves the result undefined. Add the missing cases, or a default that throws.")
	if unset != nil && passesUnsetSwitchResult(context, statement, unset, missing) {
		finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.UnsetSwitchResult)
	}
	return finding
}

// CheckSwitchExhaustive is checkSwitchExhaustive; sourceFile and the checker come from context.
func CheckSwitchExhaustive(context *rule.Context, file string) []*rule.Finding {
	if !strings.Contains(context.Text, "switch") || sharedcoreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	walkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if node.Kind != ast.KindSwitchStatement {
			return false
		}
		if finding := checkSwitch(context, node, file); finding != nil {
			findings = append(findings, finding)
		}
		return false
	})
	return findings
}
