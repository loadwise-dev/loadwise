// Port of lib/security/taint/trace-nodes.ts.
package taintpath

import (
	"errors"
	"os"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const maxStepTextLength = 80

var whitespaceRun = jsre.MustCompile(`\s+`, "g")

// OneLine is oneLine.
func OneLine(text string, limit int) string {
	line := jskit.Trim(whitespaceRun.Replace(text, func(match *jsre.Match) string { return " " }))
	if jskit.Length(line) > limit {
		return jskit.Slice(line, 0, limit-3) + "..."
	}
	return line
}

// PartOf is partOf: the value read through a member access: a container yields nothing, and a non-parameter result
// loses its object shape unless `keepWhole`.
func PartOf(result *model.TaintResult, keepWhole bool) *model.TaintResult {
	if result == nil || result.Container != nil {
		if result != nil && result.Container != nil {
			return nil
		}
		return result
	}
	if keepWhole || result.Parameter != nil {
		return result
	}
	scalar := *result
	scalar.Taint = model.TaintKindScalar
	scalar.ObjectFields = nil
	return &scalar
}

// EitherField is eitherField: the taint of a field that holds either its earlier value or the written one.
func EitherField(earlier *model.TaintResult, written *model.TaintResult) *model.TaintResult {
	if earlier == nil || earlier.ObjectFields == nil {
		if earlier != nil {
			return earlier
		}
		return written
	}
	if written.ObjectFields == nil {
		return written
	}
	fields := jskit.NewMap[string, *model.TaintResult]()
	earlier.ObjectFields.Each(func(name string, field *model.TaintResult) { fields.Set(name, field) })
	written.ObjectFields.Each(func(name string, field *model.TaintResult) {
		existing, _ := fields.Get(name)
		fields.Set(name, EitherField(existing, field))
	})
	unknownObjectField := earlier.UnknownObjectField
	if unknownObjectField == nil {
		unknownObjectField = written.UnknownObjectField
	}
	cleanObjectFields := jskit.NewSet[string]()
	keepsClean := func(name string) bool {
		return !fields.Has(name) &&
			(earlier.UnknownObjectField == nil || earlier.CleanObjectFields != nil && earlier.CleanObjectFields.Has(name)) &&
			(written.UnknownObjectField == nil || written.CleanObjectFields != nil && written.CleanObjectFields.Has(name))
	}
	for _, source := range []*jskit.Set[string]{earlier.CleanObjectFields, written.CleanObjectFields} {
		if source == nil {
			continue
		}
		for _, name := range source.Values() {
			if keepsClean(name) {
				cleanObjectFields.Add(name)
			}
		}
	}
	merged := *written
	merged.ObjectFields = fields
	merged.UnknownObjectField = unknownObjectField
	merged.CleanObjectFields = cleanObjectFields
	return &merged
}

// Step is step. The TS reads process.cwd(); Go passes it (context.Scan.CurrentDirectory) as the leading argument.
func Step(currentDirectory string, node *ast.Node) model.TraceStep {
	sourceFile := ast.GetSourceFileOfNode(node)
	line, _ := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	file := system.RelativePosix(currentDirectory, sourceFile.FileName())
	return model.TraceStep{File: file, Line: line + 1, Text: OneLine(tsx.Text(sourceFile, node), maxStepTextLength)}
}

// PropertyName is propertyName; ok is false for the TS `undefined`.
func PropertyName(access *ast.Node) (name string, ok bool) {
	if ast.IsPropertyAccessExpression(access) {
		return access.Name().Text(), true
	}
	argument := securitybindings.StripExpression(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression))
	if argument != nil && (ast.IsStringLiteralLike(argument) || ast.IsNumericLiteral(argument)) {
		return argument.Text(), true
	}
	return "", false
}

// DeclarationOf is declarationOf; nil when undefined.
func DeclarationOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(identifier); ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil || symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// PromiseOfThenCallback is promiseOfThenCallback: `promise.then((value) => ...)`: the promise whose settled value
// the callback's first parameter receives. nil when undefined.
func PromiseOfThenCallback(fn *ast.Node) *ast.Node {
	if !ast.IsArrowFunction(fn) && !ast.IsFunctionExpression(fn) {
		return nil
	}
	call := tsx.Parent(fn)
	if !ast.IsCallExpression(call) {
		return nil
	}
	arguments := callArguments(call)
	if len(arguments) == 0 || arguments[0] != fn {
		return nil
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "then" {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

// Array methods whose callback receives each element as its first parameter.
func isElementCallbackMethod(method string) bool {
	switch method {
	case "forEach", "map", "flatMap", "filter", "find", "findLast", "some", "every":
		return true
	}
	return false
}

// ArrayOfElementCallback is arrayOfElementCallback: `items.forEach((item) => ...)` or `items.reduce((total, item) =>
// ..., start)`: the array whose elements the callback parameter at `index` receives, as `for (const item of items)`
// would. nil when undefined.
func ArrayOfElementCallback(fn *ast.Node, index int, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsArrowFunction(fn) && !ast.IsFunctionExpression(fn) {
		return nil
	}
	call := tsx.Parent(fn)
	if !ast.IsCallExpression(call) {
		return nil
	}
	arguments := callArguments(call)
	if len(arguments) == 0 || arguments[0] != fn {
		return nil
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	elementIndex := -1
	if method == "reduce" || method == "reduceRight" {
		elementIndex = 1
	} else if isElementCallbackMethod(method) {
		elementIndex = 0
	}
	if index != elementIndex {
		return nil
	}
	receiverExpression := tsx.Unreparse(callee.Expression())
	receiver := typeChecker.GetTypeAtLocation(receiverExpression)
	cases := []*checker.Type{receiver}
	if receiver.IsUnion() {
		cases = receiver.Types()
	}
	// Untyped request arrays have no method declaration. An explicit non-array method can pass any value.
	if symbol := typeChecker.GetSymbolAtLocation(callee.Name()); symbol != nil && len(symbol.Declarations) > 0 {
		isArray := false
		for _, member := range cases {
			if typeChecker.IsArrayType(member) || checker.IsTupleType(member) {
				isArray = true
				break
			}
		}
		if !isArray {
			return nil
		}
	}
	return receiverExpression
}

const (
	defaultCallerHops  = 3
	extendedCallerHops = 4
)

// CallerHopLimit is callerHopLimit: 3, or 4 when LOADWISE_TAINT_CALL_HOPS says so; panics on any other value like
// the TS throws.
func CallerHopLimit() int {
	setting, isSet := os.LookupEnv("LOADWISE_TAINT_CALL_HOPS")
	if !isSet || setting == "3" {
		return defaultCallerHops
	}
	if setting == "4" {
		return extendedCallerHops
	}
	panic(errors.New("LOADWISE_TAINT_CALL_HOPS must be 3 or 4."))
}

// IsTraced is isTraced: a result that carries taint always has the label and node of the request data it came from.
func IsTraced(result *model.TaintResult) bool {
	return result != nil && result.Taint != "" && result.Label != nil && result.SourceNode != nil
}

// PublicTrace is publicTrace; result must satisfy IsTraced.
func PublicTrace(result *model.TaintResult, expression *ast.Node, typeChecker *checker.Checker) model.Trace {
	flags := typeChecker.GetTypeAtLocation(expression).Flags()
	shape := model.TraceShapeUnknown
	if flags&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		shape = model.TraceShapeUnknown
	} else if flags&checker.TypeFlagsStringLike != 0 {
		shape = model.TraceShapeString
	} else if flags&checker.TypeFlagsObject != 0 {
		shape = model.TraceShapeObject
	}
	sourceKind := "request"
	if result.SourceKind != nil {
		sourceKind = *result.SourceKind
	}
	return model.Trace{
		Label:      *result.Label,
		SourceNode: result.SourceNode,
		SourceKind: sourceKind,
		Hops:       result.Hops,
		Whole:      result.Taint == model.TaintKindWhole,
		Shape:      shape,
		Steps:      result.Steps,
	}
}
