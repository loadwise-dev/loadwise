// Port of lib/security/taint/field-access.ts.
// Helpers the taint resolver uses to project a traced value: the field of a tainted value, the field
// of an object literal result, binary-operator operand selection and sanitizing-helper calls.
package taintcall

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
)

// ResolveNext resolves one expression (nil for undefined) to its taint result.
type ResolveNext func(node *ast.Node) *model.TaintResult

type firstOf func(nodes []*ast.Node, resolveNode ResolveNext, keepWhole bool) *model.TaintResult

// Validation kinds (lib/shared/analysis/function-summaries.ts) whose sanitizing helpers leave a clean value
// for a sink kind.
var sanitizedKinds = map[model.SinkKind][]string{
	model.SinkKindRedirect: {"url"},
	model.SinkKindURL:      {"url"},
	model.SinkKindPath:     {"path", "id"},
}

// MaxLabelLength is the longest label a projected field keeps.
const MaxLabelLength = 60

// programChecker is program.getTypeChecker(): the checker the engine analyses the program with, which is the one the
// rule.Key caches of this package are keyed by.
func programChecker(program *compiler.Program) *checker.Checker {
	return rule.ProgramOf(program).Checker
}

// ResolveBinary resolves a binary expression by operator.
func ResolveBinary(expression *ast.Node, next ResolveNext, first firstOf) *model.TaintResult {
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	operands := []*ast.Node{binary.Left, binary.Right}
	if operator == ast.KindPlusToken {
		return first(operands, next, false)
	}
	if operator == ast.KindPlusEqualsToken {
		return first(operands, next, false)
	}
	if operator == ast.KindQuestionQuestionToken ||
		operator == ast.KindBarBarToken ||
		operator == ast.KindQuestionQuestionEqualsToken ||
		operator == ast.KindBarBarEqualsToken {
		return first(operands, next, true)
	}
	if operator == ast.KindAmpersandAmpersandToken ||
		operator == ast.KindAmpersandAmpersandEqualsToken ||
		operator == ast.KindCommaToken ||
		operator == ast.KindEqualsToken {
		return next(binary.Right)
	}
	return nil
}

// FieldOf is a field of a tainted value: clean when validation pinned it (a class-validator DTO property, a
// closed schema field), the parsed value for a `safeParse(...).data` style wrapper, otherwise a
// scalar part of the value. name is nil when undefined.
func FieldOf(receiver *model.TaintResult, name *string, sinkKind model.SinkKind, program *compiler.Program) *model.TaintResult {
	typeChecker := programChecker(program)
	if receiver.Wrapper != nil {
		if name == nil || *name != *receiver.Wrapper {
			return nil
		}
		unwrapped := *receiver
		unwrapped.Wrapper = nil
		return &unwrapped
	}
	if receiver.Dto != nil &&
		receiver.Taint == model.TaintKindWhole &&
		name != nil &&
		ValidatedField(receiver.Dto, *name, sinkKind, program, typeChecker) {
		return nil
	}
	var schema *model.SchemaShape
	if receiver.Schema != nil && receiver.Schema.Kind == "object" {
		var fieldSchema *ast.Node
		if name != nil && receiver.Schema.Fields != nil {
			fieldSchema, _ = receiver.Schema.Fields.Get(*name)
		}
		if fieldSchema != nil {
			schema = SchemaShape(fieldSchema, typeChecker, 0, &sinkKind)
		}
		if (name != nil && fieldSchema == nil && !receiver.Schema.KeepsUnknownFields) || (schema != nil && schema.Kind == "closed") {
			return nil
		}
	}
	part := taintpath.PartOf(receiver, false)
	if part == nil {
		return nil
	}
	field := *part
	field.Schema = schema
	field.Dto = nil
	return &field
}

// ObjectField is a field of an object literal result, with the steps taken since the literal (call, parameter)
// appended. name is nil when undefined.
func ObjectField(receiver *model.TaintResult, name *string) *model.TaintResult {
	if name == nil {
		return taintpath.PartOf(receiver, false)
	}
	if receiver.CleanObjectFields != nil && receiver.CleanObjectFields.Has(*name) &&
		!(receiver.ObjectFields != nil && receiver.ObjectFields.Has(*name)) {
		return nil
	}
	var field *model.TaintResult
	if receiver.ObjectFields != nil {
		field, _ = receiver.ObjectFields.Get(*name)
	}
	if field == nil {
		field = receiver.UnknownObjectField
	}
	if field == nil {
		return nil
	}
	skipped := 0
	if receiver.ObjectSteps != nil {
		skipped = *receiver.ObjectSteps
	}
	projected := *field
	projected.Steps = append(append([]model.TraceStep{}, field.Steps...), receiver.Steps[min(skipped, len(receiver.Steps)):]...)
	return &projected
}

// BoundField is a destructured field of a value that crossed a call: the helper's parameter name means nothing
// at the source, so the label keeps the request path (`save(req.body)` into `({ name })` reads
// `req.body.name`), as a property read does. A `safeParse(...)` wrapper's `data` is the parsed
// value itself, so its label stays. name is nil when undefined.
func BoundField(receiver *model.TaintResult, name *string, sinkKind model.SinkKind, program *compiler.Program) *model.TaintResult {
	field := FieldOf(receiver, name, sinkKind, program)
	if field == nil || receiver.Hops == 0 || receiver.Label == nil || *receiver.Label == "" || receiver.Wrapper != nil || name == nil {
		return field
	}
	label := taintpath.OneLine(*receiver.Label+"."+*name, MaxLabelLength)
	bound := *field
	bound.Label = &label
	return &bound
}

// IsSanitizingCall reports whether a project helper returns its validated argument, or a literal fallback, so it returns
// clean data.
func IsSanitizingCall(call *ast.Node, sinkKind model.SinkKind, program *compiler.Program) bool {
	kinds, listed := sanitizedKinds[sinkKind]
	if !listed {
		return false
	}
	for _, validation := range queryloopsguard.ArgumentValidations(call, program) {
		if validation.Mode == "returns" && slices.Contains(kinds, validation.Kind) {
			return true
		}
	}
	return false
}
