package frontendlifecycle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ObjectOption distinguishes a missing option (nil, true) from an unknown one.
// A later explicit assignment wins over earlier spreads or computed names.
func ObjectOption(object *ast.Node, name string, typeChecker *checker.Checker) (value *ast.Node, known bool) {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil, false
	}
	options := coresyntaxast.EffectivePropertyOptions{Checker: typeChecker, GuardSpreadGetters: true}
	property, unknown := coresyntaxast.EffectiveProperty(object, name, &options, 0)
	if property == nil {
		return nil, !unknown
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name(), true
	}
	if ast.IsPropertyAssignment(property) {
		return callsyntax.SkipOuterExpressions(property.Initializer()), true
	}
	return nil, false
}

// OptionAbsent also recognizes explicit null and undefined overrides.
func OptionAbsent(value *ast.Node, typeChecker *checker.Checker) bool {
	return value == nil || value.Kind == ast.KindNullKeyword || ast.IsVoidExpression(value) ||
		coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

// ListenerMayRelease recognizes self-removing listeners and unknown options.
// The boolean overload only sets capture and cannot remove a listener.
func ListenerMayRelease(options *ast.Node, typeChecker *checker.Checker) bool {
	if OptionAbsent(options, typeChecker) || options.Kind == ast.KindTrueKeyword || options.Kind == ast.KindFalseKeyword {
		return false
	}
	signal, known := ObjectOption(options, "signal", typeChecker)
	if !known || !OptionAbsent(signal, typeChecker) {
		return true
	}
	once, known := ObjectOption(options, "once", typeChecker)
	return !known || !OptionAbsent(once, typeChecker) && once.Kind != ast.KindFalseKeyword
}
