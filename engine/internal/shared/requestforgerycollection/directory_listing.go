// Port of lib/security/request-forgery/directory-listing.ts.
package requestforgerycollection

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintcall"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var directorySegment = jsre.MustCompile(`^[\w.-]+$`, "")

// memberAccess is the `{ call, receiver }` object memberCall returns.
type memberAccess struct {
	call     *ast.Node
	receiver *ast.Node
}

// memberCall returns nil where the TypeScript returns undefined; method "" is the omitted argument.
func memberCall(expression *ast.Node, method string) *memberAccess {
	call := strip(expression)
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || ast.IsOptionalChain(call) {
		return nil
	}
	if method != "" && callee.Name().Text() != method {
		return nil
	}
	return &memberAccess{call: call, receiver: tsx.Unreparse(callee.Expression())}
}

func directoryMethod(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	access := memberCall(expression, "")
	if access == nil || access.receiver.Kind != ast.KindThisKeyword || len(tsx.Arguments(access.call)) > 0 {
		return nil
	}
	if signature := typeChecker.GetResolvedSignature(access.call); signature != nil {
		method := signature.Declaration()
		if method != nil && ast.IsMethodDeclaration(method) && method.Body() != nil {
			return method
		}
	}
	return nil
}

// The projected field must still be the original directory entry on every return.
func projectsEntry(callback *ast.Node, key string, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(callback) || callback.Modifiers() != nil {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) != 1 ||
		parameters[0].AsParameterDeclaration().DotDotDotToken != nil ||
		parameters[0].Initializer() != nil {
		return false
	}
	entry := parameters[0].Name()
	if !ast.IsIdentifier(entry) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(entry)
	values := queryloopsguard.ReturnedExpressions(callback)
	if symbol == nil || isReassigned(callback.Body(), symbol, typeChecker) || len(values) == 0 {
		return false
	}
	projected := false
	for _, value := range values {
		row := strip(value)
		if row.Kind == ast.KindNullKeyword {
			continue
		}
		if !ast.IsObjectLiteralExpression(row) {
			return false
		}
		field, unknown := coresyntaxast.EffectiveProperty(row, key, nil, 0)
		if unknown || field == nil {
			return false
		}
		if ast.IsShorthandPropertyAssignment(field) {
			if typeChecker.GetShorthandAssignmentValueSymbol(field) != symbol {
				return false
			}
		} else if !ast.IsPropertyAssignment(field) || !secmisc.SameValue(tsx.Unreparse(field.Initializer()), entry, typeChecker) {
			return false
		}
		projected = true
	}
	return projected
}

func listsDirectory(method *ast.Node, directory *ast.Node, key string, context *model.SecurityRuleContext) bool {
	if method.Parent != directory.Parent || method.Body() == nil || len(tsx.Statements(method.Body())) != 1 {
		return false
	}
	result := tsx.Statements(method.Body())[0]
	if !ast.IsReturnStatement(result) {
		return false
	}
	resultExpression := tsx.Unreparse(result.Expression())
	filter := memberCall(resultExpression, "filter")
	if filter != nil {
		filterArguments := tsx.Arguments(filter.call)
		if len(filterArguments) != 1 || !ast.IsArrowFunction(filterArguments[0]) {
			return false
		}
		predicate := filterArguments[0]
		predicateParameters := tsx.Parameters(predicate)
		if len(predicateParameters) != 1 ||
			!ast.IsIdentifier(predicateParameters[0].Name()) ||
			!ast.IsIdentifier(predicate.Body()) ||
			!secmisc.SameValue(predicate.Body(), predicateParameters[0].Name(), context.Checker) {
			return false
		}
	}
	mappingSource := resultExpression
	if filter != nil {
		mappingSource = filter.receiver
	}
	mapping := memberCall(mappingSource, "map")
	if mapping == nil {
		return false
	}
	mappingArguments := tsx.Arguments(mapping.call)
	if len(mappingArguments) != 1 || !projectsEntry(mappingArguments[0], key, context.Checker) {
		return false
	}
	listing := memberCall(mapping.receiver, "readdirSync")
	if listing == nil || len(tsx.Arguments(listing.call)) != 1 {
		return false
	}
	library := context.LibraryCall(listing.call)
	if library == nil || library.Module == nil || (*library.Module != "fs" && *library.Module != "fs-extra") {
		return false
	}
	return directoryMethod(tsx.Arguments(listing.call)[0], context.Checker) == directory
}

func listedNames(names *ast.Node, service *ast.Node, directory *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	mapping := memberCall(sharedmisc.ConstInitializer(names, typeChecker), "map")
	if mapping == nil || len(tsx.Arguments(mapping.call)) != 1 {
		return false
	}
	projection := tsx.Arguments(mapping.call)[0]
	if !ast.IsArrowFunction(projection) || projection.Modifiers() != nil {
		return false
	}
	projectionParameters := tsx.Parameters(projection)
	if len(projectionParameters) != 1 ||
		projectionParameters[0].Initializer() != nil ||
		projectionParameters[0].AsParameterDeclaration().DotDotDotToken != nil ||
		!ast.IsPropertyAccessExpression(projection.Body()) {
		return false
	}
	row := projectionParameters[0].Name()
	if !ast.IsIdentifier(row) || !secmisc.SameValue(tsx.Unreparse(projection.Body().Expression()), row, typeChecker) {
		return false
	}
	listing := memberCall(mapping.receiver, "")
	if listing == nil || len(tsx.Arguments(listing.call)) > 0 || !secmisc.SameValue(listing.receiver, service, typeChecker) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(service)
	if symbol == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(service).AsNode(), typeChecker) {
		if reference != service && reference != listing.receiver {
			return false
		}
	}
	var method *ast.Node
	if signature := typeChecker.GetResolvedSignature(listing.call); signature != nil {
		method = signature.Declaration()
	}
	return method != nil && ast.IsMethodDeclaration(method) &&
		listsDirectory(method, directory, projection.Body().Name().Text(), context)
}

func guardedByListing(call *ast.Node, directory *ast.Node, trace *model.Trace, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	var service *ast.Node
	if access := memberCall(call, ""); access != nil {
		service = access.receiver
	}
	value := nodeAt(tsx.Arguments(call), 0)
	if service == nil || !ast.IsIdentifier(service) || sharedmisc.ConstInitializer(service, typeChecker) == nil || !ast.IsIdentifier(value) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil {
		return false
	}
	binding := symbol.ValueDeclaration
	if binding == nil || !ast.IsBindingElement(binding) || binding.Initializer() != nil ||
		binding.AsBindingElement().DotDotDotToken != nil {
		return false
	}
	declaration := binding.Parent.Parent
	if !ast.IsVariableDeclaration(declaration) ||
		tsx.Unreparse(declaration.Initializer()) != trace.SourceNode ||
		!coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	return taintpath.IsGuardedByCondition(call, func(condition *ast.Node, truth bool) bool {
		check := memberCall(condition, "includes")
		if !truth || check == nil || len(tsx.Arguments(check.call)) != 1 ||
			!secmisc.SameValue(tsx.Arguments(check.call)[0], value, typeChecker) {
			return false
		}
		names := check.receiver
		if !ast.IsIdentifier(names) || !listedNames(names, service, directory, context) {
			return false
		}
		namesSymbol := typeChecker.GetSymbolAtLocation(names)
		if namesSymbol == nil {
			return false
		}
		list := namesSymbol.ValueDeclaration
		if list == nil || !ast.IsVariableDeclaration(list) || !ast.IsIdentifier(list.Name()) {
			return false
		}
		references := coresyntaxast.ReferencesOf(list.Name(), ast.GetSourceFileOfNode(names).AsNode(), typeChecker)
		return len(references) == 1 && references[0] == names
	})
}

// DirectoryListingReason returns "" where the TypeScript returns undefined (every reason is non-empty).
// A resolved service may still be replaced at runtime, so retain the review warning.
func DirectoryListingReason(sink *ast.Node, argument *ast.Node, trace *model.Trace, context *model.SecurityRuleContext) string {
	if trace.Hops != 1 || !ast.IsIdentifier(argument) {
		return ""
	}
	typeChecker := context.Checker
	join := sharedmisc.ConstInitializer(argument, typeChecker)
	if !pathCall(join, "join", context) || len(tsx.Arguments(join)) < 2 {
		return ""
	}
	joinArguments := tsx.Arguments(join)
	root := joinArguments[0]
	segment := joinArguments[1]
	suffix := joinArguments[2:]
	if !ast.IsIdentifier(segment) {
		return ""
	}
	for _, part := range suffix {
		if !(ast.IsStringLiteralLike(part) && directorySegment.Test(part.Text()) && part.Text() != "..") {
			return ""
		}
	}
	directory := directoryMethod(root, typeChecker)
	if directory == nil || context.Taint.Trace(root, model.SinkKindPath, nil) != nil {
		return ""
	}
	method := tsx.FindAncestor(sink, ast.IsFunctionLike)
	if method == nil || !ast.IsMethodDeclaration(method) || method.Body() == nil || method.Parent != directory.Parent {
		return ""
	}
	parameter := nodeAt(tsx.Parameters(method), 0)
	if parameter == nil || !ast.IsIdentifier(parameter.Name()) ||
		parameter.AsParameterDeclaration().DotDotDotToken != nil || parameter.Initializer() != nil {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(parameter.Name())
	if symbol == nil || isReassigned(method.Body(), symbol, typeChecker) {
		return ""
	}
	if !secmisc.SameValue(segment, parameter.Name(), typeChecker) {
		fallback := sharedmisc.ConstInitializer(segment, typeChecker)
		if fallback == nil || !ast.IsBinaryExpression(fallback) {
			return ""
		}
		fallbackBinary := fallback.AsBinaryExpression()
		if fallbackBinary.OperatorToken.Kind != ast.KindQuestionQuestionToken ||
			!secmisc.SameValue(tsx.Unreparse(fallbackBinary.Left), parameter.Name(), typeChecker) ||
			context.Taint.Trace(tsx.Unreparse(fallbackBinary.Right), model.SinkKindPath, nil) != nil {
			return ""
		}
	}
	calls := taintcall.UncappedCallSites(context.Program.TS, method)
	dynamic := []*ast.Node{}
	for _, call := range calls {
		callArguments := tsx.Arguments(call)
		if len(callArguments) > 0 && !ast.IsStringLiteralLike(callArguments[0]) {
			dynamic = append(dynamic, call)
		}
	}
	if len(dynamic) == 1 && guardedByListing(dynamic[0], directory, trace, context) {
		return "The caller checks this value against directory names listed by the same service. Verify that the service binding and storage root remain stable."
	}
	return ""
}
