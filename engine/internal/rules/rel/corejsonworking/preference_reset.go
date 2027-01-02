package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The caller cannot distinguish a malformed settings file from a first run by the value returned.
// Require a separate, unconditional save to the same fixed path already matched by overwritingWrite.
func sameMissingFileFallback(site *model.Site, write *model.Write, typeChecker *checker.Checker) bool {
	saver := coreboundary.ExecutedOwner(write.Call)
	if saver == nil || saver == site.Owner || !directBodyCall(write.Call, saver, typeChecker) || len(tsx.Statements(saver.Body())) != 1 ||
		!ast.IsIdentifier(write.Path) || typeChecker.GetSymbolAtLocation(write.Path) != typeChecker.GetSymbolAtLocation(unwrapped(site.Path)) {
		return false
	}
	target := coreboundary.ExportOf(expressionOf(write.Call), typeChecker)
	if target == nil || !coreboundary.IsFsModule(target.Module) || target.Name != "writeFileSync" || len(tsx.Arguments(write.Call)) != 2 {
		return false
	}
	// A saver that reads existing contents to build its payload can fail before opening the file for writing.
	readsFile := false
	coresyntaxast.ForEachExecutedNode(argumentAt(write.Call, 1), func(node *ast.Node) {
		if ast.IsCallExpression(node) && coreboundary.ReadKind(node, typeChecker) != "" {
			readsFile = true
		}
	})
	if readsFile {
		return false
	}
	body := site.Owner.Body()
	if body == nil || !ast.IsBlock(body) {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) != 2 || !ast.IsIfStatement(statements[0]) || !ast.IsTryStatement(statements[1]) {
		return false
	}
	guard := statements[0].AsIfStatement()
	attempt := statements[1].AsTryStatement()
	if guard.ElseStatement != nil || attempt.TryBlock != site.Region || attempt.FinallyBlock != nil ||
		!checksMissingPath(unwrapped(guard.Expression), unwrapped(site.Path), typeChecker) {
		return false
	}
	// A nested check, recovery step or backup before parsing makes the outcome uncertain.
	first := tsx.Statements(attempt.TryBlock)[0]
	if !(ast.IsVariableStatement(first) || ast.IsReturnStatement(first)) ||
		!coreresource.Within(site.Report, first) || !runsUnconditionally(site.Report, first) {
		return false
	}
	missing, missingCloned := preferenceDefault(guard.ThenStatement, typeChecker)
	fallback, fallbackCloned := preferenceDefault(site.Fallback, typeChecker)
	return missing != nil && missing == fallback && missingCloned == fallbackCloned
}

func singlePreferenceReturn(statement *ast.Node) *ast.Node {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		if len(statements) != 1 {
			return nil
		}
		statement = statements[0]
	}
	if !ast.IsReturnStatement(statement) {
		return nil
	}
	return unwrapped(expressionOf(statement))
}

func checksMissingPath(condition, path *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPrefixUnaryExpression(condition) || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	call := unwrapped(condition.AsPrefixUnaryExpression().Operand)
	if !ast.IsCallExpression(call) {
		return false
	}
	if len(tsx.Arguments(call)) == 0 {
		helper := calledFunction(call, typeChecker)
		if helper == nil || len(tsx.Parameters(helper)) != 0 || coresyntaxast.IsAsyncFunction(helper) || helper.BodyData().AsteriskToken != nil {
			return false
		}
		call = singlePreferenceReturn(helper.Body())
		if call == nil || !ast.IsCallExpression(call) {
			return false
		}
	}
	target := coreboundary.ExportOf(expressionOf(call), typeChecker)
	argument := unwrapped(argumentAt(call, 0))
	return target != nil && target.Module == "fs" && target.Name == "existsSync" &&
		argument != nil && ast.IsIdentifier(argument) && typeChecker.GetSymbolAtLocation(argument) == typeChecker.GetSymbolAtLocation(path)
}

func preferenceDefault(statement *ast.Node, typeChecker *checker.Checker) (initial *ast.Node, cloned bool) {
	value := singlePreferenceReturn(statement)
	if value == nil {
		return nil, false
	}
	cloned = ast.IsCallExpression(value) && len(tsx.Arguments(value)) == 1 &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(value), "structuredClone", typeChecker)
	if cloned {
		value = unwrapped(argumentAt(value, 0))
	}
	if !ast.IsIdentifier(value) {
		return nil, false
	}
	initial = unwrapped(coreresource.ConstInitializer(value, typeChecker))
	if initial == nil || !ast.IsObjectLiteralExpression(initial) {
		return nil, false
	}
	return initial, cloned
}
