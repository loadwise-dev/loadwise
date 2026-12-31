// Where a Sequelize read result ends up, for sequelize-missing-raw: returned or serialized directly,
// nested in a returned or serialized literal, through a const alias, an indexed element, a `.map`
// projection or a `.then` callback. Any other use that could need a model instance keeps the rule quiet.
package requestwebhook

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type ProjectionEvidence struct {
	Checker     *checker.Checker
	IsAttribute func(name string) bool
}

const arrayRead = "findAll"
const countedRead = "findAndCountAll"

// An element of a findAll result is one instance, like a findOne result.
const singleRead = "findOne"
const mapMethod = "map"

// Promise methods whose callback result becomes the value of the call.
var chainedResultMethods = map[string]bool{"then": true, "catch": true}

// Promise and array methods whose callback result flows back into the calling expression.
var resultCallbackMethods = map[string]bool{
	"then":    true,
	"catch":   true,
	"finally": true,
	"map":     true,
	"flatMap": true,
	"filter":  true,
	"find":    true,
	"reduce":  true,
	"some":    true,
	"every":   true,
	"forEach": true,
}

// `res.status(201).json(rows)` and `reply.code(200).send(rows)`: response setters that return the response for
// chaining.
var sequelizeRawOutputChainedResponseSetters = map[string]bool{"status": true, "code": true, "type": true, "header": true, "set": true}

// Instance members that raw rows lack, so a projection reading them would change its output.
var instanceOnlyMembers = map[string]bool{
	"dataValues":  true,
	"isNewRecord": true,
	"sequelize":   true,
	"constructor": true,
	"save":        true,
	"destroy":     true,
	"reload":      true,
	"update":      true,
}

const maxFollowDepth = 8

// `res.status(200).json(value)`: the response receiver reached through chained setters.
func isChainedResponseSerialization(node *ast.Node, argument *ast.Node) bool {
	if !ast.IsCallExpression(node) || !isArgumentOf(node, argument) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !serializationMethods[callee.Name().Text()] {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	chained := false
	for ast.IsCallExpression(receiver) {
		setter := sharedmisc.UnwrapExpression(receiver.Expression())
		if !ast.IsPropertyAccessExpression(setter) || !sequelizeRawOutputChainedResponseSetters[setter.Name().Text()] {
			return false
		}
		receiver = sharedmisc.UnwrapExpression(setter.Expression())
		chained = true
	}
	return chained && ast.IsIdentifier(receiver) && responseReceivers.Test(receiver.Text())
}

// The node that is returned or serialized when `node` is, or is part of an object or array literal that
// is: `res.json({ users })` or `return [first, second]`. A spread copies instance internals, so it ends
// the walk. Returns nil where the TypeScript returns undefined.
func outputContainer(node *ast.Node) *ast.Node {
	if IsDirectReadReturnOrSerialize(node) {
		return node
	}
	parent := tsx.Parent(node)
	if parent != nil && isChainedResponseSerialization(parent, node) {
		return node
	}
	var literal *ast.Node
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
		literal = tsx.Parent(parent)
	} else if ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == node {
		literal = tsx.Parent(parent)
	} else if ast.IsArrayLiteralExpression(parent) {
		literal = parent
	}
	if literal == nil {
		return nil
	}
	return outputContainer(sharedmisc.OutermostExpression(literal))
}

func isReturnPosition(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	return (ast.IsReturnStatement(parent) && tsx.Unreparse(parent.Expression()) == reference) ||
		(ast.IsArrowFunction(parent) && parent.Body() == reference)
}

// The promise or array method call that receives the function returning `node`, if any; ok is false where the
// TypeScript returns undefined.
func resultCallbackCall(node *ast.Node) (call *ast.Node, method string, ok bool) {
	enclosing := tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
	if enclosing == nil || !(ast.IsArrowFunction(enclosing) || ast.IsFunctionExpression(enclosing)) {
		return nil, "", false
	}
	call = tsx.Parent(enclosing)
	if !ast.IsCallExpression(call) || !isArgumentOf(call, enclosing) {
		return nil, "", false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !resultCallbackMethods[callee.Name().Text()] {
		return nil, "", false
	}
	return call, callee.Name().Text(), true
}

// The expression a promise chain hands on: the call itself, outside `await` and type wrappers.
func settledValue(call *ast.Node) *ast.Node {
	outer := sharedmisc.OutermostExpression(call)
	for ast.IsAwaitExpression(tsx.Parent(outer)) {
		outer = sharedmisc.OutermostExpression(tsx.Parent(outer))
	}
	return outer
}

func resultScope(node *ast.Node) *ast.Node {
	if scope := tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike); scope != nil {
		return scope
	}
	return ast.GetSourceFileOfNode(node).AsNode()
}

func isReturnedClosure(scope *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(scope) && !ast.IsFunctionExpression(scope) && !ast.IsFunctionDeclaration(scope) {
		return false
	}
	enclosing := tsx.FindAncestor(tsx.Parent(scope), ast.IsFunctionLike)
	if enclosing == nil {
		return false
	}
	var symbol *ast.Symbol
	if ast.IsFunctionDeclaration(scope) && scope.Name() != nil {
		symbol = typeChecker.GetSymbolAtLocation(scope.Name())
	}

	// returnsValue: depth starts at 0.
	var returnsValue func(expression *ast.Node, depth int) bool
	returnsValue = func(expression *ast.Node, depth int) bool {
		value := sharedmisc.UnwrapExpression(expression)
		if value == scope {
			return true
		}
		if depth >= maxFollowDepth {
			return false
		}
		if ast.IsConditionalExpression(value) {
			conditional := value.AsConditionalExpression()
			return returnsValue(conditional.WhenTrue, depth+1) || returnsValue(conditional.WhenFalse, depth+1)
		}
		if !ast.IsIdentifier(value) {
			return false
		}
		if symbol != nil && typeChecker.GetSymbolAtLocation(value) == symbol {
			return true
		}
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		return initializer != nil && returnsValue(initializer, depth+1)
	}

	var returnsClosure func(node *ast.Node) bool
	returnsClosure = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			return returnsValue(node.Expression(), 0)
		}
		return tsx.ForEachChildUntil(node, returnsClosure)
	}

	if ast.IsArrowFunction(enclosing) && !ast.IsBlock(enclosing.Body()) {
		return returnsValue(enclosing.Body(), 0)
	}
	body := enclosing.Body()
	return body != nil && returnsClosure(body)
}

// A result returned from a `.then` or `.catch` callback becomes the chain's value, which is followed;
// one returned from an array callback, `.finally` or `forEach` goes back to code this rule does not
// follow. Scoped returns retain the original read's function boundary through aliases and callbacks.
func containerVerdict(container *ast.Node, method string, evidence ProjectionEvidence, depth int, scope *ast.Node) ResultUseVerdict {
	if !isReturnPosition(container) {
		return ResultUseVerdictOutput
	}
	callbackCall, callbackMethod, ok := resultCallbackCall(container)
	if !ok {
		if resultScope(container) == scope && !isReturnedClosure(scope, evidence.Checker) {
			return ResultUseVerdictOutput
		}
		return ResultUseVerdictUnsafe
	}
	if !chainedResultMethods[callbackMethod] {
		return ResultUseVerdictUnsafe
	}
	chainScope := scope
	if resultScope(container) == scope {
		chainScope = resultScope(callbackCall)
	}
	if ReadReachesOutput(settledValue(callbackCall), method, evidence, depth+1, chainScope) {
		return ResultUseVerdictOutput
	}
	return ResultUseVerdictUnsafe
}

// `const copy = users`: a const alias of the whole result or of one element. Returns nil where the TypeScript returns
// undefined.
func constAlias(value *ast.Node) *ast.Node {
	declaration := InitializedVariable(value)
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	list := tsx.Parent(declaration)
	if ast.IsVariableDeclarationList(list) && coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) {
		return declaration
	}
	return nil
}

func isPlainFieldRead(reference *ast.Node, evidence ProjectionEvidence) bool {
	typeChecker := evidence.Checker
	access := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != reference {
		return false
	}
	field := access.Name().Text()
	if !evidence.IsAttribute(field) || instanceOnlyMembers[field] || strings.HasPrefix(field, "_") {
		return false
	}
	accessType := typeChecker.GetTypeAtLocation(access)
	if len(typeChecker.GetCallSignatures(accessType)) > 0 {
		return false
	}
	if accessType.IsUnion() {
		for _, member := range accessType.Types() {
			if len(typeChecker.GetCallSignatures(member)) > 0 {
				return false
			}
		}
	}
	member := sharedmisc.OutermostExpression(access)
	consumer := tsx.Parent(member)
	return !ast.IsAssignmentTarget(member) &&
		!ast.IsDeleteExpression(consumer) &&
		!(ast.IsCallExpression(consumer) && tsx.Unreparse(consumer.Expression()) == member)
}

func fallbackVerdict(value *ast.Node, evidence ProjectionEvidence, depth int, scope *ast.Node) ResultUseVerdict {
	if depth > maxFollowDepth {
		return ResultUseVerdictUnsafe
	}
	if container := outputContainer(value); container != nil {
		return containerVerdict(container, singleRead, evidence, depth, scope)
	}
	if isPlainFieldRead(value, evidence) {
		if fieldOutput := outputContainer(sharedmisc.OutermostExpression(tsx.Parent(value))); fieldOutput != nil {
			return containerVerdict(fieldOutput, singleRead, evidence, depth, scope)
		}
		return ResultUseVerdictSafe
	}
	if ast.IsExpressionStatement(tsx.Parent(value)) || IsSafeTruthinessCheck(value, tsx.Parent(value)) {
		return ResultUseVerdictSafe
	}
	alias := constAlias(value)
	if alias == nil {
		return ResultUseVerdictUnsafe
	}
	references := requestnode.BindingUses(alias, evidence.Checker)
	uses := append([]*ast.Node{}, references...)
	for _, shorthand := range ShorthandUses(alias, evidence.Checker) {
		uses = append(uses, shorthand.Name())
	}
	output := false
	for _, use := range uses {
		verdict := fallbackVerdict(sharedmisc.OutermostExpression(use), evidence, depth+1, scope)
		if verdict == ResultUseVerdictUnsafe {
			return verdict
		}
		if verdict == ResultUseVerdictOutput {
			output = true
		}
	}
	if output {
		return ResultUseVerdictOutput
	}
	return ResultUseVerdictSafe
}

// `const first = users[0]` that is itself output, `res.json(users[0])`, or an element handed to another
// binding or call, where instance methods may be used on it. Returns the empty verdict where the TypeScript returns
// undefined.
func elementVerdict(element *ast.Node, evidence ProjectionEvidence, depth int, scope *ast.Node) ResultUseVerdict {
	value := element
	for {
		parent := tsx.Parent(value)
		if !(ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken &&
			tsx.Unreparse(parent.AsBinaryExpression().Left) == value) {
			break
		}
		value = sharedmisc.OutermostExpression(parent)
	}
	if container := outputContainer(value); container != nil {
		return containerVerdict(container, singleRead, evidence, depth, scope)
	}
	if value != element {
		return fallbackVerdict(value, evidence, depth, scope)
	}
	if alias := constAlias(element); alias != nil {
		if bindingReachesOutput(alias, singleRead, evidence, depth+1, scope) {
			return ResultUseVerdictOutput
		}
		return ResultUseVerdictUnsafe
	}
	consumer := tsx.Parent(element)
	handedOn := ast.IsVariableDeclaration(consumer) ||
		(ast.IsBinaryExpression(consumer) &&
			consumer.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			tsx.Unreparse(consumer.AsBinaryExpression().Right) == element) ||
		(ast.IsCallExpression(consumer) && isArgumentOf(consumer, element))
	if handedOn {
		return ResultUseVerdictUnsafe
	}
	return ""
}

// `(user) => ({ id: user.id })`: one parameter read only through plain fields that raw rows also carry.
func readsOnlyRowFields(callback *ast.Node, evidence ProjectionEvidence) bool {
	typeChecker := evidence.Checker
	function := sharedmisc.UnwrapExpression(callback)
	if !ast.IsArrowFunction(function) || len(tsx.Parameters(function)) != 1 {
		return false
	}
	row := tsx.Parameters(function)[0]
	if !ast.IsIdentifier(row.Name()) || len(ShorthandUses(row, typeChecker)) > 0 {
		return false
	}
	for _, use := range requestnode.BindingUses(row, typeChecker) {
		if !isPlainFieldRead(sharedmisc.OutermostExpression(use), evidence) {
			return false
		}
	}
	return true
}

// `res.json(users.map((user) => ({ id: user.id })))`: a field projection of every row that is output. Returns the
// empty verdict where the TypeScript returns undefined.
func projectionVerdict(call *ast.Node, method string, evidence ProjectionEvidence, depth int, scope *ast.Node) ResultUseVerdict {
	arguments := tsx.Arguments(call)
	if len(arguments) != 1 || !readsOnlyRowFields(arguments[0], evidence) {
		return ""
	}
	container := outputContainer(sharedmisc.OutermostExpression(call))
	if container == nil {
		return ""
	}
	return containerVerdict(container, method, evidence, depth, scope)
}

// classifyUse returns the empty verdict where the TypeScript returns undefined.
func classifyUse(result *ast.Node, method string, evidence ProjectionEvidence, depth int, scope *ast.Node) ResultUseVerdict {
	if container := outputContainer(result); container != nil {
		return containerVerdict(container, method, evidence, depth, scope)
	}
	if alias := constAlias(result); alias != nil {
		if bindingReachesOutput(alias, method, evidence, depth+1, scope) {
			return ResultUseVerdictOutput
		}
		return ResultUseVerdictUnsafe
	}
	if method != arrayRead {
		return ""
	}
	access := tsx.Parent(result)
	if ast.IsElementAccessExpression(access) && tsx.Unreparse(access.Expression()) == result {
		return elementVerdict(sharedmisc.OutermostExpression(access), evidence, depth, scope)
	}
	call := tsx.Parent(access)
	if ast.IsPropertyAccessExpression(access) &&
		tsx.Unreparse(access.Expression()) == result &&
		access.Name().Text() == mapMethod &&
		ast.IsCallExpression(call) &&
		tsx.Unreparse(call.Expression()) == access {
		return projectionVerdict(call, method, evidence, depth, scope)
	}
	return ""
}

// The shorthand properties of a file: nodes by name in source order, then by the declaration they read, resolved when
// the name is first asked for.
type fileShorthands struct {
	byName        map[string][]*ast.Node
	byDeclaration map[string]map[*ast.Node][]*ast.Node
}

var fileShorthandsKey = rule.NewKey[map[*ast.SourceFile]*fileShorthands]("requestwebhook.shorthands")

func shorthandsOf(file *ast.SourceFile, checkerAdapter *checker.Checker) *fileShorthands {
	files := fileShorthandsKey.InChecker(checkerAdapter, func() map[*ast.SourceFile]*fileShorthands {
		return map[*ast.SourceFile]*fileShorthands{}
	})
	shorthands := files[file]
	if shorthands == nil {
		shorthands = &fileShorthands{byName: map[string][]*ast.Node{}, byDeclaration: map[string]map[*ast.Node][]*ast.Node{}}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsShorthandPropertyAssignment(node) {
				name := node.Name().Text()
				shorthands.byName[name] = append(shorthands.byName[name], node)
			}
		})
		files[file] = shorthands
	}
	return shorthands
}

// `{ users }` names the property symbol, so the shorthand uses of a binding are found separately. binding is a
// VariableDeclaration or ParameterDeclaration; the result lists ShorthandPropertyAssignment nodes.
func ShorthandUses(binding *ast.Node, checkerAdapter *checker.Checker) []*ast.Node {
	if !ast.IsIdentifier(binding.Name()) {
		return []*ast.Node{}
	}
	name := binding.Name().Text()
	shorthands := shorthandsOf(ast.GetSourceFileOfNode(binding), checkerAdapter)
	uses := shorthands.byDeclaration[name]
	if uses == nil {
		uses = map[*ast.Node][]*ast.Node{}
		for _, node := range shorthands.byName[name] {
			if symbol := checkerAdapter.GetShorthandAssignmentValueSymbol(node); symbol != nil && len(symbol.Declarations) > 0 {
				uses[symbol.Declarations[0]] = append(uses[symbol.Declarations[0]], node)
			}
		}
		shorthands.byDeclaration[name] = uses
	}
	return uses[binding]
}

// A findAndCountAll result is `{ rows, count }`: reading its members could reach instance methods
// on the rows, so only the whole result returned or serialized counts.
func readsCountedResultMembers(binding *ast.Node, typeChecker *checker.Checker) bool {
	for _, use := range requestnode.BindingUses(binding, typeChecker) {
		reference := sharedmisc.OutermostExpression(use)
		parent := tsx.Parent(reference)
		if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) &&
			tsx.Unreparse(parent.Expression()) == reference {
			return true
		}
	}
	return false
}

func bindingReachesOutput(binding *ast.Node, method string, evidence ProjectionEvidence, depth int, scope *ast.Node) bool {
	typeChecker := evidence.Checker
	if depth > maxFollowDepth {
		return false
	}
	if method == countedRead && readsCountedResultMembers(binding, typeChecker) {
		return false
	}
	output := false
	for _, shorthand := range ShorthandUses(binding, typeChecker) {
		container := outputContainer(shorthand.Name())
		if container == nil || containerVerdict(container, method, evidence, depth, scope) != ResultUseVerdictOutput {
			return false
		}
		output = true
	}
	verdict := resultUseVerdict(binding, typeChecker, method == arrayRead, func(result *ast.Node) ResultUseVerdict {
		return classifyUse(result, method, evidence, depth, scope)
	})
	return verdict == ResultUseVerdictOutput || (verdict == ResultUseVerdictSafe && output)
}

// `User.findAll().then((users) => res.json(users))`: the callback parameter is the result. Returns nil where the
// TypeScript returns undefined.
func thenParameter(outer *ast.Node) *ast.Node {
	access := tsx.Parent(outer)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != outer || access.Name().Text() != "then" {
		return nil
	}
	call := tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return nil
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callback := sharedmisc.UnwrapExpression(arguments[0])
	if callback == nil || !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return nil
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) {
		return parameters[0]
	}
	return nil
}

// True when the read's value (outside `await` and type wrappers) is returned or serialized, and nothing
// on the way could need a model instance. depth defaults to 0; scope is nil when the caller passes none (the
// TypeScript default is resultScope(outer)).
func ReadReachesOutput(outer *ast.Node, method string, evidence ProjectionEvidence, depth int, scope *ast.Node) bool {
	if scope == nil {
		scope = resultScope(outer)
	}
	if depth > maxFollowDepth {
		return false
	}
	if container := outputContainer(outer); container != nil {
		return containerVerdict(container, method, evidence, depth, scope) == ResultUseVerdictOutput
	}
	binding := InitializedVariable(outer)
	if binding == nil {
		binding = thenParameter(outer)
	}
	return binding != nil && bindingReachesOutput(binding, method, evidence, depth, scope)
}
