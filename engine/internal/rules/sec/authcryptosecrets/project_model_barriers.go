// Port of lib/security/project-model-barriers.ts.
//
// Whether a traced sink value is covered by the sanitizers and validators `security.models`
// declares. The taint engine is left as it is: a finding is reported exactly as without the
// declarations, and this check then asks whether every traced part of the sink value passes a
// declared function. Anything it cannot follow counts as not covered, so a declaration can hide a
// finding only when no traced part of the value goes around it: a value that is decoded or
// otherwise transformed after the declared function, or held in a binding that something else
// could have changed, is not covered.
package authcryptosecrets

import (
	"context"
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreproject"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintcall"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// traceOrigin is `TraceOrigin`: the expression a trace was asked for, with the sink kind and the request evidence it
// was traced under.
type traceOrigin struct {
	expression     *ast.Node
	sinkKind       model.SinkKind
	parameterModel *model.TaintParameterModel
}

// Barrier is a declared function standing between request data and the sink, and where it does.
type Barrier struct {
	Model coreproject.DeclaredModel
	At    *ast.Node
}

// BarrierWithSinkKind is `Barrier & { sinkKind: SinkKind }`.
type BarrierWithSinkKind struct {
	Barrier
	SinkKind model.SinkKind
}

// BarrierInputs is the `inputs` object of declaredBarrier.
type BarrierInputs struct {
	Models  coreproject.ProjectModels
	Program *compiler.Program
	Taint   model.TaintApi
}

// RuleSinkKinds is ruleSinkKinds of project-model-barriers.ts: the sink kind a rule's declarations use when it differs
// from the kind its trace runs under. A nil value is the TS `undefined`: a rule whose trace only looks for request
// data, so no sanitizer kind fits it.
var RuleSinkKinds = newRuleSinkKinds()

func newRuleSinkKinds() *jskit.Map[string, *model.SinkKind] {
	redirect := model.SinkKindRedirect
	kinds := jskit.NewMap[string, *model.SinkKind]()
	kinds.Set("open-redirect", &redirect)
	kinds.Set("weak-hash", nil)
	kinds.Set("plaintext-password-storage", nil)
	kinds.Set("webhook-body-without-verification", nil)
	return kinds
}

const (
	// The caller hops the taint engine follows by default; a barrier further away is not looked for.
	maxCallerHops = 3
	// Bounds the walk over one sink value, which follows aliases, operands and call sites.
	maxVisitedExpressions = 200
	// The aliases and accesses followed from a field read to the object or array it reads from.
	maxContainerSteps = 8
)

// observedTaint is the TS `{ ...taint, trace, urlControl }`: the same taint API, remembering which expression and sink
// kind each returned trace answers. The TS keeps the answers in a module-level WeakMap keyed by the trace object; the
// Go engine keeps them with the wrapper that produced the trace, since a package-level map would be shared by programs
// that run in parallel. DeclaredBarrier reads them back through the same wrapper.
type observedTaint struct {
	model.TaintApi
	origins map[*model.Trace]traceOrigin
}

func (observed *observedTaint) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	trace := observed.TaintApi.Trace(expression, sinkKind, parameterModel)
	if trace != nil {
		observed.origins[trace] = traceOrigin{expression: expression, sinkKind: sinkKind, parameterModel: parameterModel}
	}
	return trace
}

func (observed *observedTaint) UrlControl(expression *ast.Node) *model.UrlControl {
	control := observed.TaintApi.UrlControl(expression)
	if control != nil {
		if _, known := observed.origins[&control.Trace]; !known {
			observed.origins[&control.Trace] = traceOrigin{expression: expression, sinkKind: model.SinkKindURL}
		}
	}
	return control
}

// ObserveTaint is observeTaint of project-model-barriers.ts.
func ObserveTaint(taint model.TaintApi) model.TaintApi {
	return &observedTaint{TaintApi: taint, origins: map[*model.Trace]traceOrigin{}}
}

// ruleSinkKind: nil is the TS undefined.
func ruleSinkKind(ruleID string, tracedKind model.SinkKind) *model.SinkKind {
	if RuleSinkKinds.Has(ruleID) {
		declared, _ := RuleSinkKinds.Get(ruleID)
		return declared
	}
	return &tracedKind
}

// programChecker is program.getTypeChecker(): the engine's program uses the built-in checker pool, which hands out its
// one checker without locking.
func programChecker(program *compiler.Program) *checker.Checker {
	typeChecker, _ := program.GetTypeChecker(context.Background())
	return typeChecker
}

func isStableVariable(declaration *ast.Node, identifier *ast.Node, program *compiler.Program) bool {
	flags := declaration.Parent.Flags
	if flags&ast.NodeFlagsConst != 0 {
		return true
	}
	if flags&ast.NodeFlagsLet == 0 {
		return false
	}
	typeChecker := programChecker(program)
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	return symbol != nil && scope != nil && !taintpath.IsReassigned(scope, symbol, typeChecker, false, nil)
}

// The parts a composed value is built from; ok is false for syntax whose value is not followed.
func operandsOf(expression *ast.Node) ([]*ast.Node, bool) {
	if ast.IsTemplateExpression(expression) {
		var operands []*ast.Node
		for _, span := range expression.AsTemplateExpression().TemplateSpans.Nodes {
			operands = append(operands, span.Expression())
		}
		return operands, true
	}
	if ast.IsBinaryExpression(expression) {
		return []*ast.Node{expression.AsBinaryExpression().Left, expression.AsBinaryExpression().Right}, true
	}
	if ast.IsConditionalExpression(expression) {
		return []*ast.Node{expression.AsConditionalExpression().WhenTrue, expression.AsConditionalExpression().WhenFalse}, true
	}
	if ast.IsArrayLiteralExpression(expression) {
		var operands []*ast.Node
		for _, element := range expression.Elements() {
			if ast.IsSpreadElement(element) {
				operands = append(operands, element.Expression())
			} else {
				operands = append(operands, element)
			}
		}
		return operands, true
	}
	if !ast.IsObjectLiteralExpression(expression) {
		return nil, false
	}
	var values []*ast.Node
	for _, property := range expression.Properties() {
		// A computed key is data of its own, which the values do not account for.
		if name := property.Name(); name != nil && ast.IsComputedPropertyName(name) {
			return nil, false
		}
		switch {
		case ast.IsPropertyAssignment(property):
			values = append(values, property.Initializer())
		case ast.IsShorthandPropertyAssignment(property):
			values = append(values, property.Name())
		case ast.IsSpreadAssignment(property):
			values = append(values, property.Expression())
		default:
			return nil, false
		}
	}
	return values, true
}

// The parts a call hands on as they are: a conversion to the same text, or pieces joined with
// constants. Every other call can decode, parse or rewrite its input (`decodeURIComponent`,
// `JSON.parse`, `new URL`, `replace`), so what was declared safe is not what comes out. ok is false for undefined.
func passedThrough(call *ast.Node) ([]*ast.Node, bool) {
	callee := securitybindings.StripExpression(call.Expression())
	var parts []*ast.Node
	for _, argument := range tsx.Arguments(call) {
		if ast.IsSpreadElement(argument) {
			parts = append(parts, argument.Expression())
		} else {
			parts = append(parts, argument)
		}
	}
	if ast.IsIdentifier(callee) {
		return parts, callee.Text() == "String" && len(parts) == 1
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil, false
	}
	method := callee.Name().Text()
	if method == "toString" || method == "valueOf" {
		if len(parts) > 0 {
			return nil, false
		}
		return []*ast.Node{callee.Expression()}, true
	}
	if method == "join" {
		if slices.ContainsFunc(parts, func(part *ast.Node) bool { return !ast.IsStringLiteralLike(part) }) {
			return nil, false
		}
		return []*ast.Node{callee.Expression()}, true
	}
	if method == "concat" {
		return append([]*ast.Node{callee.Expression()}, parts...), true
	}
	return nil, false
}

// A rule may trace one piece of a composed value and report that piece alone. The sink still receives
// the whole value, so the search starts from the composition around the piece.
func composedValue(piece *ast.Node) *ast.Node {
	value := piece
	for {
		parent := tsx.Parent(value)
		if parent == nil {
			return value
		}
		joins := ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken
		selects := ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) != value
		if ast.IsTemplateSpan(parent) {
			value = parent.Parent
		} else if joins || selects || ast.IsParenthesizedExpression(parent) || ast.IsArrayLiteralExpression(parent) {
			value = parent
		} else {
			return value
		}
	}
}

// barrierSearch is `BarrierSearch`.
type barrierSearch struct {
	models  coreproject.ProjectModels
	program *compiler.Program
	taint   model.TaintApi
	// tracedKind is the kind the engine traces under, for asking whether a part of the value is traced.
	tracedKind model.SinkKind
	// declaredKind is the kind a declaration must list to count for the rule.
	declaredKind model.SinkKind
	// parameterModel is the request evidence the rule traced with, so that a part reads as traced here as it did
	// there; nil when undefined.
	parameterModel *model.TaintParameterModel
}

func createBarrierSearch(search barrierSearch) func(expression *ast.Node) *Barrier {
	models, program, taint := search.models, search.program, search.taint
	typeChecker := programChecker(program)
	isTraced := func(part *ast.Node) bool {
		return taint.Trace(part, search.tracedKind, search.parameterModel) != nil
	}
	isDeclaredCall := func(call *ast.Node) bool {
		return len(models.DeclaredAt(call.Expression(), authcryptoplaintext.ModelGroupSanitizers)) > 0 ||
			len(models.DeclaredAt(call.Expression(), authcryptoplaintext.ModelGroupValidators)) > 0
	}
	// An expression reached twice (one `const` passed at two call sites) keeps its first answer; one
	// still being worked out is a cycle and covers nothing.
	answers := map[*ast.Node]*Barrier{}
	coversKind := func(declared coreproject.DeclaredModel) bool {
		return slices.Contains(declared.Target.Kinds, search.declaredKind)
	}
	readContext := coreproject.ReadContext{Checker: typeChecker, IsDeclaredCall: isDeclaredCall}

	// The validator saw the value once; a container can be given other contents after that. A primitive
	// binding cannot change in place, and the guard already rules out its reassignment; a primitive field
	// can, through a write to its container or code the container is handed to.
	staysAsChecked := func(read *ast.Node) bool {
		if ast.IsIdentifier(securitybindings.StripExpression(read)) && coreproject.IsPrimitiveType(typeChecker.GetTypeAtLocation(read)) {
			return true
		}
		access := seccore.StaticAccessPath(read)
		return access != nil && coreproject.IsOnlyRead(access.Root, access.Path, readContext)
	}

	validatorGuard := func(read *ast.Node) *Barrier {
		if !models.Has(authcryptoplaintext.ModelGroupValidators) {
			return nil
		}
		validators := map[*ast.Node]coreproject.DeclaredModel{}
		guard := taintpath.DeclaredValidatorGuard(read, read, typeChecker, func(call *ast.Node, argumentIndex int) *model.ValidatorResult {
			for _, candidate := range models.DeclaredAt(call.Expression(), authcryptoplaintext.ModelGroupValidators) {
				declaredArgument := 0
				if candidate.Target.Argument != nil {
					declaredArgument = *candidate.Target.Argument
				}
				if coversKind(candidate) && declaredArgument == argumentIndex {
					validators[call] = candidate
					if candidate.Target.SafeWhen != nil {
						return candidate.Target.SafeWhen
					}
					return &model.ValidatorResult{Boolean: true}
				}
			}
			return nil
		})
		if guard == nil {
			return nil
		}
		declared, found := validators[guard]
		if found && staysAsChecked(read) {
			return &Barrier{Model: declared, At: guard}
		}
		return nil
	}

	// The same for a binding followed back to its initializer or to its callers.
	holdsWhatItWasGiven := func(identifier *ast.Node) bool {
		return coreproject.IsPrimitiveType(typeChecker.GetTypeAtLocation(identifier)) ||
			coreproject.IsOnlyRead(identifier, []string{}, readContext)
	}

	// A field read is followed only into an object or array the code writes out, where each field is
	// a value this search sees. A field of anything else, a sanitizer's result included, is not what
	// the declaration calls safe.
	readsWrittenOutContainer := func(container *ast.Node) bool {
		current := securitybindings.StripExpression(container)
		for steps := 0; steps < maxContainerSteps; steps++ {
			if ast.IsObjectLiteralExpression(current) || ast.IsArrayLiteralExpression(current) {
				return true
			}
			if ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) {
				current = securitybindings.StripExpression(current.Expression())
				continue
			}
			var declaration *ast.Node
			if ast.IsIdentifier(current) {
				if symbol := typeChecker.GetSymbolAtLocation(current); symbol != nil {
					declaration = symbol.ValueDeclaration
				}
			}
			if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
				return false
			}
			current = securitybindings.StripExpression(declaration.Initializer())
		}
		return false
	}

	var barrierOf func(node *ast.Node, hops int) *Barrier

	// Every traced part is covered, and at least one part is traced.
	everyTracedPart := func(parts []*ast.Node, hops int) *Barrier {
		var found *Barrier
		for _, part := range parts {
			if part == nil || !isTraced(part) {
				continue
			}
			barrier := barrierOf(part, hops)
			if barrier == nil {
				return nil
			}
			if found == nil {
				found = barrier
			}
		}
		return found
	}

	// A parameter is covered when its taint arrives through call sites and each one passes a covered
	// value. A parameter that is itself request data (a route handler's `req`) has no such call site.
	callerBarrier := func(parameter *ast.Node, identifier *ast.Node, hops int) *Barrier {
		if hops >= maxCallerHops || parameter.AsParameterDeclaration().DotDotDotToken != nil || parameter.Initializer() != nil {
			return nil
		}
		function := tsx.Parent(parameter)
		var source *ast.Node
		if trace := taint.Trace(identifier, search.tracedKind, search.parameterModel); trace != nil {
			source = trace.SourceNode
		}
		startsInside := source == nil ||
			(ast.GetSourceFileOfNode(source) == ast.GetSourceFileOfNode(function) && source.Pos() >= function.Pos() && source.End() <= function.End())
		if startsInside {
			return nil
		}
		index := slices.Index(tsx.Parameters(function), parameter)
		calls := taintcall.UncappedCallSites(program, function)
		if len(calls) == 0 {
			return nil
		}
		// A spread before the parameter's position hides which argument reaches it.
		for _, call := range calls {
			arguments := tsx.Arguments(call)
			if slices.ContainsFunc(arguments[:min(index+1, len(arguments))], ast.IsSpreadElement) {
				return nil
			}
		}
		parts := make([]*ast.Node, len(calls))
		for position, call := range calls {
			if arguments := tsx.Arguments(call); index < len(arguments) {
				parts[position] = arguments[index]
			}
		}
		return everyTracedPart(parts, hops+1)
	}

	identifierBarrier := func(identifier *ast.Node, hops int) *Barrier {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil || !holdsWhatItWasGiven(identifier) {
			return nil
		}
		if ast.IsParameterDeclaration(declaration) {
			return callerBarrier(declaration, identifier, hops)
		}
		if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil || !ast.IsIdentifier(declaration.Name()) {
			return nil
		}
		if isStableVariable(declaration, identifier, program) {
			return barrierOf(declaration.Initializer(), hops)
		}
		return nil
	}

	// A project function can return request data it read on its own, so only its declaration as a
	// sanitizer covers its result, and one that shares a name with a built-in conversion is not that
	// conversion.
	callBarrier := func(call *ast.Node, hops int) *Barrier {
		for _, declared := range models.DeclaredAt(call.Expression(), authcryptoplaintext.ModelGroupSanitizers) {
			if coversKind(declared) {
				return &Barrier{Model: declared, At: call}
			}
		}
		if signature := typeChecker.GetResolvedSignature(call); signature != nil {
			if declaration := signature.Declaration(); declaration != nil && queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
				return nil
			}
		}
		if parts, ok := passedThrough(call); ok {
			return everyTracedPart(parts, hops)
		}
		return nil
	}

	partBarrier := func(expression *ast.Node, hops int) *Barrier {
		if ast.IsCallExpression(expression) {
			return callBarrier(expression, hops)
		}
		if ast.IsIdentifier(expression) {
			if guard := validatorGuard(expression); guard != nil {
				return guard
			}
			return identifierBarrier(expression, hops)
		}
		if ast.IsPropertyAccessExpression(expression) || ast.IsElementAccessExpression(expression) {
			container := expression.Expression()
			if guard := validatorGuard(expression); guard != nil {
				return guard
			}
			if readsWrittenOutContainer(container) {
				return barrierOf(container, hops)
			}
			return nil
		}
		if operands, ok := operandsOf(expression); ok {
			return everyTracedPart(operands, hops)
		}
		return nil
	}

	barrierOf = func(node *ast.Node, hops int) *Barrier {
		expression := securitybindings.StripExpression(node)
		if _, known := answers[expression]; known || len(answers) >= maxVisitedExpressions {
			return answers[expression]
		}
		answers[expression] = nil
		barrier := partBarrier(expression, hops)
		answers[expression] = barrier
		return barrier
	}

	return func(expression *ast.Node) *Barrier { return barrierOf(expression, 0) }
}

// DeclaredBarrier is declaredBarrier of project-model-barriers.ts: the declared sanitizer or validator that covers
// every traced part of the value `trace` answers for, with the sink kind it is declared for. Nil when some part goes
// around the declarations. The trace is nil when undefined.
func DeclaredBarrier(trace *model.Trace, ruleID string, inputs BarrierInputs) *BarrierWithSinkKind {
	if trace == nil || (!inputs.Models.Has(authcryptoplaintext.ModelGroupSanitizers) && !inputs.Models.Has(authcryptoplaintext.ModelGroupValidators)) {
		return nil
	}
	observed, isObserved := inputs.Taint.(*observedTaint)
	if !isObserved {
		return nil
	}
	origin, known := observed.origins[trace]
	if !known {
		return nil
	}
	sinkKind := ruleSinkKind(ruleID, origin.sinkKind)
	if sinkKind == nil {
		return nil
	}
	search := createBarrierSearch(barrierSearch{
		models:         inputs.Models,
		program:        inputs.Program,
		taint:          inputs.Taint,
		tracedKind:     origin.sinkKind,
		declaredKind:   *sinkKind,
		parameterModel: origin.parameterModel,
	})
	barrier := search(composedValue(origin.expression))
	if barrier == nil {
		return nil
	}
	return &BarrierWithSinkKind{Barrier: *barrier, SinkKind: *sinkKind}
}
