// Port of lib/performance/async/discarded-error-result.ts.
package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

type resultType struct {
	packages []string
	failure  string
	success  string
	label    string
}

var resultTypes = []resultType{
	{packages: []string{"fp-ts"}, failure: "Left", success: "Right", label: "Either"},
	{packages: []string{"neverthrow"}, failure: "Err", success: "Ok", label: "Result"},
}
var resultPackagePath = jsre.MustCompile(`[\\/]node_modules[\\/](?:fp-ts|neverthrow)[\\/]`, "")
var programHasResultTypes = rule.NewKey[bool]("asyncasync.programHasResultTypes")

func includesResultTypes(program *rule.Program) bool {
	return programHasResultTypes.InProgram(program, func() bool {
		for _, source := range program.TS.GetSourceFiles() {
			if resultPackagePath.Test(source.FileName()) {
				return true
			}
		}
		return false
	})
}

func canReturnError(typ *checker.Type, result resultType) bool {
	if !perfanalysis.TypeFromPackage(typ, result.packages, []string{result.failure, result.success}) {
		return false
	}
	branches := []*checker.Type{typ}
	if typ.IsUnion() {
		branches = typ.Types()
	}
	for _, branch := range branches {
		if symbol := branch.Symbol(); symbol != nil && symbol.Name == result.failure {
			return true
		}
	}
	return false
}

// CheckDiscardedErrorResult is checkDiscardedErrorResult.
func CheckDiscardedErrorResult(call *ast.Node, context *rule.Context) bool {
	if !includesResultTypes(context.Program) {
		return false
	}
	awaited := queryloopsquery.AwaitedResult(call)
	target := call
	if awaited != nil {
		target = awaited
	}
	if !queryloopsquery.IsDiscardedValue(target) || requestnode.IsTestSource(context.FS(), context.FileName()) {
		return false
	}

	typeChecker := context.Checker
	directType := typeChecker.GetTypeAtLocation(target)
	thenable := awaited == nil && typeChecker.GetPropertyOfType(directType, "then") != nil
	typ := directType
	if thenable {
		// getAwaitedTypeAtLocation(call) is getAwaitedType(getTypeAtLocation(call)), and target is the call here.
		typ = typeChecker.LoadwiseGetAwaitedType(directType)
	}
	if typ == nil {
		return false
	}
	var result *resultType
	for index := range resultTypes {
		if canReturnError(typ, resultTypes[index]) {
			result = &resultTypes[index]
			break
		}
	}
	if result == nil {
		return false
	}

	advice := "Inspect the error branch or return the result to its caller."
	if thenable {
		advice = "Await it and inspect the error branch, or return the promise to its caller."
	}
	context.Report(
		call,
		"discarded-error-result",
		"This call's `"+result.label+"` result is discarded, so any failure returned as a value goes unnoticed. "+advice,
		"",
		nil,
	)
	return true
}
