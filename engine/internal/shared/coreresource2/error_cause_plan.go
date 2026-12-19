// Port of lib/reliability/error-cause-plan.ts.
package coreresource2

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// ErrorCausePlan is the name of the `errorCausePlan` symbol key, as finding.SetPlan takes it.
const ErrorCausePlan = "errorCause"

// CauseFinding is a Finding that may carry the errorCausePlan plan (finding.SetPlan(ErrorCausePlan, *ErrorCausePlanValue)).
type CauseFinding = rule.Finding

// ErrorCausePlanValue is the `{ source: string; edit: TextEdit }` value stored under the errorCausePlan key.
type ErrorCausePlanValue struct {
	Source string
	Edit   model.TextEdit
}

// The edit offsets are UTF-16 code units, as the fix machinery of Node reads them.
// Returns nil where the TS returns undefined.
func PlanErrorCause(thrown *ast.Node, caughtName string, checker *checker.Checker) *model.TextEdit {
	formed := sharedmisc.UnwrapExpression(thrown)
	if formed.Kind != ast.KindCallExpression && formed.Kind != ast.KindNewExpression {
		return nil
	}
	constructor := sharedmisc.UnwrapExpression(formed.Expression())
	if !coresyntaxast.IsUnshadowedGlobal(constructor, "Error", checker) {
		return nil
	}
	args := tsx.Arguments(formed)
	if len(args) < 1 || len(args) > 2 {
		return nil
	}
	for _, argument := range args {
		if tsx.Unreparse(argument).Kind == ast.KindSpreadElement {
			return nil
		}
	}
	text := sourceFileOf(formed).Text()
	if len(args) == 1 {
		end := tsx.UTF16Offset(text, args[0].End())
		return &model.TextEdit{Start: end, End: end, Text: ", { cause: " + caughtName + " }"}
	}
	options := sharedmisc.UnwrapExpression(tsx.Unreparse(args[1]))
	if options.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	for _, property := range options.Properties() {
		key, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok || key == "" || key == "cause" || key == "__proto__" {
			return nil
		}
	}
	start := tsx.UTF16Offset(text, nodeStart(options)) + 1
	suffix := ""
	if len(options.Properties()) > 0 {
		suffix = ","
	} else if optionsText := nodeText(options); len(optionsText) > 1 && optionsText[1] == '}' {
		suffix = " "
	}
	return &model.TextEdit{Start: start, End: start, Text: " cause: " + caughtName + suffix}
}
