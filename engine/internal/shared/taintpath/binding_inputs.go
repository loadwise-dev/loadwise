// Port of lib/security/taint/binding-inputs.ts.
package taintpath

import (
	"slices"
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taint"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// RestSelector is `number | Set<string>`: the array index a rest element starts at (IsIndex) or the object keys it excludes.
type RestSelector struct {
	IsIndex bool
	Index   int
	Names   *jskit.Set[string]
}

// BindingSegmentKind says which variant of the TS `string | RestSelector | undefined` a BindingSegment holds.
type BindingSegmentKind int

const (
	// BindingSegmentUndefined is an unreadable key (TS `undefined`).
	BindingSegmentUndefined BindingSegmentKind = iota
	BindingSegmentName
	BindingSegmentRest
)

// BindingSegment is `string | RestSelector | undefined`.
type BindingSegment struct {
	Kind BindingSegmentKind
	Name string
	Rest RestSelector
}

// BindingWrite is a field assignment: the assignment (a BinaryExpression) and the path it writes.
type BindingWrite struct {
	Assignment *ast.Node
	Path       []BindingSegment
}

// BindingInput is `BindingWrite | BindingElement | VariableDeclaration`: Write is set for a write, otherwise Declaration.
type BindingInput struct {
	Write       *BindingWrite
	Declaration *ast.Node
}

// BindingWritesResult is the object bindingWritesBefore returns.
type BindingWritesResult struct {
	Inputs []BindingInput
	// Last is the last definite assignment (BinaryExpression), nil when undefined.
	Last *ast.Node
}

// AssignmentInputResult is the object assignmentInput returns.
type AssignmentInputResult struct {
	Value *ast.Node
	Names []BindingSegment
}

// BindingPathResult is the object bindingPath returns; Current is the BindingElement, ParameterDeclaration or VariableDeclaration.
type BindingPathResult struct {
	Names   []BindingSegment
	Current *ast.Node
}

// A call, or a `new` expression whose argument list may be omitted (`new Box`): the Go form of the TS ArgumentList
// type is the call node itself, read through callArguments.

func nameSegment(name string) BindingSegment {
	return BindingSegment{Kind: BindingSegmentName, Name: name}
}

// optionalNameSegment is a `string | undefined` segment: undefined when ok is false.
func optionalNameSegment(name string, ok bool) BindingSegment {
	if !ok {
		return BindingSegment{Kind: BindingSegmentUndefined}
	}
	return nameSegment(name)
}

// withSegment is `[...path, segment]`.
func withSegment(path []BindingSegment, segment BindingSegment) []BindingSegment {
	return append(slices.Clip(path), segment)
}

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if text[index] < '0' || text[index] > '9' {
			return false
		}
	}
	return true
}

func usesUndefined(value *ast.Node, typeChecker *checker.Checker) bool {
	node := ast.SkipOuterExpressions(value, ast.OEKAll)
	return ast.IsVoidExpression(node) || coresyntaxast.IsUnshadowedGlobal(node, "undefined", typeChecker)
}

// ParameterInput is parameterInput; call is a CallExpression or NewExpression (its arguments may be omitted).
func ParameterInput(parameter *ast.Node, argument *ast.Node, call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	omitted := argument == nil || usesUndefined(argument, typeChecker)
	if omitted && !slices.ContainsFunc(callArguments(call), ast.IsSpreadElement) {
		return tsx.Unreparse(parameter.Initializer())
	}
	return argument
}

// Object.prototype's own property names, which `name in Object.prototype` finds.
func inObjectPrototype(name string) bool {
	switch name {
	case "constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__", "__lookupSetter__",
		"isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf", "__proto__", "toLocaleString":
		return true
	}
	return false
}

// SelectedBindingDefault is selectedBindingDefault: only select the default when the literal itself establishes that
// the field is absent or undefined. nil when undefined.
func SelectedBindingDefault(element *ast.Node, typeChecker *checker.Checker) *ast.Node {
	initializer := tsx.Unreparse(element.Initializer())
	if initializer == nil || !ast.IsObjectBindingPattern(element.Parent) {
		return nil
	}
	declaration := element.Parent.Parent
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	object := ast.SkipOuterExpressions(tsx.Unreparse(declaration.Initializer()), ast.OEKAll)
	key := element.AsBindingElement().PropertyName
	if key == nil {
		key = element.Name()
	}
	if ast.IsObjectBindingPattern(key) || ast.IsArrayBindingPattern(key) || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	name, ok := coresyntaxast.StaticPropertyName(key, nil)
	if !ok || name == "" {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if unknown {
		return nil
	}
	if property != nil {
		if ast.IsPropertyAssignment(property) && usesUndefined(tsx.Unreparse(property.Initializer()), typeChecker) {
			return initializer
		}
		return nil
	}
	if inObjectPrototype(name) {
		return nil
	}
	for _, entry := range object.Properties() {
		if !ast.IsPropertyAssignment(entry) {
			continue
		}
		if entryName, entryOk := coresyntaxast.StaticPropertyName(entry.Name(), nil); entryOk && entryName == "__proto__" {
			return nil
		}
	}
	return initializer
}

// assignmentTargets is the generator of the same name: it calls yield for every `[declaration, path]` it yields.
func assignmentTargets(expression *ast.Node, typeChecker *checker.Checker, path []BindingSegment, yield func(target *ast.Node, path []BindingSegment)) {
	target := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsIdentifier(target) {
		var symbol *ast.Symbol
		if parent := tsx.Parent(target); ast.IsShorthandPropertyAssignment(parent) {
			symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = typeChecker.GetSymbolAtLocation(target)
		}
		if symbol != nil && symbol.ValueDeclaration != nil {
			yield(symbol.ValueDeclaration, path)
		}
		return
	}
	if ast.IsBinaryExpression(target) && target.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		assignmentTargets(target.AsBinaryExpression().Left, typeChecker, path, yield)
		return
	}
	if ast.IsArrayLiteralExpression(target) {
		for index, element := range target.Elements() {
			if ast.IsSpreadElement(element) {
				rest := BindingSegment{Kind: BindingSegmentRest, Rest: RestSelector{IsIndex: true, Index: index}}
				assignmentTargets(element.Expression(), typeChecker, withSegment(path, rest), yield)
			} else {
				assignmentTargets(element, typeChecker, withSegment(path, nameSegment(strconv.Itoa(index))), yield)
			}
		}
		return
	}
	if !ast.IsObjectLiteralExpression(target) {
		return
	}
	omitted := jskit.NewSet[string]()
	for _, property := range target.Properties() {
		field, hasField := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if hasField {
			omitted.Add(field)
		}
		if ast.IsSpreadAssignment(property) {
			rest := BindingSegment{Kind: BindingSegmentRest, Rest: RestSelector{Names: omitted}}
			assignmentTargets(property.Expression(), typeChecker, withSegment(path, rest), yield)
		}
		if ast.IsShorthandPropertyAssignment(property) {
			assignmentTargets(property.Name(), typeChecker, withSegment(path, optionalNameSegment(field, hasField)), yield)
		}
		if ast.IsPropertyAssignment(property) {
			assignmentTargets(tsx.Unreparse(property.Initializer()), typeChecker, withSegment(path, optionalNameSegment(field, hasField)), yield)
		}
	}
}

// writesByChecker is the TS WeakMap keyed by checker, then by block.
var writesByChecker = rule.NewKey[map[*ast.Node]map[*ast.Node][]BindingWrite]("taintpath.binding-writes")

// AssignmentInput is assignmentInput: select literal elements before array taint is merged across siblings.
func AssignmentInput(write BindingWrite) AssignmentInputResult {
	value := ast.SkipOuterExpressions(tsx.Unreparse(write.Assignment.AsBinaryExpression().Right), ast.OEKAll)
	index := 0
	for _, name := range write.Path {
		if name.Kind != BindingSegmentName {
			break
		}
		if ast.IsArrayLiteralExpression(value) && isDigits(name.Name) {
			position, _ := jskit.ToNumber(name.Name)
			elements := value.Elements()
			if position >= float64(len(elements)) || slices.ContainsFunc(elements[:int(position)+1], ast.IsSpreadElement) {
				break
			}
			value = ast.SkipOuterExpressions(elements[int(position)], ast.OEKAll)
		} else if ast.IsObjectLiteralExpression(value) {
			property, unknown := coresyntaxast.EffectiveProperty(value, name.Name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
			if property == nil || unknown || !ast.IsPropertyAssignment(property) {
				break
			}
			value = ast.SkipOuterExpressions(tsx.Unreparse(property.Initializer()), ast.OEKAll)
		} else {
			break
		}
		index++
	}
	return AssignmentInputResult{Value: value, Names: write.Path[index:]}
}

func jumpBefore(body *ast.Node, initializer *ast.Node) bool {
	var scan func(node *ast.Node) bool
	scan = func(node *ast.Node) bool {
		if node.Pos() >= initializer.Pos() || ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsBreakStatement(node) || ast.IsContinueStatement(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, scan)
	}
	return scan(body)
}

// branchOutcome is the `boolean | undefined` branchExecution returns.
type branchOutcome int

const (
	branchUnknown branchOutcome = iota
	branchRuns
	branchSkipped
)

func branchOf(runs bool) branchOutcome {
	if runs {
		return branchRuns
	}
	return branchSkipped
}

func branchExecution(parent *ast.Node, child *ast.Node, initializer *ast.Node) branchOutcome {
	if ast.IsForStatement(parent) && parent.AsForStatement().Initializer == child {
		return branchRuns
	}
	// A prior break/continue can skip even the first iteration's initializer.
	if ast.IsDoStatement(parent) {
		if jumpBefore(child, initializer) {
			return branchUnknown
		}
		return branchRuns
	}
	if ast.IsWhileStatement(parent) || ast.IsForStatement(parent) {
		var test *ast.Node
		if ast.IsWhileStatement(parent) {
			test = parent.AsWhileStatement().Expression
		} else {
			test = parent.AsForStatement().Condition
		}
		kind := ast.KindUnknown
		if test != nil {
			kind = ast.SkipOuterExpressions(test, ast.OEKAll).Kind
		}
		if kind == ast.KindFalseKeyword {
			return branchSkipped
		}
		if test == nil || kind == ast.KindTrueKeyword {
			if jumpBefore(child, initializer) {
				return branchUnknown
			}
			return branchRuns
		}
		return branchUnknown
	}
	if !ast.IsIfStatement(parent) {
		return branchUnknown
	}
	ifStatement := parent.AsIfStatement()
	condition := ast.SkipOuterExpressions(ifStatement.Expression, ast.OEKAll).Kind
	if condition == ast.KindTrueKeyword {
		return branchOf(ifStatement.ThenStatement == child)
	}
	if condition == ast.KindFalseKeyword {
		return branchOf(ifStatement.ElseStatement == child)
	}
	return branchUnknown
}

// bindingInitializationResult is the `{ end, possible }` bindingInitialization returns.
type bindingInitializationResult struct {
	end      int
	possible bool
}

// bindingInitialization is whether a hoisted declaration's initializer actually supersedes a write in this block.
func bindingInitialization(declaration *ast.Node, use *ast.Node, block *ast.Node) *bindingInitializationResult {
	binding := declaration
	for ast.IsBindingElement(binding) {
		binding = binding.Parent.Parent
	}
	if !ast.IsVariableDeclaration(binding) || binding.End() > use.Pos() {
		return nil
	}
	container := binding.Parent.Parent
	var loop *ast.Node
	if ast.IsForOfStatement(container) || ast.IsForInStatement(container) {
		loop = container
	}
	// The iterated expression is read before the loop binds anything.
	if loop != nil {
		if use.Pos() < loop.Statement().Pos() {
			return nil
		}
	} else if binding.Initializer() == nil {
		return nil
	}
	statement := binding.Parent
	if loop != nil || ast.IsVariableStatement(container) {
		statement = container
	}
	// A loop that iterates nothing leaves the earlier value for a use after it.
	possible := loop != nil && use.Pos() >= loop.End()
	for child := statement; child.Parent != block; child = child.Parent {
		parent := child.Parent
		if parent == nil || ast.IsFunctionLike(parent) {
			return nil
		}
		if ast.IsBlock(parent) {
			continue
		}
		executes := branchExecution(parent, child, statement)
		if executes == branchSkipped {
			return nil
		}
		if executes == branchRuns {
			continue
		}
		possible = true
	}
	return &bindingInitializationResult{end: binding.End(), possible: possible}
}

// writtenOutside is whether a callback or another function writes the variable; such a write can run between the
// last plain overwrite and the use.
func writtenOutside(declaration *ast.Node, owner *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if scope == nil {
		return true
	}
	return slices.ContainsFunc(taint.AssignmentsTo(declaration, scope, typeChecker), func(assignment *ast.Node) bool {
		return tsx.FindAncestor(assignment, ast.IsFunctionLike) != owner
	})
}

func assignmentStatements(block *ast.Node, typeChecker *checker.Checker) map[*ast.Node][]BindingWrite {
	scopes := writesByChecker.InChecker(typeChecker, func() map[*ast.Node]map[*ast.Node][]BindingWrite {
		return map[*ast.Node]map[*ast.Node][]BindingWrite{}
	})
	if cached, ok := scopes[block]; ok {
		return cached
	}
	writes := map[*ast.Node][]BindingWrite{}
	var visit func(statement *ast.Node)
	visit = func(statement *ast.Node) {
		if ast.IsFunctionLike(statement) {
			return
		}
		if ast.IsExpressionStatement(statement) {
			assignment := ast.SkipOuterExpressions(tsx.Unreparse(statement.Expression()), ast.OEKAll)
			if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
				return
			}
			assignmentTargets(assignment.AsBinaryExpression().Left, typeChecker, nil, func(target *ast.Node, path []BindingSegment) {
				writes[target] = append(writes[target], BindingWrite{Assignment: assignment, Path: path})
			})
			return
		}
		tsx.ForEachChild(statement, visit)
	}
	visit(block)
	scopes[block] = writes
	return writes
}

// reachesUse: a nested write may supply the value after a branch but cannot erase the original value.
func reachesUse(assignment *ast.Node, use *ast.Node, block *ast.Node) bool {
	for child := assignment; child != block; child = child.Parent {
		parent := child.Parent
		if ast.IsIfStatement(parent) && parent.Pos() <= use.Pos() && use.End() <= parent.End() && child.End() <= use.Pos() {
			return false
		}
		if branchExecution(parent, child, assignment) == branchSkipped {
			return false
		}
	}
	return true
}

// BindingWritesBefore is bindingWritesBefore; nil when the TS returns undefined.
func BindingWritesBefore(declaration *ast.Node, use *ast.Node, typeChecker *checker.Checker) *BindingWritesResult {
	block := tsx.FindAncestor(use, func(node *ast.Node) bool {
		return ast.IsSourceFile(node) || (ast.IsBlock(node) && ast.IsFunctionLike(tsx.Parent(node)))
	})
	if block == nil {
		return nil
	}
	writes := assignmentStatements(block, typeChecker)
	initialization := bindingInitialization(declaration, use, block)
	start := -1
	if initialization != nil && !initialization.possible {
		start = initialization.end
	}
	var preceding []BindingWrite
	for _, write := range writes[declaration] {
		if write.Assignment.Pos() >= start && write.Assignment.End() <= use.Pos() && reachesUse(write.Assignment, use, block) {
			preceding = append(preceding, write)
		}
	}
	var last *BindingWrite
	for index := len(preceding) - 1; index >= 0; index-- {
		statement := tsx.FindAncestor(preceding[index].Assignment, ast.IsExpressionStatement)
		var parent *ast.Node
		if statement != nil {
			parent = statement.Parent
		}
		if parent != nil && (ast.IsBlock(parent) || ast.IsSourceFile(parent)) && parent.Pos() <= use.Pos() && use.End() <= parent.End() {
			last = &preceding[index]
			break
		}
	}
	hasPathWrite := slices.ContainsFunc(preceding, func(write BindingWrite) bool { return len(write.Path) > 0 })
	if last == nil && !hasPathWrite {
		return nil
	}
	owner := tsx.FindAncestor(use, ast.IsFunctionLike)
	// A plain `let id = …; id = parseInt(id, 10);` takes the value of its last `=` statement before
	// the use in the same function. A callback beside the write may run after a later write, so other
	// plain variable uses, and any variable also written from another function, keep the engine's
	// existing variable analysis.
	overwritesVariable := ast.IsVariableDeclaration(declaration) && last != nil && !writtenOutside(declaration, owner, typeChecker)
	if !(ast.IsBindingElement(declaration) || overwritesVariable || hasPathWrite) {
		return nil
	}
	// A conditional or compound write after the last definite value can still supply input.
	possibleStart := start
	if last != nil {
		possibleStart = last.Assignment.End()
	}
	var possible []*ast.Node
	for _, assignment := range taint.AssignmentsTo(declaration, block, typeChecker) {
		if assignment.Pos() >= possibleStart && assignment.End() <= use.Pos() && tsx.FindAncestor(assignment, ast.IsFunctionLike) == owner {
			possible = append(possible, assignment)
		}
	}
	var inputs []BindingInput
	if last != nil {
		inputs = append(inputs, BindingInput{Write: last})
	} else {
		inputs = append(inputs, BindingInput{Declaration: declaration})
	}
	for index := range preceding {
		write := &preceding[index]
		if len(write.Path) > 0 && (last == nil || write.Assignment.Pos() >= last.Assignment.End()) {
			inputs = append(inputs, BindingInput{Write: write})
		}
	}
	for _, assignment := range possible {
		inputs = append(inputs, BindingInput{Write: &BindingWrite{Assignment: assignment, Path: []BindingSegment{}}})
	}
	if initialization != nil && initialization.possible && last != nil && last.Assignment.End() < initialization.end {
		inputs = append(inputs, BindingInput{Declaration: declaration})
	}
	result := &BindingWritesResult{Inputs: inputs}
	if last != nil {
		result.Last = last.Assignment
	}
	return result
}

// WritesAfter is writesAfter: whether a field write changes the value bound by `last`. A function nested beside the
// use may run between them; a write in a function around the use is ordered by `last` itself.
func WritesAfter(assignment *ast.Node, last *ast.Node, use *ast.Node) bool {
	writer := tsx.FindAncestor(assignment, ast.IsFunctionLike)
	if writer == tsx.FindAncestor(use, ast.IsFunctionLike) {
		return assignment.Pos() >= last.End() && assignment.End() <= use.Pos()
	}
	return writer != nil && tsx.FindAncestor(use, func(node *ast.Node) bool { return node == writer }) == nil
}

func bindingKey(element *ast.Node) (string, bool) {
	property := element.AsBindingElement().PropertyName
	if property == nil {
		property = element.Name()
	}
	if ast.IsObjectBindingPattern(property) || ast.IsArrayBindingPattern(property) {
		return "", false
	}
	return coresyntaxast.StaticPropertyName(property, nil)
}

// BindingPath is bindingPath.
func BindingPath(element *ast.Node) BindingPathResult {
	var names []BindingSegment
	current := element
	for ast.IsBindingElement(current) {
		pattern := current.Parent
		dotDotDot := current.AsBindingElement().DotDotDotToken != nil
		if ast.IsArrayBindingPattern(pattern) {
			index := slices.Index(pattern.Elements(), current)
			if dotDotDot {
				names = append(names, BindingSegment{Kind: BindingSegmentRest, Rest: RestSelector{IsIndex: true, Index: index}})
			} else {
				names = append(names, nameSegment(strconv.Itoa(index)))
			}
		} else if dotDotDot {
			excluded := jskit.NewSet[string]()
			for _, item := range pattern.Elements() {
				if item.AsBindingElement().DotDotDotToken != nil {
					continue
				}
				if name, ok := bindingKey(item); ok {
					excluded.Add(name)
				}
			}
			names = append(names, BindingSegment{Kind: BindingSegmentRest, Rest: RestSelector{Names: excluded}})
		} else {
			name, ok := bindingKey(current)
			names = append(names, optionalNameSegment(name, ok))
		}
		current = pattern.Parent
	}
	slices.Reverse(names)
	return BindingPathResult{Names: names, Current: current}
}

// RestProjection is restProjection; nil when the TS returns undefined.
func RestProjection(result *model.TaintResult, selector RestSelector) *model.TaintResult {
	if result.ObjectFields == nil {
		return result
	}
	fields := jskit.NewMap[string, *model.TaintResult]()
	result.ObjectFields.Each(func(name string, field *model.TaintResult) {
		if selector.IsIndex {
			if !isDigits(name) {
				return
			}
			number, _ := jskit.ToNumber(name)
			if number >= float64(selector.Index) {
				fields.Set(jskit.NumberToString(number-float64(selector.Index)), field)
			}
		} else if !selector.Names.Has(name) {
			fields.Set(name, field)
		}
	})
	unknownObjectField := result.UnknownObjectField
	first := unknownObjectField
	if values := fields.Values(); len(values) > 0 {
		first = values[0]
	}
	cleanObjectFields := jskit.NewSet[string]()
	if !selector.IsIndex {
		for _, name := range selector.Names.Values() {
			cleanObjectFields.Add(name)
		}
		if result.CleanObjectFields != nil {
			for _, name := range result.CleanObjectFields.Values() {
				cleanObjectFields.Add(name)
			}
		}
	}
	if first == nil {
		return nil
	}
	skipped := 0
	if result.ObjectSteps != nil {
		skipped = *result.ObjectSteps
	}
	steps := append(slices.Clone(first.Steps), result.Steps[min(skipped, len(result.Steps)):]...)
	projection := *first
	projection.Steps = steps
	projection.ObjectFields = fields
	projection.UnknownObjectField = unknownObjectField
	projection.CleanObjectFields = cleanObjectFields
	objectSteps := len(first.Steps)
	projection.ObjectSteps = &objectSteps
	return &projection
}

// ArgumentsRecord is argumentsRecord; nil when fields is empty.
func ArgumentsRecord(fields *jskit.Map[string, *model.TaintResult]) *model.TaintResult {
	values := fields.Values()
	if len(values) == 0 {
		return nil
	}
	record := *values[0]
	record.ObjectFields = fields
	objectSteps := len(values[0].Steps)
	record.ObjectSteps = &objectSteps
	return &record
}

// CollectRestArguments is collectRestArguments; call is a CallExpression or NewExpression. It fills fields.
func CollectRestArguments(call *ast.Node, index int, fields *jskit.Map[string, *model.TaintResult], trace func(item *ast.Node) *model.TaintResult) {
	list := callArguments(call)
	if slices.ContainsFunc(list[:min(index, len(list))], ast.IsSpreadElement) {
		return
	}
	for offset, item := range list[min(index, len(list)):] {
		if ast.IsSpreadElement(item) {
			break
		}
		if field := trace(item); field != nil {
			fields.Set(strconv.Itoa(offset), field)
		}
	}
}
