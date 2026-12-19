// Port of lib/security/request-forgery/relative-containment.ts.
//
// A path joined onto a fixed root and then checked with `path.relative(root, target)` stays inside the
// root once the check rejects every relative path that climbs out of it:
//
//	pathname = path.join(webroot, pathname);
//	const relative = path.relative(webroot, pathname);
//	if (relative.startsWith('..' + path.sep) || relative == '..') return res.sendStatus(404);
//	fs.stat(path.join(pathname, 'index.html'), ...);
//
// The target may be a `var` or `let` whose last write is the join, and the sink may sit in a callback
// created after the check or read a path joined onto the target with fixed segments. A bare
// `target.startsWith(root)` is not credited here: it also admits sibling directories such as
// `/srv/www-private`.
package requestforgerycollection

import (
	"sort"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const maxDerivedDepth = 3

var parentSegment = jsre.MustCompile(`(?:^|[/\\])\.\.(?:[/\\]|$)`, "")

// joinedTargetRecord is the TypeScript interface JoinedTarget; it is not named JoinedTarget because the function
// joinedTarget below would collide with it in Go.
type joinedTargetRecord struct {
	target *ast.Node
	root   *ast.Node
	// The statement or declaration that wrote the joined value: checks before it saw another value.
	write *ast.Node
	// `path.resolve` can leave the root for another Windows drive, so the check must also reject an
	// absolute relative path.
	resolves bool
}

// Every place the binding is written in its file: assignments, compound writes, `++` and destructuring.
func writesOf(symbol *ast.Symbol, file *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	writes := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) &&
			node.Text() == symbol.Name &&
			ast.IsAssignmentTarget(node) &&
			context.Checker.GetSymbolAtLocation(node) == symbol {
			writes = append(writes, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(file)
	return writes
}

// `path.join(root, ...)` or `path.resolve(root, ...)`, optionally inside `path.normalize(...)`. Nil where the
// TypeScript returns undefined.
func joinCall(node *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := strip(node)
	if pathCall(value, "normalize", context) && len(tsx.Arguments(value)) == 1 {
		value = strip(tsx.Arguments(value)[0])
	}
	if (pathCall(value, "join", context) || pathCall(value, "resolve", context)) && len(tsx.Arguments(value)) >= 2 {
		return value
	}
	return nil
}

// The statement holding a write, and the block it sits in.
func statementOf(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(node, func(candidate *ast.Node) bool {
		parent := tsx.Parent(candidate)
		return ast.IsBlock(parent) || ast.IsSourceFile(parent)
	})
}

// joinedWrite is the `{ node, value }` entries of the writes list in joinedTarget.
type joinedWrite struct {
	node  *ast.Node
	value *ast.Node
}

// The target's last write is a join onto a fixed root that precedes `use`, and every earlier write is
// a preceding statement of the same block, so no path can reach `use` without passing through the join.
func joinedTarget(identifier *ast.Node, use *ast.Node, context *model.SecurityRuleContext) *joinedTargetRecord {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	file := ast.GetSourceFileOfNode(declaration).AsNode()
	writes := []joinedWrite{}
	for _, write := range writesOf(symbol, file, context) {
		assignment := tsx.Parent(write)
		var value *ast.Node
		if ast.IsBinaryExpression(assignment) &&
			tsx.Unreparse(assignment.AsBinaryExpression().Left) == write &&
			assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			value = tsx.Unreparse(assignment.AsBinaryExpression().Right)
		}
		writes = append(writes, joinedWrite{node: write, value: value})
	}
	if declaration.Initializer() != nil {
		writes = append(writes, joinedWrite{node: declaration, value: tsx.Unreparse(declaration.Initializer())})
	}
	sort.SliceStable(writes, func(left int, right int) bool { return writes[left].node.Pos() < writes[right].node.Pos() })
	if len(writes) == 0 {
		return nil
	}
	last := writes[len(writes)-1]
	join := joinCall(last.value, context)
	if join == nil {
		return nil
	}
	lastStatement := statementOf(last.node)
	if lastStatement == nil || last.node.Pos() > use.Pos() {
		return nil
	}
	for _, write := range writes[:len(writes)-1] {
		statement := statementOf(write.node)
		if !(statement != nil && tsx.Parent(statement) == tsx.Parent(lastStatement) && statement.End() <= last.node.Pos()) {
			return nil
		}
	}
	root := strip(tsx.Arguments(join)[0])
	if !isFixedRoot(root, last.node, context) {
		return nil
	}
	return &joinedTargetRecord{target: identifier, root: root, write: lastStatement, resolves: pathCall(join, "resolve", context)}
}

// A literal, or a binding no request value reaches and nothing rewrites after the join.
func isFixedRoot(root *ast.Node, join *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsStringLiteralLike(root) {
		return root.Text() != ""
	}
	if !ast.IsIdentifier(root) || context.Taint.Trace(root, model.SinkKindPath, nil) != nil {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(root)
	if symbol == nil {
		return false
	}
	for _, write := range writesOf(symbol, ast.GetSourceFileOfNode(root).AsNode(), context) {
		if !(write.Pos() < join.Pos()) {
			return false
		}
	}
	return true
}

// `path.join(base, 'index.html')`: fixed segments without `..` keep the result under `base`. Nil where the
// TypeScript returns undefined.
func joinedOntoBase(node *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := strip(node)
	if !pathCall(value, "join", context) || len(tsx.Arguments(value)) < 2 {
		return nil
	}
	arguments := tsx.Arguments(value)
	base := arguments[0]
	for _, segment := range arguments[1:] {
		text := strip(segment)
		if !(ast.IsStringLiteralLike(text) && !parentSegment.Test(text.Text())) {
			return nil
		}
	}
	return base
}

// The joined target a path argument reads, followed through fixed segments appended to it. `use` is
// where the argument is read: the sink, or the declaration of a path derived from the target, which
// holds the target's value at that point and not a later join. `depth` starts at 0.
func containedBase(argument *ast.Node, use *ast.Node, context *model.SecurityRuleContext, depth int) *joinedTargetRecord {
	if depth > maxDerivedDepth {
		return nil
	}
	value := strip(argument)
	appended := joinedOntoBase(value, context)
	if appended != nil {
		return containedBase(appended, use, context, depth+1)
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	joined := joinedTarget(value, use, context)
	if joined != nil {
		return joined
	}
	// `const indexPath = path.join(target, 'index.html')`, written once.
	symbol := context.Checker.GetSymbolAtLocation(value)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	if len(writesOf(symbol, ast.GetSourceFileOfNode(declaration).AsNode(), context)) > 0 {
		return nil
	}
	base := joinedOntoBase(tsx.Unreparse(declaration.Initializer()), context)
	if base == nil {
		return nil
	}
	return containedBase(base, declaration, context, depth+1)
}

// `path.relative(root, target)`, inline or through a binding written once after the join. The depth
// bound also ends self-referencing initializers such as `var x = x`. `depth` starts at 0.
func isRelativeToRoot(node *ast.Node, joined *joinedTargetRecord, context *model.SecurityRuleContext, depth int) bool {
	value := strip(node)
	if value == nil || value.Pos() < joined.write.End() || depth > maxDerivedDepth {
		return false
	}
	if pathCall(value, "relative", context) {
		arguments := tsx.Arguments(value)
		return secmisc.SameValue(nodeAt(arguments, 0), joined.root, context.Checker) &&
			secmisc.SameValue(nodeAt(arguments, 1), joined.target, context.Checker)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	if symbol == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	if len(writesOf(symbol, ast.GetSourceFileOfNode(declaration).AsNode(), context)) > 0 {
		return false
	}
	return declaration.Pos() >= joined.write.End() &&
		isRelativeToRoot(tsx.Unreparse(declaration.Initializer()), joined, context, depth+1)
}

type evidence = model.EvidenceTest

// relativeRejectionTests is the object rejectionTests returns.
type relativeRejectionTests struct {
	parentPrefix    evidence
	parentDirectory evidence
	parentValue     evidence
	absolute        evidence
}

func rejectionTests(joined *joinedTargetRecord, context *model.SecurityRuleContext) relativeRejectionTests {
	relative := func(node *ast.Node) bool { return isRelativeToRoot(node, joined, context, 0) }
	startsWith := func(condition *ast.Node, matches func(prefix *ast.Node) bool) bool {
		found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith")
		return found != nil && relative(found.Receiver) && matches(strip(nodeAt(tsx.Arguments(found.Call), 0)))
	}
	isParent := func(node *ast.Node) bool { return ast.IsStringLiteralLike(node) && node.Text() == ".." }
	// `relative.startsWith('..')` also rejects names such as `..cache`, which is safe.
	parentPrefix := func(condition *ast.Node, truth bool) bool { return !truth && startsWith(condition, isParent) }
	parentDirectory := func(condition *ast.Node, truth bool) bool {
		return !truth &&
			startsWith(condition, func(prefix *ast.Node) bool {
				if !ast.IsBinaryExpression(prefix) {
					return false
				}
				binary := prefix.AsBinaryExpression()
				return binary.OperatorToken.Kind == ast.KindPlusToken &&
					isParent(strip(tsx.Unreparse(binary.Left))) &&
					queryloopsguard.IsPathSeparator(tsx.Unreparse(binary.Right), context.Checker)
			})
	}
	parentValue := func(condition *ast.Node, truth bool) bool {
		if !ast.IsBinaryExpression(condition) {
			return false
		}
		binary := condition.AsBinaryExpression()
		kind := binary.OperatorToken.Kind
		equal := kind == ast.KindEqualsEqualsEqualsToken || kind == ast.KindEqualsEqualsToken
		unequal := kind == ast.KindExclamationEqualsEqualsToken || kind == ast.KindExclamationEqualsToken
		if !(equal && !truth) && !(unequal && truth) {
			return false
		}
		left := strip(tsx.Unreparse(binary.Left))
		right := strip(tsx.Unreparse(binary.Right))
		return (isParent(left) && relative(right)) || (isParent(right) && relative(left))
	}
	absolute := func(condition *ast.Node, truth bool) bool {
		return !truth && pathCall(condition, "isAbsolute", context) && relative(nodeAt(tsx.Arguments(condition), 0))
	}
	return relativeRejectionTests{parentPrefix: parentPrefix, parentDirectory: parentDirectory, parentValue: parentValue, absolute: absolute}
}

// A guard that runs before the sink: in the sink's own function, or around the callback that holds
// it, up to the function that wrote the joined target. The callback is created only after the guard
// passed, and the target is not written again after the join.
func isGuardedThroughCallbacks(sink *ast.Node, joined *joinedTargetRecord, guard evidence) bool {
	owner := tsx.FindAncestor(joined.write, ast.IsFunctionLike)
	use := sink
	for {
		if taintpath.IsGuardedByCondition(use, guard) {
			return true
		}
		function := tsx.FindAncestor(use, ast.IsFunctionLike)
		if function == nil || function == owner || tsx.Parent(function) == nil {
			return false
		}
		use = tsx.Parent(function)
	}
}

func IsRelativelyContained(sink *ast.Node, argument *ast.Node, context *model.SecurityRuleContext) bool {
	joined := containedBase(argument, sink, context, 0)
	if joined == nil {
		return false
	}
	tests := rejectionTests(joined, context)
	guarded := func(test evidence) bool { return isGuardedThroughCallbacks(sink, joined, test) }
	climbsOut := guarded(tests.parentPrefix) || (guarded(tests.parentDirectory) && guarded(tests.parentValue))
	return climbsOut && (!joined.resolves || guarded(tests.absolute))
}
