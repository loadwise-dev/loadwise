package collectionsdatastores

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// overwritten is the TS WeakMap keyed by checker, then source file; a file context is one file of one program.
var overwritten = rule.NewKey[bool](unitID + ".overwritten")

const FixedRegExpRuleId = "js-fixed-regexp-in-loop"

var matchMethods = jskit.NewSet("test", "exec")

const maxPatternLength = 1_024

func memberReceiver(node *ast.Node, name string) *ast.Node {
	access := skipOuterExpressions(node)
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return nil
	}
	if member, ok := coresyntaxast.StaticMemberName(access); ok && member == name {
		return skipOuterExpressions(access.Expression())
	}
	return nil
}

func isGlobalRegExpMember(node *ast.Node, typeChecker *checker.Checker) bool {
	receiver := memberReceiver(node, "RegExp")
	return receiver != nil && coresyntaxast.IsUnshadowedGlobal(receiver, "globalThis", typeChecker)
}

func isRegExpPrototype(node *ast.Node, typeChecker *checker.Checker) bool {
	constructor := memberReceiver(node, "prototype")
	return constructor != nil &&
		(coresyntaxast.IsUnshadowedGlobal(constructor, "RegExp", typeChecker) || isGlobalRegExpMember(constructor, typeChecker))
}

func definesRegExpProperty(node *ast.Node, typeChecker *checker.Checker) bool {
	callArguments := astkit.Arguments(node)
	if len(callArguments) != 3 {
		return false
	}
	receiver := memberReceiver(node.Expression(), "defineProperty")
	if receiver == nil {
		// The three-argument Reflect.set writes to the target itself.
		receiver = memberReceiver(node.Expression(), "set")
		if receiver == nil || !coresyntaxast.IsUnshadowedGlobal(receiver, "Reflect", typeChecker) {
			return false
		}
	} else if !coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker) && !coresyntaxast.IsUnshadowedGlobal(receiver, "Reflect", typeChecker) {
		return false
	}
	target := skipOuterExpressions(callArguments[0])
	property := skipOuterExpressions(callArguments[1])
	if !ast.IsStringLiteralLike(property) {
		return false
	}
	if property.Text() == "RegExp" {
		return coresyntaxast.IsUnshadowedGlobal(target, "globalThis", typeChecker)
	}
	return matchMethods.Has(property.Text()) && isRegExpPrototype(target, typeChecker)
}

func assignsRegExpProperty(node *ast.Node, typeChecker *checker.Checker) bool {
	receiver := memberReceiver(node.Expression(), "assign")
	if receiver == nil || !coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker) {
		return false
	}
	callArguments := astkit.Arguments(node)
	if len(callArguments) == 0 {
		return false
	}
	target, sources := callArguments[0], callArguments[1:]
	destination := skipOuterExpressions(target)
	isGlobal := coresyntaxast.IsUnshadowedGlobal(destination, "globalThis", typeChecker)
	if !isGlobal && !isRegExpPrototype(destination, typeChecker) {
		return false
	}
	for _, source := range sources {
		properties := skipOuterExpressions(source)
		if !ast.IsObjectLiteralExpression(properties) {
			continue
		}
		for _, property := range properties.Properties() {
			name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if ok && ((isGlobal && name == "RegExp") || (!isGlobal && matchMethods.Has(name))) {
				return true
			}
		}
	}
	return false
}

func writesRegExp(node *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsCallExpression(node) {
		return definesRegExpProperty(node, typeChecker) || assignsRegExpProperty(node, typeChecker)
	}
	if ast.IsIdentifier(node) {
		return node.Text() == "RegExp" && ast.IsAssignmentTarget(node) && coresyntaxast.IsUnshadowedGlobal(node, "RegExp", typeChecker)
	}
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return false
	}
	member, ok := coresyntaxast.StaticMemberName(node)
	if !ok || member == "" || !ast.IsAssignmentTarget(node) {
		return false
	}
	if member == "RegExp" {
		return isGlobalRegExpMember(node, typeChecker)
	}
	return matchMethods.Has(member) && isRegExpPrototype(expressionOf(node), typeChecker)
}

func rewritesRegExp(source *ast.SourceFile, context *rule.Context) bool {
	return overwritten.InFile(context, func() bool {
		rewritten := false
		relmisc.WalkNodes(source.AsNode(), func(node *ast.Node) bool {
			rewritten = writesRegExp(node, context.Checker)
			return rewritten
		}, nil)
		return rewritten
	})
}

func validStatelessFlags(flags string) bool {
	seen := map[rune]bool{}
	for _, flag := range flags {
		if !strings.ContainsRune("dimsuv", flag) || seen[flag] {
			return false
		}
		seen[flag] = true
	}
	return !(strings.Contains(flags, "u") && strings.Contains(flags, "v"))
}

// validPattern is `new RegExp(pattern, flags)` without a throw. flags is nil where the TS passes undefined.
func validPattern(pattern string, flags *string) bool {
	// Bound syntax validation and never match input text with the project's pattern.
	if jskit.Length(pattern) > maxPatternLength {
		return false
	}
	flagText := ""
	if flags != nil {
		flagText = *flags
	}
	_, err := jsre.Compile(pattern, flagText)
	return err == nil
}

func singleStatementValue(statement *ast.Node) *ast.Node {
	if ast.IsExpressionStatement(statement) {
		return expressionOf(statement)
	}
	if ast.IsVariableStatement(statement) {
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 1 {
			return tsx.Unreparse(declarations[0].Initializer())
		}
	}
	return nil
}

func immediatelyBreaksAfter(body *ast.Node, call *ast.Node) bool {
	if !ast.IsBlock(body) || len(tsx.Statements(body)) != 2 {
		return false
	}
	statements := tsx.Statements(body)
	match, exit := statements[0], statements[1]
	if !ast.IsBreakStatement(exit) || exit.Label() != nil {
		return false
	}
	value := singleStatementValue(match)
	return value != nil && skipOuterExpressions(value) == call
}

func inRepeatedWork(node *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	owner := collections.FindRepeatOwner(node, typeChecker)
	if owner == nil {
		return false
	}
	if (ast.IsDoStatement(owner) || ast.IsWhileStatement(owner)) && skipOuterExpressions(owner.Expression()).Kind == ast.KindFalseKeyword {
		return false
	}
	return !ast.IsIterationStatement(owner, false) || !immediatelyBreaksAfter(owner.Statement(), call)
}

func CheckRebuiltRegExp(node *ast.Node, context *rule.Context) {
	typeChecker := context.Checker
	if !coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(node.Expression()), "RegExp", typeChecker) {
		return
	}
	argumentsList := astkit.Arguments(node)
	if len(argumentsList) == 0 || len(argumentsList) > 2 {
		return
	}
	pattern := skipOuterExpressions(argumentsList[0])
	var flags *ast.Node
	if len(argumentsList) > 1 {
		flags = skipOuterExpressions(argumentsList[1])
	}
	if !ast.IsStringLiteralLike(pattern) ||
		(flags != nil && (!ast.IsStringLiteralLike(flags) || !validStatelessFlags(flags.Text()))) {
		return
	}
	value := sharedmisc.OutermostExpression(node)
	access := tsx.Parent(value)
	if !ast.IsPropertyAccessExpression(access) || expressionOf(access) != value || !matchMethods.Has(access.Name().Text()) {
		return
	}
	call := tsx.Parent(access)
	var flagsText *string
	if flags != nil {
		text := flags.Text()
		flagsText = &text
	}
	if !ast.IsCallExpression(call) || expressionOf(call) != access || ast.IsOptionalChain(call) {
		return
	}
	// With a string pattern, calling the built-in allocates just like new RegExp.
	// A custom ambient callable could return an existing expression instead.
	if ast.IsCallExpression(node) {
		if ast.IsOptionalChain(node) {
			return
		}
		signature := typeChecker.GetResolvedSignature(node)
		if signature == nil || signature.Declaration() == nil || !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(signature.Declaration())) {
			return
		}
	}
	if name, _ := collections.StandardInterface(call, typeChecker); name != "RegExp" {
		return
	}
	if !inRepeatedWork(node, call, typeChecker) ||
		!validPattern(pattern.Text(), flagsText) ||
		rewritesRegExp(context.File, context) {
		return
	}
	context.Report(
		node,
		FixedRegExpRuleId,
		"Repeated work allocates a RegExp with the same pattern and flags each time.",
		"Measure the allocation cost in this loop before reusing the RegExp. Engines can cache compiled patterns.",
		nil,
	)
}
