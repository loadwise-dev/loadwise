package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Fewer methods named for levels also occur on a service, such as an `error()` that reports one failure.
const minimumLoggerLevels = 3

// levelNames maps a method name to the level it logs; `warn` and `warning` are one level.
var levelNames = map[string]string{"debug": "debug", "info": "info", "warn": "warn", "warning": "warn", "error": "error", "success": "success", "trace": "trace"}

// levelLoggerCache keeps the logging methods of each class or object: every console call of a logger asks about them.
type levelLoggerCache map[*ast.Node]map[*ast.Node]bool

// isLevelLoggerOutput is true inside the level methods of a logger, whatever the class or object is called.
func isLevelLoggerOutput(hoisted hoistedBindingCache, loggers levelLoggerCache, node *ast.Node) bool {
	for member := tsx.Parent(node); member != nil; member = tsx.Parent(member) {
		if levelMethodFunction(member) == nil {
			continue
		}
		owner := tsx.Parent(member)
		methods, known := loggers[owner]
		if !known {
			methods = loggingMethods(hoisted, owner)
			loggers[owner] = methods
		}
		if methods[member] {
			return true
		}
	}
	return false
}

// loggingMethods lists the level methods that print what they are handed, or nil when they cover too few levels.
func loggingMethods(hoisted hoistedBindingCache, owner *ast.Node) map[*ast.Node]bool {
	members := []*ast.Node{}
	if ast.IsObjectLiteralExpression(owner) {
		members = owner.Properties()
	} else if ast.IsClassLike(owner) {
		members = owner.Members()
	}
	levels, methods := map[string]bool{}, map[*ast.Node]bool{}
	for _, member := range members {
		if function := levelMethodFunction(member); function != nil && printsItsMessage(hoisted, function) {
			levels[levelNames[loggerCandidateName(member)]] = true
			methods[member] = true
		}
	}
	if len(levels) < minimumLoggerLevels {
		return nil
	}
	return methods
}

// levelMethodFunction is the function behind a class or object member named for a log level, or nil.
func levelMethodFunction(member *ast.Node) *ast.Node {
	if levelNames[loggerCandidateName(member)] == "" {
		return nil
	}
	if ast.IsMethodDeclaration(member) {
		return member
	}
	if !ast.IsPropertyAssignment(member) && !ast.IsPropertyDeclaration(member) || member.Initializer() == nil {
		return nil
	}
	value := unwrapParentheses(tsx.Unreparse(member.Initializer()))
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return value
	}
	return nil
}

// printsItsMessage asks for the first parameter, which is what a logger is told to print. A helper that answers a
// request takes the response first and prints something else on the side.
func printsItsMessage(hoisted hoistedBindingCache, function *ast.Node) bool {
	parameters := tsx.Parameters(function)
	if len(parameters) == 0 {
		return false
	}
	message := parameters[0].Name()
	return maintanalysis.SearchNodes(function, func(node *ast.Node) model.WalkStep {
		if _, isConsole := consoleMethodOf(hoisted, node); isConsole && printsOnly(hoisted, node, message, function) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// printsOnly is true when a console call prints the message and no sentence of its own, however deep in an argument.
func printsOnly(hoisted hoistedBindingCache, call *ast.Node, message *ast.Node, function *ast.Node) bool {
	printsMessage := false
	for _, argument := range tsx.Arguments(call) {
		hasSentence := maintanalysis.SearchNodes(argument, func(part *ast.Node) model.WalkStep {
			printsMessage = printsMessage || readsMessage(hoisted, part, message, function)
			if addsWords(part) && !namesLevel(part) {
				return model.WalkStepStop
			}
			return model.WalkStepContinue
		})
		if hasSentence {
			return false
		}
	}
	return printsMessage
}

// readsMessage leaves out a property of the same name and an inner binding that shadows the parameter.
func readsMessage(hoisted hoistedBindingCache, node *ast.Node, message *ast.Node, function *ast.Node) bool {
	if !ast.IsIdentifier(node) || !bindingHasName(message, node.Text()) {
		return false
	}
	parent := tsx.Parent(node)
	if (ast.IsPropertyAccessExpression(parent) || ast.IsPropertyAssignment(parent)) && parent.Name() == node {
		return false
	}
	return !hasLocalBinding(hoisted, node, node.Text(), function)
}

// `format('INFO', message)` tags the message with its level, which is not a sentence.
func namesLevel(node *ast.Node) bool {
	return ast.IsStringLiteralLike(node) && levelNames[strings.ToLower(node.Text())] != ""
}
