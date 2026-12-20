// Port of lib/performance/request/request-local-emitters.ts.
// node-event-listener-leak: an emitter that a request handler creates for itself and never lets escape,
// such as `const child = spawn(...)` or `const job = new EventEmitter()`, is collected with its listeners
// once the request is done, so nothing accumulates across requests.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const childProcessModule = "child_process"

// childProcessFactories and childProcessStreams are membership sets, never written after initialisation.
var childProcessFactories = map[string]bool{"spawn": true, "fork": true, "exec": true, "execFile": true}
var childProcessStreams = map[string]bool{"stdin": true, "stdout": true, "stderr": true}

// `new EventEmitter()` or a child process: an object no other request can hold yet. member is nil for the TS
// `undefined`.
func isFreshEmitter(initializer *ast.Node, member *string, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(initializer)
	if ast.IsNewExpression(value) {
		return member == nil
	}
	if member != nil && !childProcessStreams[*member] {
		return false
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	binding := coresyntaxast.ImportedMember(tsx.Unreparse(value.Expression()), typeChecker)
	if binding == nil || binding.Module != childProcessModule {
		return false
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	return childProcessFactories[exported]
}

// `child.on(...)` or `child.stdout.pipe(res)` whose result is dropped: the use reaches the emitter's own
// members and hands neither the emitter nor a chained `this` to anything else.
func isOwnMemberUse(reference *ast.Node) bool {
	use := reference
	for {
		parent := tsx.Parent(use)
		if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == use {
			use = parent
		} else if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == use && use != reference {
			use = parent
		} else {
			break
		}
	}
	if !ast.IsCallExpression(use) {
		return false
	}
	holder := tsx.Parent(use)
	return ast.IsExpressionStatement(holder) || (ast.IsArrowFunction(holder) && holder.Body() == use)
}

func IsRequestLocalEmitter(callee *ast.Node, handler model.RequestHandlerFunction, checker *checker.Checker) bool {
	// A fresh wrapper can expose a shared emitter. Only child process streams inherit their owner's lifetime.
	target := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
	var member *string
	receiver := target
	if ast.IsPropertyAccessExpression(target) {
		name := target.Name().Text()
		member = &name
		receiver = sharedmisc.UnwrapExpression(tsx.Unreparse(target.Expression()))
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := requestsql.ValueSymbol(receiver, checker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) ||
		declaration.Initializer() == nil ||
		!coresyntaxast.HasBitMask(declaration.Parent.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) ||
		tsx.FindAncestor(declaration, ast.IsFunctionLike) != handler ||
		!isFreshEmitter(declaration.Initializer(), member, checker) {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(handler).Get(receiver.Text())
	for _, reference := range references {
		if reference == declaration.Name() || requestsql.ValueSymbol(reference, checker) != symbol {
			continue
		}
		if !isOwnMemberUse(reference) {
			return false
		}
	}
	return true
}
