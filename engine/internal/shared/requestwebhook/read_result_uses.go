// How a database read result is used after the query: returned, serialized into a response, or read
// field by field. Shared by mongoose-missing-lean and sequelize-missing-raw.
package requestwebhook

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var safeArrayMethods = map[string]bool{
	"map":         true,
	"filter":      true,
	"slice":       true,
	"forEach":     true,
	"find":        true,
	"some":        true,
	"every":       true,
	"reduce":      true,
	"reduceRight": true,
	"flatMap":     true,
	"concat":      true,
	"includes":    true,
	"indexOf":     true,
	"at":          true,
	"join":        true,
	"entries":     true,
	"keys":        true,
	"values":      true,
}
var serializationMethods = map[string]bool{"json": true, "send": true, "jsonp": true}
var chainedResponseSetters = map[string]bool{"status": true, "code": true, "type": true, "header": true, "set": true}
var responseReceivers = jsre.MustCompile(`^(?:res|response|reply|ctx|c|NextResponse|Response)$`, "")

// InitializedVariable returns nil where the TypeScript returns undefined.
func InitializedVariable(initializer *ast.Node) *ast.Node {
	parent := tsx.Parent(initializer)
	if parent != nil && ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == initializer {
		return parent
	}
	return nil
}

// responseRootIdentifier returns ok false where the TypeScript returns undefined.
func responseRootIdentifier(expression *ast.Node) (string, bool) {
	current := sharedmisc.UnwrapExpression(expression)
	for ast.IsCallExpression(current) {
		callee := sharedmisc.UnwrapExpression(current.Expression())
		if !ast.IsPropertyAccessExpression(callee) || !chainedResponseSetters[callee.Name().Text()] {
			return "", false
		}
		current = sharedmisc.UnwrapExpression(callee.Expression())
	}
	if ast.IsIdentifier(current) {
		return current.Text(), true
	}
	return "", false
}

func IsJsonSerializationCall(node *ast.Node, argNode *ast.Node) bool {
	if !ast.IsCallExpression(node) || !isArgumentOf(node, argNode) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	if ast.IsIdentifier(receiver) && receiver.Text() == "JSON" && callee.Name().Text() == "stringify" {
		return true
	}
	root, ok := responseRootIdentifier(callee.Expression())
	return serializationMethods[callee.Name().Text()] && ok && responseReceivers.Test(root)
}

// `ctx.body` (the response receiver's body property), as `root.body` so a later write through the same
// response is recognised. ok is false where the TypeScript returns undefined.
func responseBodyPath(access *ast.Node) (string, bool) {
	if access.Name().Text() != "body" {
		return "", false
	}
	root, ok := responseRootIdentifier(access.Expression())
	if !ok {
		return "", false
	}
	return root + ".body", true
}

// The member chain from `ctx.body` ends in a write, a delete, a call on it or a value it is stored in or
// passed to: any of those can change or escape the reference the assignment stored.
func writesOrEscapesBody(access *ast.Node) bool {
	end := sharedmisc.UnwrapExpression(access)
	for (ast.IsPropertyAccessExpression(tsx.Parent(end)) || ast.IsElementAccessExpression(tsx.Parent(end))) &&
		tsx.Unreparse(tsx.Parent(end).Expression()) == end {
		end = sharedmisc.UnwrapExpression(tsx.Parent(end))
	}
	holder := tsx.Parent(end)
	return ast.IsAssignmentTarget(end) ||
		ast.IsDeleteExpression(holder) ||
		(ast.IsVariableDeclaration(holder) && tsx.Unreparse(holder.Initializer()) == end) ||
		(ast.IsBinaryExpression(holder) && tsx.Unreparse(holder.AsBinaryExpression().Right) == end) ||
		(ast.IsCallExpression(holder) && isArgumentOf(holder, end))
}

// A later write through, or escape of, the same response body means the first assignment is not the
// value the framework serializes, so it is not evidence that the read result is the response.
func bodyChangedAfter(assignment *ast.Node, path string) bool {
	sourceFile := ast.GetSourceFileOfNode(assignment)
	scope := tsx.FindAncestor(tsx.Parent(assignment), ast.IsFunctionLike)
	if scope == nil {
		scope = sourceFile.AsNode()
	}
	changed := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if changed {
			return
		}
		if ast.IsPropertyAccessExpression(node) && tsx.Start(sourceFile, node) > assignment.End() {
			if bodyPath, ok := responseBodyPath(node); ok && bodyPath == path && writesOrEscapesBody(node) {
				changed = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return changed
}

// `ctx.body = result` (Koa) hands the result to the framework, which serializes it as the response.
func IsResponseBodyAssignment(parent *ast.Node, node *ast.Node) bool {
	if !ast.IsBinaryExpression(parent) || parent.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	if tsx.Unreparse(parent.AsBinaryExpression().Right) != node {
		return false
	}
	target := sharedmisc.UnwrapExpression(parent.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(target) {
		return false
	}
	path, ok := responseBodyPath(target)
	return ok && !bodyChangedAfter(parent, path)
}

func IsDirectReadReturnOrSerialize(outer *ast.Node) bool {
	parent := tsx.Parent(outer)
	if parent == nil {
		return false
	}
	if ast.IsReturnStatement(parent) && tsx.Unreparse(parent.Expression()) == outer {
		return true
	}
	if ast.IsArrowFunction(parent) && parent.Body() == outer {
		return true
	}
	if ast.IsExpression(outer) && IsJsonSerializationCall(parent, outer) {
		return true
	}
	return false
}

// Queues the project declarations that identifiers under `node` name, skipping files already checked. The
// TypeScript pushes onto the array it is given; Go appends to *queue.
func QueueReferencedDeclarations(node *ast.Node, checkerAdapter *checker.Checker, checkedFiles map[*ast.SourceFile]bool, queue *[]*ast.Node) {
	if ast.IsIdentifier(node) {
		for _, target := range perfanalysis.SymbolDeclarations(node, checkerAdapter) {
			targetFile := ast.GetSourceFileOfNode(target)
			if !targetFile.IsDeclarationFile && !checkedFiles[targetFile] {
				*queue = append(*queue, target)
			}
		}
		return
	}
	tsx.ForEachChild(node, func(child *ast.Node) {
		QueueReferencedDeclarations(child, checkerAdapter, checkedFiles, queue)
	})
}

// IsSafeTruthinessCheck: parent may be nil.
func IsSafeTruthinessCheck(result *ast.Node, parent *ast.Node) bool {
	if parent == nil {
		return false
	}
	if ast.IsIfStatement(parent) && tsx.Unreparse(parent.Expression()) == result {
		return true
	}
	if ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) == result {
		return true
	}
	if ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return true
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindAmpersandAmpersandToken && tsx.Unreparse(binary.Left) == result {
			return true
		}
		if operator == ast.KindEqualsEqualsToken ||
			operator == ast.KindExclamationEqualsToken ||
			operator == ast.KindEqualsEqualsEqualsToken ||
			operator == ast.KindExclamationEqualsEqualsToken {
			other := binary.Left
			if tsx.Unreparse(binary.Left) == result {
				other = binary.Right
			}
			unwrapped := sharedmisc.UnwrapExpression(other)
			return unwrapped.Kind == ast.KindNullKeyword || (ast.IsIdentifier(unwrapped) && unwrapped.Text() == "undefined")
		}
	}
	return false
}

// The object or array literal that holds `node`, when `node` is one of its elements. A literal does not
// copy a value, so an entity placed in one is still the loaded entity where the literal goes. Returns nil where the
// TypeScript returns undefined.
func enclosingLiteral(node *ast.Node) *ast.Node {
	current := node
	for {
		parent := tsx.Parent(current)
		if parent == nil || !holdsAsElement(parent, current) {
			if current == node {
				return nil
			}
			return current
		}
		current = parent
	}
}

func holdsAsElement(parent *ast.Node, child *ast.Node) bool {
	return (ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == child) ||
		(ast.IsShorthandPropertyAssignment(parent) && parent.Name() == child) ||
		ast.IsSpreadAssignment(parent) ||
		ast.IsSpreadElement(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		ast.IsObjectLiteralExpression(parent)
}

// isSafeMemberRead: access is a PropertyAccessExpression or ElementAccessExpression.
func isSafeMemberRead(access *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	member := sharedmisc.OutermostExpression(access)
	for isMemberAccessOn(tsx.Parent(member), member) {
		member = sharedmisc.OutermostExpression(tsx.Parent(member))
	}
	consumer := tsx.Parent(member)
	if ast.IsAssignmentTarget(member) ||
		ast.IsDeleteExpression(consumer) ||
		(ast.IsCallExpression(consumer) && !IsJsonSerializationCall(consumer, member)) ||
		ast.IsNewExpression(consumer) ||
		(ast.IsBinaryExpression(consumer) &&
			consumer.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			tsx.Unreparse(consumer.AsBinaryExpression().Right) == member) {
		return false
	}
	if literal := enclosingLiteral(member); literal != nil {
		// A helper receives the reference the literal holds and may keep or change it; serialization
		// reads the value and keeps nothing.
		holder := tsx.Parent(sharedmisc.OutermostExpression(literal))
		return !ast.IsCallExpression(holder) || IsJsonSerializationCall(holder, literal)
	}
	if !ast.IsVariableDeclaration(consumer) || tsx.Unreparse(consumer.Initializer()) != member {
		return true
	}
	if !ast.IsIdentifier(consumer.Name()) {
		return false
	}
	if visited[consumer] {
		return true
	}
	visited[consumer] = true
	return bindingUsesSafeReads(consumer, typeChecker, visited)
}

// `{ users }` is not among the binding uses, and a literal that is not itself the output hands the
// loaded value to code that may use it as a document.
func shorthandsOnlyOutput(binding *ast.Node, typeChecker *checker.Checker) bool {
	for _, shorthand := range ShorthandUses(binding, typeChecker) {
		if outputContainer(shorthand.Name()) == nil {
			return false
		}
	}
	return true
}

// Whether an indexed element of an array read, taken on its own, is never needed as a document.
func isSafeElementUse(element *ast.Node, typeChecker *checker.Checker, allowStoredResult bool) bool {
	consumer := tsx.Parent(element)
	switch {
	case ast.IsCallExpression(consumer) && isArgumentOf(consumer, element):
		return IsJsonSerializationCall(consumer, element)
	case ast.IsBinaryExpression(consumer) &&
		consumer.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		tsx.Unreparse(consumer.AsBinaryExpression().Right) == element:
		return false
	case ast.IsVariableDeclaration(consumer) && tsx.Unreparse(consumer.Initializer()) == element:
		return ast.IsIdentifier(consumer.Name()) && storedElementUsesSafeReads(consumer, typeChecker, allowStoredResult)
	}
	return true
}

func storedElementUsesSafeReads(binding *ast.Node, typeChecker *checker.Checker, allowStoredResult bool) bool {
	for _, use := range requestnode.BindingUses(binding, typeChecker) {
		result := sharedmisc.OutermostExpression(use)
		parent := tsx.Parent(result)
		if isMemberAccessOn(parent, result) {
			if !IsSafeMemberUse(parent, false, typeChecker, allowStoredResult) {
				return false
			}
			continue
		}
		if !IsDirectReadReturnOrSerialize(result) && !IsSafeTruthinessCheck(result, parent) {
			return false
		}
	}
	return shorthandsOnlyOutput(binding, typeChecker)
}

// bindingUsesSafeReads: binding is a VariableDeclaration or ParameterDeclaration.
func bindingUsesSafeReads(binding *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	for _, use := range requestnode.BindingUses(binding, typeChecker) {
		result := sharedmisc.OutermostExpression(use)
		parent := tsx.Parent(result)
		if ast.IsAssignmentTarget(result) {
			return false
		}
		if isMemberAccessOn(parent, result) {
			if !isSafeMemberRead(parent, typeChecker, visited) {
				return false
			}
			continue
		}
		if !IsSafeTruthinessCheck(result, parent) {
			return false
		}
	}
	return shorthandsOnlyOutput(binding, typeChecker)
}

// The callback parameters that receive a loaded entity: the element and the array; a reducer without
// an initial value also passes the first element as its accumulator.
func entityParameterIndices(method string, hasInitialValue bool) []int {
	if method != "reduce" && method != "reduceRight" {
		return []int{0, 2}
	}
	if hasInitialValue {
		return []int{1, 3}
	}
	return []int{0, 1, 3}
}

func callbackUsesSafeElementReads(callback *ast.Node, method string, call *ast.Node, typeChecker *checker.Checker) bool {
	function := sharedmisc.UnwrapExpression(callback)
	if !ast.IsArrowFunction(function) && !ast.IsFunctionExpression(function) {
		return false
	}
	parameters := tsx.Parameters(function)
	if len(parameters) == 0 {
		return false
	}
	for _, index := range entityParameterIndices(method, len(tsx.Arguments(call)) > 1) {
		if index >= len(parameters) {
			continue
		}
		parameter := parameters[index]
		if !ast.IsIdentifier(parameter.Name()) {
			return false
		}
		if !bindingUsesSafeReads(parameter, typeChecker, map[*ast.Node]bool{parameter: true}) {
			return false
		}
	}
	return true
}

// isUnsafeArrayCallResult: allowStoredResult defaults to false in the TypeScript.
func isUnsafeArrayCallResult(call *ast.Node, allowStoredResult bool) bool {
	callResult := sharedmisc.OutermostExpression(call)
	callParent := tsx.Parent(callResult)
	isMemberChain := (ast.IsPropertyAccessExpression(callParent) || ast.IsElementAccessExpression(callParent)) &&
		tsx.Unreparse(callParent.Expression()) == callResult
	if !isMemberChain {
		return (!allowStoredResult && ast.IsVariableDeclaration(callParent)) ||
			ast.IsAssignmentTarget(callResult) ||
			(ast.IsCallExpression(callParent) && !IsJsonSerializationCall(callParent, callResult))
	}
	nextMember := sharedmisc.OutermostExpression(callParent)
	nextConsumer := tsx.Parent(nextMember)
	return ast.IsAssignmentTarget(nextMember) ||
		ast.IsDeleteExpression(nextConsumer) ||
		(ast.IsCallExpression(nextConsumer) && tsx.Unreparse(nextConsumer.Expression()) == nextMember)
}

// isMemberAccessOn: node is a PropertyAccessExpression or ElementAccessExpression reading from `expression`.
func isMemberAccessOn(node *ast.Node, expression *ast.Node) bool {
	return (ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
		tsx.Unreparse(node.Expression()) == expression
}

// IsSafeMemberUse: allowStoredResult defaults to false in the TypeScript.
func IsSafeMemberUse(memberAccess *ast.Node, isArrayRead bool, checkerAdapter *checker.Checker, allowStoredResult bool) bool {
	member := sharedmisc.OutermostExpression(memberAccess)
	consumer := tsx.Parent(member)
	method, hasMethod := coresyntaxast.StaticMemberName(memberAccess)
	if ast.IsAssignmentTarget(member) || ast.IsDeleteExpression(consumer) {
		return false
	}
	if isArrayRead && ast.IsElementAccessExpression(memberAccess) {
		// An indexed element is a Document, so follow its member uses (e.g. users[0]?.validate()).
		if isMemberAccessOn(consumer, member) {
			return IsSafeMemberUse(consumer, false, checkerAdapter, allowStoredResult)
		}
		return isSafeElementUse(member, checkerAdapter, allowStoredResult)
	}
	if !ast.IsCallExpression(consumer) {
		return true
	}
	if tsx.Unreparse(consumer.Expression()) != member {
		// A member handed to a call can be changed by the callee (e.g. a loaded relation), so a stored
		// element is no longer read-only. Only serialization reads the argument without changing it.
		return !allowStoredResult || IsJsonSerializationCall(consumer, member)
	}
	if !isArrayRead || !hasMethod || !safeArrayMethods[method] {
		return false
	}
	if arguments := tsx.Arguments(consumer); len(arguments) > 0 && !callbackUsesSafeElementReads(arguments[0], method, consumer, checkerAdapter) {
		return false
	}
	return !isUnsafeArrayCallResult(consumer, allowStoredResult)
}

// How a read result binding is used: `output` when it is returned or serialized and every other use is
// a safe field read, `unsafe` when any use could need a model instance, `safe` otherwise.
type ResultUseVerdict string

const (
	ResultUseVerdictOutput ResultUseVerdict = "output"
	ResultUseVerdictSafe   ResultUseVerdict = "safe"
	ResultUseVerdictUnsafe ResultUseVerdict = "unsafe"
)

// resultUseVerdict: declaration is a VariableDeclaration or ParameterDeclaration. `classifyUse` lets a rule judge a
// use first; nil (or the empty verdict, the TypeScript undefined) falls back to the shared reading.
func resultUseVerdict(declaration *ast.Node, typeChecker *checker.Checker, isArrayRead bool, classifyUse func(result *ast.Node) ResultUseVerdict) ResultUseVerdict {
	returnedOrSerialized := false
	for _, use := range requestnode.BindingUses(declaration, typeChecker) {
		result := sharedmisc.OutermostExpression(use)
		parent := tsx.Parent(result)
		var verdict ResultUseVerdict
		if classifyUse != nil {
			verdict = classifyUse(result)
		}
		if verdict == ResultUseVerdictUnsafe {
			return verdict
		}
		if verdict != "" {
			returnedOrSerialized = returnedOrSerialized || verdict == ResultUseVerdictOutput
			continue
		}
		if ast.IsAssignmentTarget(result) {
			return ResultUseVerdictUnsafe
		}
		if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) &&
			tsx.Unreparse(parent.Expression()) == result {
			if !IsSafeMemberUse(parent, isArrayRead, typeChecker, false) {
				return ResultUseVerdictUnsafe
			}
			continue
		}
		if (ast.IsReturnStatement(parent) && tsx.Unreparse(parent.Expression()) == result) || IsJsonSerializationCall(parent, result) {
			returnedOrSerialized = true
			continue
		}
		if !IsSafeTruthinessCheck(result, parent) {
			return ResultUseVerdictUnsafe
		}
	}
	if returnedOrSerialized {
		return ResultUseVerdictOutput
	}
	return ResultUseVerdictSafe
}

func IsVariableReturnedOrSerialized(declaration *ast.Node, checkerAdapter *checker.Checker, isArrayRead bool) bool {
	return resultUseVerdict(declaration, checkerAdapter, isArrayRead, nil) == ResultUseVerdictOutput &&
		shorthandsOnlyOutput(declaration, checkerAdapter)
}
