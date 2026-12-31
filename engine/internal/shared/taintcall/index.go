// Demand-driven backward taint: a rule finds a sink, then asks whether the sink argument traces to
// request data. The interface is frozen (security design section 2.1); rule groups depend on
// exactly these three functions.
package taintcall

import (
	"errors"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var sinkKinds = map[model.SinkKind]bool{
	model.SinkKindSQL:              true,
	model.SinkKindNosql:            true,
	model.SinkKindLdap:             true,
	model.SinkKindShell:            true,
	model.SinkKindSecretComparison: true,
	model.SinkKindExecutable:       true,
	model.SinkKindCode:             true,
	model.SinkKindRegex:            true,
	model.SinkKindRegexSubject:     true,
	model.SinkKindURL:              true,
	model.SinkKindRedirect:         true,
	model.SinkKindPath:             true,
	model.SinkKindXpath:            true,
	model.SinkKindArchivePath:      true,
	model.SinkKindHTML:             true,
	model.SinkKindHeader:           true,
	model.SinkKindProtoKey:         true,
	model.SinkKindMassAssignment:   true,
	model.SinkKindTemplate:         true,
	model.SinkKindTrustBoundary:    true,
}

// A cached summaries engine with the hop limit it was cut at.
type cachedSummaries struct {
	summaries queryloopsguard.TaintSummaryEngine
	maxHops   int
}

// summariesSlot is the `WeakMap` entry of one program; cached is nil until summaries were built.
type summariesSlot struct {
	cached *cachedSummaries
}

// Summaries are cut at the caller hop limit, so a different limit needs its own summaries.
var summariesByProgramKey = rule.NewKey[*summariesSlot]("taintcall.summariesByProgram")

func summariesSlotOf(program *compiler.Program) *summariesSlot {
	return summariesByProgramKey.InProgram(rule.ProgramOf(program), func() *summariesSlot { return &summariesSlot{} })
}

func summariesOf(program *compiler.Program, maxHops int) queryloopsguard.TaintSummaryEngine {
	slot := summariesSlotOf(program)
	if slot.cached != nil && slot.cached.maxHops == maxHops {
		return slot.cached.summaries
	}
	summaries := queryloopsguard.CreateSummaries(program)
	slot.cached = &cachedSummaries{summaries: summaries, maxHops: maxHops}
	return summaries
}

// A cached taint API with the hop limit it was built for.
type cachedTaint struct {
	api     *model.TaintApi
	maxHops int
}

// Internal results: { taint } for a tainted value, { container } for a request object whose listed
// fields are tainted, or { parameter: index } for the symbolic parameter of a return summary. Each
// carries steps and hops.
var taintByProgramKey = rule.NewKey[*taintSlot]("taintcall.taintByProgram")

// taintSlot is the `WeakMap` entry of one program; cached is nil until the API was built.
type taintSlot struct {
	cached *cachedTaint
}

// taintApi implements model.TaintApi over the closures createTaint builds.
type taintApi struct {
	trace               func(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace
	isUntracedParameter func(expression *ast.Node) bool
	urlControlOfProgram func(expression *ast.Node) *model.UrlControl
}

func (api *taintApi) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	return api.trace(expression, sinkKind, parameterModel)
}

func (api *taintApi) IsUntracedParameter(expression *ast.Node) bool {
	return api.isUntracedParameter(expression)
}

func (api *taintApi) UrlControl(expression *ast.Node) *model.UrlControl {
	return api.urlControlOfProgram(expression)
}

// optionalName is a `string | undefined` read as a pointer: nil when ok is false.
func optionalName(name string, ok bool) *string {
	if !ok {
		return nil
	}
	return &name
}

// isFunctionOrSourceFile is the scope test `(node) => ts.isFunctionLike(node) || ts.isSourceFile(node)`.
func isFunctionOrSourceFile(node *ast.Node) bool {
	return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
}

// nodeText is `node.getText()`.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// CreateTaint returns the demand-driven backward taint API of a program.
func CreateTaint(program *compiler.Program) *model.TaintApi {
	maxHops := taintpath.CallerHopLimit()
	taintSlotOfProgram := taintByProgramKey.InProgram(rule.ProgramOf(program), func() *taintSlot { return &taintSlot{} })
	if cached := taintSlotOfProgram.cached; cached != nil && cached.maxHops == maxHops {
		return cached.api
	}
	typeChecker := programChecker(program)
	summaries := summariesOf(program, maxHops)
	currentDirectory := program.GetCurrentDirectory()
	step := func(node *ast.Node) model.TraceStep { return taintpath.Step(currentDirectory, node) }
	strip := securitybindings.StripExpression

	var resolve func(node *ast.Node, state model.TaintState) *model.TaintResult
	var resolveExpression ResolveExpression
	var resolveAccess func(expression *ast.Node, next ResolveNext, state model.TaintState) *model.TaintResult
	var resolveIdentifier func(identifier *ast.Node, state model.TaintState) *model.TaintResult
	var resolveBindingWrites func(writes []taintpath.BindingInput, state model.TaintState) *model.TaintResult
	var resolveParameter func(parameter *ast.Node, state model.TaintState) *model.TaintResult
	var parameterFromCalls func(parameter *ast.Node, index int, state model.TaintState) *model.TaintResult
	var resolveBinding func(element *ast.Node, state model.TaintState) *model.TaintResult
	var resolveLoopVariable func(declaration *ast.Node, state model.TaintState) *model.TaintResult
	var resolveVariable func(declaration *ast.Node, identifier *ast.Node, state model.TaintState) *model.TaintResult
	var resolveCall func(call *ast.Node, state model.TaintState) *model.TaintResult
	var resolveValidated func(call *ast.Node, validated *model.SchemaCall, state model.TaintState) *model.TaintResult

	resolveCached := CreateResolutionCache(
		// Type annotations on aliases, fields and return values do not validate input at runtime.
		func(expression *ast.Node, state model.TaintState) *model.TaintResult {
			if ast.IsBinaryExpression(expression) && taintpath.IsPrunedType(expression, typeChecker) {
				return nil
			}
			return resolveExpression(expression, state)
		},
		&summaryState{
			incompleteEvents: summaries.IncompleteEvents,
			summaryDepth:     summaries.SummaryDepth,
			summaryEpoch:     summaries.SummaryEpoch,
		},
	)
	callInputs := CreateCallInputs(typeChecker, maxHops, func(node *ast.Node, state model.TaintState) *model.TaintResult {
		return resolve(node, state)
	})
	mappedCapture, resolvePropagation, returnedArgument := callInputs.MappedCapture, callInputs.ResolvePropagation, callInputs.ReturnedArgument
	shapes := CreateShapeFlows(shapeFlowContext{
		checker:   typeChecker,
		summaries: summaries,
		resolve: func(node *ast.Node, state model.TaintState) *model.TaintResult {
			return resolve(node, state)
		},
		step: step,
	})

	source := func(taintKind model.TaintKind, label string, node *ast.Node, hops int) *model.TaintResult {
		oneLineLabel := taintpath.OneLine(label, MaxLabelLength)
		return &model.TaintResult{Taint: taintKind, Label: &oneLineLabel, SourceNode: node, Hops: hops, Steps: []model.TraceStep{step(node)}}
	}

	archiveSource := func(found *model.ParameterSource, node *ast.Node, hops int) *model.TaintResult {
		if found == nil {
			return nil
		}
		result := source(found.Taint, found.Label, node, hops)
		result.Container = found.Container
		archiveEntry := "archive-entry"
		result.SourceKind = &archiveEntry
		return result
	}

	withStep := func(result *model.TaintResult, node *ast.Node) *model.TaintResult {
		if result == nil {
			return nil
		}
		stepped := *result
		stepped.Steps = append(slices.Clone(result.Steps), step(node))
		return &stepped
	}

	// One element of an iterated value.
	elementOf := func(iterated *model.TaintResult) *model.TaintResult {
		if iterated != nil && iterated.Container != nil {
			element := iterated.Container.Element
			if element == nil {
				return nil
			}
			return &model.TaintResult{Container: &element.TaintContainer, Label: iterated.Label, Hops: iterated.Hops, Steps: iterated.Steps}
		}
		return taintpath.PartOf(iterated, false)
	}

	projectBinding := func(
		result *model.TaintResult,
		names []taintpath.BindingSegment,
		element *ast.Node,
		state model.TaintState,
	) *model.TaintResult {
		for _, name := range names {
			if result == nil {
				return nil
			}
			if name.Kind == taintpath.BindingSegmentRest {
				result = taintpath.RestProjection(result, name.Rest)
				continue
			}
			fieldName := optionalName(name.Name, name.Kind == taintpath.BindingSegmentName)
			if result.Container != nil {
				var field *model.TaintField
				if fieldName == nil || jskit.IsASCIIDigits(*fieldName) {
					field = result.Container.Element
				} else if result.Container.Fields != nil {
					field, _ = result.Container.Fields.Get(*fieldName)
				}
				if field == nil {
					return nil
				}
				if field.Taint != "" {
					projected := source(field.Taint, nodeText(boundTarget(element)), element, result.Hops)
					projected.SourceKind = result.SourceKind
					projected.Steps = append(slices.Clone(result.Steps), step(element))
					result = projected
				} else {
					container := *result
					container.Container = &field.TaintContainer
					result = &container
				}
			} else if result.ObjectFields != nil && result.Wrapper == nil {
				result = ObjectField(result, fieldName)
			} else if fieldName != nil && result.Taint == model.TaintKindWhole && isRouteNumber(result.SourceNode, *fieldName, element, typeChecker) {
				return nil
			} else {
				result = BoundField(result, fieldName, state.SinkKind, program)
			}
		}
		return withStep(result, element)
	}

	// A `let` object literal that is later reassigned another literal: a field is tainted when any
	// write that can reach the use taints it.
	withLaterFields := func(
		initial *model.TaintResult,
		declaration *ast.Node,
		identifier *ast.Node,
		state model.TaintState,
	) *model.TaintResult {
		scope := tsx.FindAncestor(declaration, isFunctionOrSourceFile)
		if scope == nil || initial.ObjectFields == nil {
			return initial
		}
		result := initial
		for _, assignment := range taint.AssignmentsTo(declaration, scope, typeChecker) {
			if tsx.Unreparse(assignment.AsBinaryExpression().Left) == identifier {
				continue
			}
			assigned := taintpath.PartOf(resolve(assignment.AsBinaryExpression().Right, state), true)
			if assigned != nil && assigned.ObjectFields == nil {
				return withStep(assigned, assignment)
			}
			if assigned != nil {
				result = taintpath.EitherField(result, assigned)
			}
		}
		return result
	}

	// `const record = {}; record.name = req.body.name`: the literal is not the whole value once a field
	// is written, so each tainted write adds its field. A tainted computed-key write taints every
	// field. A value tainted as a whole already covers every field.
	withFieldWrites := func(
		initial *model.TaintResult,
		declaration *ast.Node,
		use *ast.Node,
		state model.TaintState,
		reaches func(assignment *ast.Node) bool,
	) *model.TaintResult {
		if initial != nil && initial.ObjectFields == nil {
			return initial
		}
		initializer := strip(declaration.Initializer())
		if initializer == nil || (!ast.IsObjectLiteralExpression(initializer) && !IsNullRecordCall(initializer, typeChecker)) {
			return initial
		}
		scope := tsx.FindAncestor(declaration, isFunctionOrSourceFile)
		if scope == nil {
			return initial
		}
		var escaped *bool
		mayEscape := func() bool {
			if escaped == nil {
				value := EscapedBefore(declaration, scope, use, typeChecker)
				escaped = &value
			}
			return *escaped
		}
		result := initial
		if result != nil && result.UnknownObjectField != nil && result.CleanObjectFields != nil &&
			result.CleanObjectFields.Len() > 0 && mayEscape() {
			cleared := *result
			cleared.CleanObjectFields = nil
			result = &cleared
		}
		writes := taint.FieldWritesTo(declaration, scope, typeChecker)
		for _, write := range writes {
			path, assignment := write.Path, write.Assignment
			if len(path) == 1 && path[0] == nil {
				path = []*string{comparedKey(assignment, typeChecker)}
			}
			if reaches != nil && !reaches(assignment) {
				continue
			}
			sequential := taint.AlwaysOverwrites(assignment, declaration)
			loopCarried := LoopCarriedBeforeInitializer(declaration, assignment, use)
			if loopCarried && OverwrittenBeforeReadInLoop(writes, taint.FieldWrite{Path: path, Assignment: assignment}, declaration, use) {
				continue
			}
			if sequential && assignment.Pos() >= use.End() &&
				EnclosesWithoutCallback(tsx.Parent(tsx.Parent(assignment)), use) && !loopCarried {
				continue
			}
			written := withStep(taintpath.PartOf(resolve(assignment.AsBinaryExpression().Right, state), true), assignment)
			// A loop-carried write after the read still runs before the next iteration's read, so a later
			// unconditional overwrite replaces it.
			replace := sequential && (assignment.End() <= use.Pos() || loopCarried) && (written != nil || !mayEscape())
			if written == nil && !replace {
				continue
			}
			result = UpdateField(result, path, written, replace)
		}
		return result
	}

	resolve = func(node *ast.Node, state model.TaintState) *model.TaintResult {
		expression := strip(node)
		if expression == nil {
			return nil
		}
		return resolveCached(expression, state)
	}

	isEscapingTag := func(expression *ast.Node, kind model.SinkKind) bool {
		if kind == model.SinkKindLdap {
			return taintpath.IsLdapFilterTag(expression, typeChecker)
		}
		if kind != model.SinkKindHTML && kind != model.SinkKindSQL {
			return false
		}
		tag := coresyntaxast.ImportedMember(expression, typeChecker)
		if kind == model.SinkKindHTML {
			return tag != nil && tag.Module == "hono/html" && tag.Exported != nil && *tag.Exported == "html"
		}
		return tag != nil && tag.Exported != nil && *tag.Exported == "sql" &&
			slices.Contains([]string{"drizzle-orm", "kysely", "@prisma/client"}, tag.Module)
	}

	resolveExpression = func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		next := func(node *ast.Node) *model.TaintResult { return resolve(node, state) }
		if ast.IsTemplateExpression(expression) {
			if taintpath.StringIsSafe(state.SinkKind) {
				return nil
			}
			var spans []*ast.Node
			for _, span := range expression.AsTemplateExpression().TemplateSpans.Nodes {
				spans = append(spans, span.Expression())
			}
			return First(spans, next, false)
		}
		if ast.IsTaggedTemplateExpression(expression) {
			tagged := expression.AsTaggedTemplateExpression()
			if isEscapingTag(tagged.Tag, state.SinkKind) {
				return nil
			}
			return next(tagged.Template)
		}
		if ast.IsBinaryExpression(expression) {
			return ResolveBinary(expression, next, First)
		}
		if ast.IsConditionalExpression(expression) {
			return First(taintpath.ConditionalAllowlistBranches(expression, typeChecker, state.SinkKind), next, true)
		}
		if ast.IsPropertyAccessExpression(expression) || ast.IsElementAccessExpression(expression) {
			return resolveAccess(expression, next, state)
		}
		if ast.IsIdentifier(expression) {
			return resolveIdentifier(expression, state)
		}
		if ast.IsCallExpression(expression) {
			return resolveCall(expression, state)
		}
		if ast.IsNewExpression(expression) {
			constructor := strip(tsx.Unreparse(expression.Expression()))
			arguments := tsx.Arguments(expression)
			if taintpath.IsUrlConstructor(constructor, typeChecker, "URL") {
				return First(arguments, next, false)
			}
			if taintpath.IsUrlConstructor(constructor, typeChecker, "URLSearchParams") {
				return taintpath.PartOf(next(argumentAt(arguments, 0)), false)
			}
			return nil
		}
		if ast.IsObjectLiteralExpression(expression) {
			return ObjectLiteralResult(expression, next)
		}
		if ast.IsArrayLiteralExpression(expression) {
			return First(expression.Elements(), next, false)
		}
		if ast.IsSpreadElement(expression) {
			return next(expression.Expression())
		}
		if expression.Kind == ast.KindThisKeyword {
			if egg := taintpath.EggInstance(enclosingClass(expression), typeChecker); egg != nil {
				label := nodeText(expression)
				return &model.TaintResult{Container: egg, Label: &label, Hops: state.Hops, Steps: []model.TraceStep{step(expression)}}
			}
		}
		return nil
	}

	resolveAccess = func(expression *ast.Node, next ResolveNext, state model.TaintState) *model.TaintResult {
		propertyName, hasName := taintpath.PropertyName(expression)
		name := optionalName(propertyName, hasName)
		if name != nil && *name == "length" {
			return nil
		}
		if taintpath.IsGuarded(expression, expression, typeChecker, state.SinkKind) {
			return nil
		}
		if ast.IsPropertyAccessExpression(expression) {
			if accessed := shapes.ResolveAccessor(expression, state); accessed != nil {
				return accessed
			}
		}
		receiver := next(expression.Expression())
		if receiver == nil {
			return nil
		}
		// A return summary tells only that an argument reaches the returned object, not which field it reaches.
		if name != nil && receiver.Container == nil && receiver.ObjectFields == nil && receiver.Wrapper == nil {
			if call := returnedObjectCall(expression.Expression(), typeChecker); call != nil && Propagation(call, typeChecker) == nil {
				if fn := summaries.LocalCallee(call); fn != nil && leavesFieldClean(fn, *name, state, summaries, resolve) {
					return nil
				}
			}
		}
		if receiver.Wrapper != nil {
			return withStep(FieldOf(receiver, name, state.SinkKind, program), expression)
		}
		if receiver.ObjectFields != nil {
			return withStep(ObjectField(receiver, name), expression)
		}
		if receiver.Container != nil {
			var field *model.TaintField
			if name == nil || jskit.IsASCIIDigits(*name) {
				field = receiver.Container.Element
			} else if receiver.Container.Fields != nil {
				field, _ = receiver.Container.Fields.Get(*name)
			}
			if field == nil {
				return nil
			}
			label := nodeText(expression)
			if field.Taint != "" {
				result := source(field.Taint, label, expression, receiver.Hops)
				result.SourceKind = receiver.SourceKind
				result.Steps = append(slices.Clone(receiver.Steps), step(expression))
				return result
			}
			container := *receiver
			container.Container = &field.TaintContainer
			container.Label = &label
			return &container
		}
		if name != nil && receiver.Taint == model.TaintKindWhole && isRouteNumber(receiver.SourceNode, *name, expression, typeChecker) {
			return nil
		}
		// `req.body` read as `req.body.name`, `@Body() dto` read as `@Body() dto.name`.
		field := FieldOf(receiver, name, state.SinkKind, program)
		if field == nil || receiver.Label == nil || *receiver.Label == "" {
			return field
		}
		receiverLabel := *receiver.Label
		original := tsx.Unreparse(expression.Expression())
		stripped := strip(original)
		receiverText := nodeText(stripped)
		if len(receiverLabel) >= len(receiverText) && receiverLabel[len(receiverLabel)-len(receiverText):] == receiverText {
			prefix := ""
			if receiverText != "" {
				prefix = jskit.Slice(receiverLabel, 0, jskit.Length(receiverLabel)-jskit.Length(receiverText))
			}
			label := taintpath.OneLine(prefix+nodeText(expression), MaxLabelLength)
			labelled := *field
			labelled.Label = &label
			return &labelled
		}
		if receiver.Hops == 0 {
			return field
		}
		if original != stripped {
			receiverText = nodeText(original)
		}
		suffix := jskit.SliceFrom(nodeText(expression), jskit.Length(receiverText))
		label := taintpath.OneLine(receiverLabel+suffix, MaxLabelLength)
		labelled := *field
		labelled.Label = &label
		return withStep(&labelled, expression)
	}

	resolveIdentifier = func(identifier *ast.Node, state model.TaintState) *model.TaintResult {
		declaration := taintpath.DeclarationOf(identifier, typeChecker)
		if declaration == nil {
			return nil
		}
		if (ast.IsParameterDeclaration(declaration) || ast.IsVariableDeclaration(declaration) || ast.IsBindingElement(declaration)) &&
			taintpath.IsGuarded(identifier, identifier, typeChecker, state.SinkKind) {
			return nil
		}
		if ast.IsParameterDeclaration(declaration) {
			return resolveParameter(declaration, state)
		}
		if ast.IsBindingElement(declaration) ||
			(ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst == 0) {
			writes := taintpath.BindingWritesBefore(declaration, identifier, typeChecker)
			if writes != nil {
				bound := resolveBindingWrites(writes.Inputs, state)
				if ast.IsBindingElement(declaration) {
					return bound
				}
				last := writes.Last
				fields := withFieldWrites(bound, declaration, identifier, state, func(write *ast.Node) bool {
					return last == nil || taintpath.WritesAfter(write, last, identifier)
				})
				var lastValue *ast.Node
				if last != nil {
					lastValue = last.AsBinaryExpression().Right
				}
				return shapes.WithAppends(fields, declaration, identifier, state, lastValue)
			}
		}
		if ast.IsBindingElement(declaration) {
			return resolveBinding(declaration, state)
		}
		if ast.IsVariableDeclaration(declaration) {
			return resolveVariable(declaration, identifier, state)
		}
		return nil
	}

	resolveBindingWrites = func(writes []taintpath.BindingInput, state model.TaintState) *model.TaintResult {
		traceDeclaration := func(declaration *ast.Node) *model.TaintResult {
			if ast.IsBindingElement(declaration) {
				return resolveBinding(declaration, state)
			}
			initializer := declaration.Initializer()
			if initializer != nil {
				return withStep(resolve(initializer, state), declaration)
			}
			return withStep(resolveLoopVariable(declaration, state), declaration)
		}
		traceWrite := func(write taintpath.BindingWrite) *model.TaintResult {
			input := taintpath.AssignmentInput(write)
			return projectBinding(resolve(input.Value, state), input.Names, write.Assignment, state)
		}
		var reachable *model.TaintResult
		for _, write := range writes {
			var traced *model.TaintResult
			if write.Write == nil {
				traced = traceDeclaration(write.Declaration)
			} else {
				traced = traceWrite(*write.Write)
			}
			if traced != nil {
				reachable = taintpath.EitherField(reachable, traced)
			}
		}
		return reachable
	}

	resolveParameter = func(parameter *ast.Node, state model.TaintState) *model.TaintResult {
		fn := tsx.Parent(parameter)
		index := slices.Index(tsx.Parameters(fn), parameter)
		if state.Summary != nil {
			if state.Summary.Fn == fn && state.Summary.Index == index {
				return &model.TaintResult{Parameter: &index, Steps: []model.TraceStep{}, Hops: 0}
			}
			return nil
		}
		if state.Closure == fn {
			return nil
		}
		if state.SinkKind == model.SinkKindArchivePath {
			if archive := archiveSource(taintpath.ArchiveParameter(parameter, typeChecker), parameter, state.Hops); archive != nil {
				return archive
			}
		}
		if settled := promiseSettled(index, fn); settled != nil {
			return withStep(resolve(settled, state), parameter)
		}
		if array := taintpath.ArrayOfElementCallback(fn, index, typeChecker); array != nil {
			return withStep(elementOf(resolve(array, state)), parameter)
		}
		parameterModel := state.ParameterModel
		if parameterModel != nil && parameterModel.Declaration == parameter {
			label := nodeText(parameter.Name())
			return &model.TaintResult{
				Container: &parameterModel.Container,
				Label:     &label,
				Hops:      state.Hops,
				Steps:     []model.TraceStep{step(parameter)},
			}
		}
		var found *model.ParameterSource
		decided := false
		if state.SinkKind != model.SinkKindArchivePath {
			found, decided = taintpath.ParameterSource(parameter, typeChecker, state.SinkKind)
		}
		if decided && found == nil {
			return nil
		}
		if found != nil && found.Container != nil {
			label := found.Label
			return &model.TaintResult{Container: found.Container, Label: &label, Hops: state.Hops, Steps: []model.TraceStep{step(parameter)}}
		}
		// A whole Nest parameter keeps its declaration, so fields its DTO class validates can be pruned
		// on access.
		if found != nil {
			result := source(found.Taint, found.Label, parameter, state.Hops)
			result.Dto = parameter
			return result
		}
		return parameterFromCalls(parameter, index, state)
	}

	parameterFromCalls = func(parameter *ast.Node, index int, state model.TaintState) *model.TaintResult {
		fn := tsx.Parent(parameter)
		if state.Hops >= maxHops {
			if summaries.HasNamedCalls(fn) {
				taintpath.RecordTaintLimit(program, taintpath.TaintLimitCallDepth, parameter)
			}
			return nil
		}
		nextState := state
		nextState.Hops = state.Hops + 1
		restFields := jskit.NewMap[string, *model.TaintResult]()
		pinned := state.DefaultCall
		for pinned != nil && pinned.Fn != fn {
			pinned = pinned.Outer
		}
		var calls []*ast.Node
		if pinned != nil {
			calls = []*ast.Node{pinned.Call}
		} else {
			calls = summaries.CallSites(fn)
		}
		for _, call := range calls {
			if parameter.AsParameterDeclaration().DotDotDotToken != nil {
				taintpath.CollectRestArguments(call, index, restFields, func(item *ast.Node) *model.TaintResult {
					return withStep(taintpath.PartOf(resolve(item, nextState), true), call)
				})
				continue
			}
			input := taintpath.ParameterInput(parameter, argumentAt(tsx.Arguments(call), index), call, typeChecker)
			inputState := nextState
			if input != nil && input == tsx.Unreparse(parameter.Initializer()) {
				inputState.DefaultCall = &model.TaintDefaultCall{Fn: fn, Call: call, Outer: state.DefaultCall}
			}
			result := resolve(input, inputState)
			if result != nil && (result.Taint != "" || result.Container != nil || (result.SourceKind != nil && *result.SourceKind == "archive-entry")) {
				stepped := *result
				stepped.Steps = append(slices.Clone(result.Steps), step(call), step(parameter))
				return &stepped
			}
		}
		return withStep(taintpath.ArgumentsRecord(restFields), parameter)
	}

	// `const { body: { name } } = req`: the property path below the bound value, outermost first.
	resolveBinding = func(element *ast.Node, state model.TaintState) *model.TaintResult {
		fallback := taintpath.SelectedBindingDefault(element, typeChecker)
		if fallback != nil {
			return withStep(resolve(fallback, state), element)
		}
		path := taintpath.BindingPath(element)
		current := path.Current
		var result *model.TaintResult
		if ast.IsParameterDeclaration(current) {
			result = resolveParameter(current, state)
		} else if ast.IsVariableDeclaration(current) && current.Initializer() != nil {
			result = resolve(current.Initializer(), state)
		} else if ast.IsVariableDeclaration(current) {
			result = resolveLoopVariable(current, state)
		}
		return projectBinding(result, path.Names, element, state)
	}

	// `for (const item of items)`: an element of the iterated value.
	resolveLoopVariable = func(declaration *ast.Node, state model.TaintState) *model.TaintResult {
		loop := declaration.Parent.Parent
		if !ast.IsForOfStatement(loop) && !ast.IsForInStatement(loop) {
			return nil
		}
		if state.SinkKind == model.SinkKindArchivePath {
			if archive := archiveSource(taintpath.ArchiveLoopEntry(declaration, typeChecker), declaration, state.Hops); archive != nil {
				return archive
			}
		}
		return elementOf(resolve(loop.Expression(), state))
	}

	resolveVariable = func(declaration *ast.Node, identifier *ast.Node, state model.TaintState) *model.TaintResult {
		isConst := declaration.Parent.Flags&ast.NodeFlagsConst != 0
		if declaration.Initializer() == nil {
			loop := resolveLoopVariable(declaration, state)
			if loop != nil || isConst {
				return withStep(loop, declaration)
			}
		} else {
			fields := withFieldWrites(resolve(declaration.Initializer(), state), declaration, identifier, state, nil)
			initial := shapes.WithAppends(fields, declaration, identifier, state, nil)
			if isConst {
				return withStep(initial, declaration)
			}
			if initial != nil && initial.ObjectFields != nil {
				return withStep(withLaterFields(initial, declaration, identifier, state), declaration)
			}
			if initial != nil {
				return withStep(initial, declaration)
			}
		}
		// `let` and `var`: any write in the same function can taint the variable.
		scope := tsx.FindAncestor(declaration, isFunctionOrSourceFile)
		if scope == nil {
			return nil
		}
		for _, assignment := range taint.AssignmentsTo(declaration, scope, typeChecker) {
			if tsx.Unreparse(assignment.AsBinaryExpression().Left) == identifier {
				continue
			}
			assigned := withStep(taintpath.PartOf(resolve(assignment.AsBinaryExpression().Right, state), true), assignment)
			if assigned != nil {
				return assigned
			}
		}
		return nil
	}

	// `searchParams`, `new URLSearchParams(...)` or an awaited `formData()`, whose `get` reads one of the values.
	isKeyedRequestData := func(expression *ast.Node) bool {
		value := strip(expression)
		seen := map[*ast.Node]bool{}
		for ast.IsIdentifier(value) && !seen[value] {
			seen[value] = true
			if isSearchParamsBinding(taintpath.DeclarationOf(value, typeChecker)) {
				return true
			}
			initializer := sharedmisc.ConstInitializer(value, typeChecker)
			if initializer == nil {
				return false
			}
			value = strip(initializer)
		}
		if ast.IsCallExpression(value) {
			name, hasName := coresyntaxast.StaticMemberName(strip(tsx.Unreparse(value.Expression())))
			return hasName && name == "formData"
		}
		if ast.IsNewExpression(value) {
			return taintpath.IsUrlConstructor(strip(tsx.Unreparse(value.Expression())), typeChecker, "URLSearchParams")
		}
		name, hasName := coresyntaxast.StaticMemberName(value)
		return hasName && name == "searchParams"
	}

	resolveCall = func(call *ast.Node, state model.TaintState) *model.TaintResult {
		if taintpath.IsNumericCall(call, typeChecker) {
			return nil
		}
		if state.SinkKind == model.SinkKindRegex && taintpath.IsRegexEscape(call, typeChecker) {
			return nil
		}
		if state.SinkKind == model.SinkKindLdap && taintpath.IsLdapFilterEscape(call, typeChecker) {
			return nil
		}
		if !state.Decoded && taintpath.StripsSinkSyntax(call, state.SinkKind, typeChecker) {
			return nil
		}
		callee := strip(tsx.Unreparse(call.Expression()))
		if ast.IsPropertyAccessExpression(callee) {
			receiver := resolve(callee.Expression(), state)
			var returned *model.TaintField
			if receiver != nil && receiver.Container != nil && receiver.Container.Calls != nil {
				returned, _ = receiver.Container.Calls.Get(callee.Name().Text())
			}
			if receiver != nil && returned != nil {
				result := source(returned.Taint, nodeText(call), call, receiver.Hops)
				result.Steps = append(slices.Clone(receiver.Steps), step(call))
				return result
			}
			if receiver != nil && keyedReaders[callee.Name().Text()] && isKeyedRequestData(callee.Expression()) {
				return taintpath.PartOf(receiver, false)
			}
		}
		if headers := taintpath.NextHeadersCall(call, typeChecker); headers != nil {
			return &model.TaintResult{Container: headers.Container, Label: &headers.Label, SourceNode: call, Hops: state.Hops, Steps: []model.TraceStep{step(call)}}
		}
		if h3 := taintpath.H3SourceCall(call, typeChecker); h3 != nil {
			if h3.Container != nil {
				label := h3.Label
				return &model.TaintResult{Container: h3.Container, Label: &label, SourceNode: call, Hops: state.Hops, Steps: []model.TraceStep{step(call)}}
			}
			result := source(h3.Taint, h3.Label, call, state.Hops)
			result.Steps = []model.TraceStep{step(call)}
			return result
		}
		if validated := SchemaCall(call, typeChecker); validated != nil {
			return resolveValidated(call, validated, state)
		}
		if IsSanitizingCall(call, state.SinkKind, program) {
			return nil
		}
		if captured := mappedCapture(call, callee, state); captured != nil {
			return withStep(captured, call)
		}
		if propagated := Propagation(call, typeChecker); propagated != nil {
			return resolvePropagation(call, callee, *propagated, state)
		}
		fn := summaries.LocalCallee(call)
		if fn == nil {
			return nil
		}
		// Inside a return summary the nested lookup is bounded by the summaries' own cycle guard and
		// depth limit.
		// The kind only keys the summaries, which differ below a decoder.
		summaryKind := state.SinkKind
		if state.Decoded {
			summaryKind += "+decoded"
		}
		indexes := summaries.ReturnSummary(fn, summaryKind, func(expression *ast.Node, index int) bool {
			return resolve(expression, model.TaintState{SinkKind: state.SinkKind, Hops: 0, Summary: &model.SummaryState{Fn: fn, Index: index}, Decoded: state.Decoded}) != nil
		})
		for _, index := range indexes {
			if result := returnedArgument(call, fn, index, state); result != nil {
				return withStep(result, call)
			}
		}
		if state.Summary != nil {
			return nil
		}
		return shapes.ResolveCaptured(call, fn, state)
	}

	// A schema that only admits numbers, booleans, dates, fixed values or a closed alphabet returns
	// clean data. A recognized parser with an open or unknown output retains its input provenance.
	resolveValidated = func(call *ast.Node, validated *model.SchemaCall, state model.TaintState) *model.TaintResult {
		var shape *model.SchemaShape
		if validated.Schema != nil {
			sinkKind := state.SinkKind
			shape = SchemaShape(validated.Schema, typeChecker, 0, &sinkKind)
		}
		if (shape != nil && shape.Kind == "closed") || validated.Input == nil {
			return nil
		}
		if state.SinkKind == model.SinkKindMassAssignment && shape != nil && shape.Kind == "object" && !shape.KeepsUnknownFields {
			return nil
		}
		parsed := resolve(validated.Input, state)
		if parsed == nil {
			var fallback *ast.Node
			if shape != nil {
				fallback = shape.Fallback
			}
			parsed = resolve(fallback, state)
		}
		result := taintpath.PartOf(parsed, true)
		if result == nil {
			return nil
		}
		validatedResult := *result
		validatedResult.Schema = shape
		validatedResult.Wrapper = nil
		if validated.Wrapper != "" {
			wrapper := validated.Wrapper
			validatedResult.Wrapper = &wrapper
		}
		validatedResult.Dto = nil
		return withStep(&validatedResult, call)
	}

	trace := func(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
		if !sinkKinds[sinkKind] {
			panic(errors.New("Unknown sink kind: " + string(sinkKind)))
		}
		result := resolve(expression, model.TaintState{SinkKind: sinkKind, Hops: 0, ParameterModel: parameterModel})
		// Promote the object only at a URL boundary so unlisted properties still use the field model.
		if result != nil && result.Container != nil && result.Container.UrlTarget && (sinkKind == model.SinkKindURL || sinkKind == model.SinkKindRedirect) {
			if HasFixedH3Url(expression, result.SourceNode, typeChecker) {
				return nil
			}
			promoted := *result
			promoted.Taint = model.TaintKindScalar
			result = &promoted
		}
		if !taintpath.IsTraced(result) {
			return nil
		}
		publicTrace := taintpath.PublicTrace(result, strip(tsx.Unreparse(expression)), typeChecker)
		return &publicTrace
	}

	isUntracedParameter := func(expression *ast.Node) bool {
		node := strip(tsx.Unreparse(expression))
		visited := map[*ast.Node]bool{}
		for node != nil && ast.IsIdentifier(node) && !visited[node] {
			visited[node] = true
			declaration := taintpath.DeclarationOf(node, typeChecker)
			if declaration == nil {
				return false
			}
			if ast.IsParameterDeclaration(declaration) {
				_, decided := taintpath.ParameterSource(declaration, typeChecker, "")
				return !decided && resolve(node, model.TaintState{SinkKind: model.SinkKindCode, Hops: 0}) == nil
			}
			if ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
				node = strip(tsx.Unreparse(declaration.Initializer()))
			} else {
				node = nil
			}
		}
		return false
	}

	var api model.TaintApi = &taintApi{
		trace:               trace,
		isUntracedParameter: isUntracedParameter,
		urlControlOfProgram: taintpath.CreateUrlControl(typeChecker, trace, strip),
	}
	taintSlotOfProgram.cached = &cachedTaint{api: &api, maxHops: maxHops}
	return &api
}

// keyedReaders read values out of a `URLSearchParams` or `FormData`.
var keyedReaders = map[string]bool{"get": true, "getAll": true, "entries": true}

// isSearchParamsBinding: `const { searchParams } = new URL(request.url)`, under whatever local name.
func isSearchParamsBinding(declaration *ast.Node) bool {
	if declaration == nil || !ast.IsBindingElement(declaration) || !ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
		return false
	}
	name := declaration.PropertyName()
	if name == nil {
		name = declaration.Name()
	}
	return ast.IsIdentifier(name) && name.Text() == "searchParams"
}

// boundTarget is what a binding element or a destructuring assignment writes to.
func boundTarget(element *ast.Node) *ast.Node {
	if ast.IsBindingElement(element) {
		return element.Name()
	}
	return element.AsBinaryExpression().Left
}

// promiseSettled is `index === 0 && promiseOfThenCallback(fn)`: nil when undefined or false.
func promiseSettled(index int, fn *ast.Node) *ast.Node {
	if index != 0 {
		return nil
	}
	return taintpath.PromiseOfThenCallback(fn)
}

// UncappedCallSites returns the call sites of fn when its name is not capped; nil for undefined. Review rules must not
// infer a guard from a partial set of indexed callers.
func UncappedCallSites(program *compiler.Program, fn *ast.Node) []*ast.Node {
	cached := summariesSlotOf(program).cached
	if cached == nil {
		return nil
	}
	return cached.summaries.UncappedCallSites(fn)
}
