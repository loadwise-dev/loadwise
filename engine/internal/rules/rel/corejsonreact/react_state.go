package corejsonreact

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/corejsonworking"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The state name a setter argument hands back: items itself, or the receiver of items.sort().
func handedBackName(argument *ast.Node) *ast.Node {
	if ast.IsIdentifier(argument) {
		return argument
	}
	if !ast.IsCallExpression(argument) {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(argument.Expression()))
	method, _ := coresyntaxast.StaticMemberName(callee)
	// Array methods that change the array in place and return it.
	switch method {
	case "sort", "reverse", "fill", "copyWithin":
		receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
		if ast.IsIdentifier(receiver) {
			return receiver
		}
	}
	return nil
}

func isDeclaredFromName(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	initializer := symbol.ValueDeclaration.Initializer()
	return initializer != nil && ast.IsIdentifier(sharedmisc.UnwrapExpression(tsx.Unreparse(initializer)))
}

func checkStateMutations(context *rule.Context, file string, findings *[]*rule.Finding) {
	// A call sits inside every function that encloses it, so each is reported once.
	reported := make(map[*ast.Node]bool)
	writersByName := jskit.NewMap[string, *jskit.Map[any, *jskit.Set[*ast.Node]]]()
	typeChecker := context.Checker
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsFunctionLike(node) || node.Body() == nil {
			return false
		}
		aliases := &corejsonworking.Aliases{Referents: jskit.NewMap[any, any]()}
		// What each call's first argument referred to when read, before later arguments could rebind the name.
		passed := make(map[*ast.Node]any)
		// Source order puts the mutation before the setter call it feeds. A later mutation is another update.
		changedCalls := walkRunningCode(tsx.Unreparse(node.Body()), runningState{typeChecker, aliases, writersByName}, func(inner *ast.Node) any {
			corejsonworking.ForgetOverwritten(inner, typeChecker, aliases)
			corejsonworking.RecordAlias(inner, typeChecker, aliases, writersByName)
			if !ast.IsCallExpression(inner) {
				return nil
			}
			setter := corejsonworking.StateSetterCalledBy(inner, typeChecker)
			arguments := tsx.Arguments(inner)
			if len(arguments) == 0 {
				return nil
			}
			argument := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
			name := handedBackName(argument)
			if setter == nil || setter.StateSymbol == nil || name == nil {
				return nil
			}
			// `const next = items` hands back the state itself; a name bound to an element of it does not.
			if typeChecker.GetSymbolAtLocation(name) != setter.StateSymbol && !isDeclaredFromName(name, typeChecker) {
				return nil
			}
			// tags.sort() counts only when it is the built-in in-place sort of that state.
			if name != argument && corejsonworking.MutatedSymbolOf(argument, typeChecker, aliases) != setter.StateSymbol {
				return nil
			}
			// A reassigned state binding hands the setter another value, not the mutated one.
			if passed[inner] == setter.StateSymbol {
				return setter.StateSymbol
			}
			return nil
		}, func(operation *ast.Node) any {
			if ast.IsCallExpression(operation) {
				if arguments := tsx.Arguments(operation); len(arguments) > 0 {
					first := tsx.Unreparse(arguments[0])
					name := handedBackName(sharedmisc.UnwrapExpression(first))
					if name == nil {
						name = first
					}
					passed[operation] = corejsonworking.StateSymbolOfRoot(name, typeChecker, aliases)
				}
			}
			return corejsonworking.MutatedSymbolOf(operation, typeChecker, aliases)
		})
		for _, call := range changedCalls.Values() {
			argument := handedBackName(sharedmisc.UnwrapExpression(tsx.Unreparse(tsx.Arguments(call)[0])))
			if reported[call] || argument == nil {
				continue
			}
			if corejsonworking.MayBeReboundBeforeRunning(call, argument, typeChecker) {
				continue
			}
			reported[call] = true
			*findings = append(*findings, coreresource.FindingAt(context.File, file, call,
				"react-state-mutated-in-place",
				"This state value is changed in place and then passed back to its own setter. React compares by reference, sees the same object and skips the re-render. Set a copy instead, such as `setItems([...items, item])`.",
			))
		}
		return false
	}, nil)
}
