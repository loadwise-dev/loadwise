// Property reads that run project code: a getter (`get value() { return input; }`) and a field a
// class constructor assigns (`this.input = input`) on an instance created in view (`new Box(x)`).
package taintcall

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// FieldInput is an expression that can hold the field's value; with InConstructor, read inside that constructor.
type FieldInput struct {
	Expression *ast.Node
	// InConstructor is nil when undefined.
	InConstructor *ast.Node
}

// AccessorReadResult is the TypeScript interface AccessorRead: the project getter an access calls, and the instance its
// `this` refers to when created in view. Renamed because the function accessorRead takes the name AccessorRead.
type AccessorReadResult struct {
	// Returned is nil when undefined.
	Returned []*ast.Node
	// FieldInputs is nil when undefined.
	FieldInputs []FieldInput
	// Instance is nil when undefined.
	Instance *model.TaintInstance
}

func classOf(node *ast.Node) *ast.Node {
	if ast.IsClassDeclaration(node) || ast.IsClassExpression(node) {
		return node
	}
	return nil
}

// `new Box(x)` or a const bound to it: the instance whose class is `classNode`.
func creationOf(receiver *ast.Node, classNode *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := securitybindings.StripExpression(tsx.Unreparse(receiver))
	if ast.IsIdentifier(node) {
		symbol := typeChecker.GetSymbolAtLocation(node)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return nil
		}
		declaration := symbol.ValueDeclaration
		if !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		if !onlyReadsMembers(declaration, typeChecker) {
			return nil
		}
		node = securitybindings.StripExpression(tsx.Unreparse(declaration.Initializer()))
	}
	if node == nil || !ast.IsNewExpression(node) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(node.Expression()))
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol != nil && symbol.ValueDeclaration == classNode {
		return node
	}
	return nil
}

var membersOnlyReadKey = rule.NewKey[map[*ast.Node]bool]("taintcall.membersOnlyRead")

// Whether every use of the instance variable reads or calls one of its members. A write such as
// `box.value = 'ls'`, or passing `box` where other code can write it, would replace what the
// constructor stored, so such an instance, or an exported one, is not treated as created in view.
func onlyReadsMembers(declaration *ast.Node, typeChecker *checker.Checker) bool {
	membersOnlyRead := membersOnlyReadKey.InChecker(typeChecker, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	if cached, found := membersOnlyRead[declaration]; found {
		return cached
	}
	name := declaration.Name()
	scope := tsx.FindAncestor(declaration.Parent, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	exported := ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0
	readsOnly := ast.IsIdentifier(name) && scope != nil && !exported
	if readsOnly && scope != nil && ast.IsIdentifier(name) {
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if !readsOnly {
				return
			}
			if ast.IsIdentifier(node) &&
				node != name &&
				node.Text() == name.Text() &&
				taintpath.DeclarationOf(node, typeChecker) == declaration {
				readsOnly = isMemberRead(node)
			}
			tsx.ForEachChild(node, visit)
		}
		visit(scope)
	}
	membersOnlyRead[declaration] = readsOnly
	return readsOnly
}

func isMemberRead(identifier *ast.Node) bool {
	access := tsx.Parent(identifier)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != identifier {
		return false
	}
	user := tsx.Parent(access)
	if ast.IsBinaryExpression(user) {
		return tsx.Unreparse(user.AsBinaryExpression().Left) != access || !ast.IsAssignmentOperator(user.AsBinaryExpression().OperatorToken.Kind)
	}
	if ast.IsPrefixUnaryExpression(user) || ast.IsPostfixUnaryExpression(user) {
		return !isIncrementOperator(unaryOperator(user))
	}
	return !ast.IsDeleteExpression(user) && !isDestructuringTarget(access)
}

// unaryOperator is `node.operator` of a prefix or postfix unary expression.
func unaryOperator(node *ast.Node) ast.Kind {
	if ast.IsPrefixUnaryExpression(node) {
		return node.AsPrefixUnaryExpression().Operator
	}
	return node.AsPostfixUnaryExpression().Operator
}

func isIncrementOperator(operator ast.Kind) bool {
	return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
}

// `[box.value] = values`, `({ name: box.value } = record)` or `for (box.value of values)`.
func isDestructuringTarget(node *ast.Node) bool {
	target := node
	for {
		parent := tsx.Parent(target)
		if ast.IsArrayLiteralExpression(parent) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsSpreadElement(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == target) {
			target = parent
			continue
		}
		break
	}
	user := tsx.Parent(target)
	if ast.IsForOfStatement(user) || ast.IsForInStatement(user) {
		return tsx.Unreparse(user.Initializer()) == target
	}
	return target != node &&
		ast.IsBinaryExpression(user) &&
		tsx.Unreparse(user.AsBinaryExpression().Left) == target &&
		user.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
}

func isThisField(node *ast.Node, name string) bool {
	return ast.IsPropertyAccessExpression(node) && node.Expression().Kind == ast.KindThisKeyword && node.Name().Text() == name
}

// isBuiltinFunctionBind: typeChecker is nil for the omitted checker.
func isBuiltinFunctionBind(callee *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker == nil {
		return false
	}
	if symbol := typeChecker.GetSymbolAtLocation(callee.Name()); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
				return false
			}
		}
	}
	receiverType := typeChecker.GetTypeAtLocation(callee.Expression())
	return receiverType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 ||
		len(typeChecker.GetCallSignatures(receiverType)) > 0
}

// `this.m = this.m.bind(this)`: rebinding a method via `Function.prototype.bind` keeps the value,
// so the `this` it passes does not let other code replace fields; the assignment only writes `m`.
// ok is false for the TS undefined.
func boundThisFieldName(call *ast.Node, typeChecker *checker.Checker) (name string, ok bool) {
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	assignment := tsx.Parent(call)
	if !ast.IsPropertyAccessExpression(callee) ||
		callee.Name().Text() != "bind" ||
		callee.Expression().Kind == ast.KindThisKeyword {
		return "", false
	}
	receiver := securitybindings.StripExpression(tsx.Unreparse(callee.Expression()))
	if !ast.IsPropertyAccessExpression(receiver) || receiver.Expression().Kind != ast.KindThisKeyword {
		return "", false
	}
	if !ast.IsBinaryExpression(assignment) ||
		tsx.Unreparse(assignment.AsBinaryExpression().Right) != call ||
		assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		!isThisField(securitybindings.StripExpression(tsx.Unreparse(assignment.AsBinaryExpression().Left)), receiver.Name().Text()) {
		return "", false
	}
	if isBuiltinFunctionBind(callee, typeChecker) {
		return receiver.Name().Text(), true
	}
	return "", false
}

// thisWriteResult is the TypeScript `{ value?: Expression }`.
type thisWriteResult struct {
	// value is nil when undefined.
	value *ast.Node
}

// A write to `this.name`: a plain assignment stores `value`; a compound assignment (`this.name
// &&= 'ls'`) or an update (`this.name++`) stores something other than its operand, so it has none,
// and neither does a destructuring target or a call given `this` (`Object.assign(this, patch)`).
// nil is the TS undefined.
func thisFieldWrite(node *ast.Node, name string, typeChecker *checker.Checker) *thisWriteResult {
	if isThisField(node, name) && isDestructuringTarget(node) {
		return &thisWriteResult{}
	}
	if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
		boundName := false
		if ast.IsCallExpression(node) {
			_, boundName = boundThisFieldName(node, typeChecker)
		}
		if !boundName && slices.ContainsFunc(tsx.Arguments(node), isThisArgument) {
			return &thisWriteResult{}
		}
	}
	if ast.IsBinaryExpression(node) && ast.IsCallExpression(node.AsBinaryExpression().Right) {
		if boundName, bound := boundThisFieldName(node.AsBinaryExpression().Right, typeChecker); bound && boundName == name {
			return nil
		}
	}
	if ast.IsBinaryExpression(node) &&
		ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) &&
		isThisField(securitybindings.StripExpression(tsx.Unreparse(node.AsBinaryExpression().Left)), name) {
		if node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			return &thisWriteResult{value: node.AsBinaryExpression().Right}
		}
		return &thisWriteResult{}
	}
	updated := (ast.IsPrefixUnaryExpression(node) || ast.IsPostfixUnaryExpression(node)) &&
		isIncrementOperator(unaryOperator(node)) &&
		isThisField(securitybindings.StripExpression(tsx.Unreparse(unaryOperand(node))), name)
	if updated {
		return &thisWriteResult{}
	}
	return nil
}

func isThisArgument(argument *ast.Node) bool {
	return securitybindings.StripExpression(argument).Kind == ast.KindThisKeyword
}

// unaryOperand is `node.operand` of a prefix or postfix unary expression.
func unaryOperand(node *ast.Node) *ast.Node {
	if ast.IsPrefixUnaryExpression(node) {
		return node.AsPrefixUnaryExpression().Operand
	}
	return node.AsPostfixUnaryExpression().Operand
}

type thisWrite struct {
	node *ast.Node
	// value is nil when undefined.
	value    *ast.Node
	member   *ast.Node
	topLevel bool
	deferred bool
}

// Every write to `this.name` in the class's own methods. A nested class or non-arrow function has
// its own `this`; a write inside an arrow is `deferred`, as it runs only if the arrow is called.
func thisWrites(classNode *ast.Node, name string, typeChecker *checker.Checker) []thisWrite {
	var writes []thisWrite
	for _, member := range classNode.Members() {
		var visit func(node *ast.Node, deferred bool)
		visit = func(node *ast.Node, deferred bool) {
			if node != member && (classOf(node) != nil || (ast.IsFunctionLike(node) && !ast.IsArrowFunction(node))) {
				return
			}
			inArrow := deferred || ast.IsArrowFunction(node)
			if write := thisFieldWrite(node, name, typeChecker); write != nil {
				statement := tsx.Parent(node)
				topLevel := ast.IsExpressionStatement(statement) && ast.IsBlock(tsx.Parent(statement)) && tsx.Parent(tsx.Parent(statement)) == member
				writes = append(writes, thisWrite{node: node, value: write.value, member: member, topLevel: topLevel, deferred: inArrow})
			}
			tsx.ForEachChild(node, func(child *ast.Node) { visit(child, inArrow) })
		}
		visit(member, false)
	}
	return writes
}

// What a constructor stores in `this.name`: a parameter property, a field initializer, or writes
// in the constructor body. A write in any other method can replace it after construction, so the
// field is then left untraced, as it is when an arrow that may run later writes it, or when a
// compound assignment or update writes it. The last unconditional constructor write replaces
// everything stored before it, and a branch the creating call disables stores nothing. With
// `readAt` inside a constructor write's value (`this.name = this.name.trim()`), only what was
// stored before that write counts. readAt and typeChecker are nil when omitted; the result is never nil.
func instanceFieldInputs(instance *model.TaintInstance, name string, readAt *ast.Node, typeChecker *checker.Checker) []FieldInput {
	classNode := instance.ClassNode
	var constructor *ast.Node
	for _, member := range classNode.Members() {
		if ast.IsConstructorDeclaration(member) && member.Body() != nil {
			constructor = member
			break
		}
	}
	allWrites := thisWrites(classNode, name, typeChecker)
	for _, write := range allWrites {
		if write.member != constructor || write.deferred || write.value == nil {
			return []FieldInput{}
		}
	}
	reading := -1
	if readAt != nil {
		reading = slices.IndexFunc(allWrites, func(write thisWrite) bool {
			return write.value != nil && write.value.Pos() <= readAt.Pos() && readAt.End() <= write.value.End()
		})
	}
	candidates := allWrites
	if reading != -1 {
		candidates = allWrites[:reading]
	}
	var writes []thisWrite
	for _, write := range candidates {
		if constructor == nil || !disabledFor(write.node, constructor, instance.Creation) {
			writes = append(writes, write)
		}
	}
	constructorInputs := func(from int) []FieldInput {
		inputs := []FieldInput{}
		for _, write := range writes[from:] {
			if write.value != nil {
				inputs = append(inputs, FieldInput{Expression: write.value, InConstructor: constructor})
			}
		}
		return inputs
	}
	lastUnconditionalIndex := -1
	for index := len(writes) - 1; index >= 0; index-- {
		if writes[index].topLevel {
			lastUnconditionalIndex = index
			break
		}
	}
	if lastUnconditionalIndex != -1 {
		return constructorInputs(lastUnconditionalIndex)
	}
	inputs := []FieldInput{}
	sourceFile := ast.GetSourceFileOfNode(classNode)
	for _, member := range classNode.Members() {
		if ast.IsPropertyDeclaration(member) &&
			ast.GetCombinedModifierFlags(member)&ast.ModifierFlagsStatic == 0 &&
			tsx.Text(sourceFile, member.Name()) == name &&
			member.Initializer() != nil {
			inputs = append(inputs, FieldInput{Expression: member.Initializer()})
		}
	}
	parameterIndex := -1
	if constructor != nil {
		parameterIndex = slices.IndexFunc(tsx.Parameters(constructor), func(parameter *ast.Node) bool {
			return ast.IsParameterPropertyDeclaration(parameter, constructor) &&
				ast.IsIdentifier(parameter.Name()) &&
				parameter.Name().Text() == name
		})
	}
	creationArguments := tsx.Arguments(instance.Creation)
	argument := argumentAt(creationArguments, parameterIndex)
	if argument != nil && !slices.ContainsFunc(sliceTo(creationArguments, parameterIndex+1), ast.IsSpreadElement) {
		inputs = append(inputs, FieldInput{Expression: argument})
	}
	return append(inputs, constructorInputs(0)...)
}

// `if (flag) this.value = raw` after `new Box(input, false)`: a branch on a boolean constructor
// parameter that the creating call set to the literal that skips it cannot run for this instance.
func disabledFor(write *ast.Node, constructor *ast.Node, creation *ast.Node) bool {
	child, parent := write, tsx.Parent(write)
	for ; parent != nil && parent != constructor; child, parent = parent, tsx.Parent(parent) {
		if !ast.IsIfStatement(parent) || child == tsx.Unreparse(parent.Expression()) {
			continue
		}
		condition, known := literalCondition(parent.Expression(), constructor, creation)
		if known && condition != (child == parent.AsIfStatement().ThenStatement) {
			return true
		}
	}
	return false
}

// The value of `flag` or `!flag` when `flag` is a constructor parameter the body never rebinds and
// the creating call passed `true` or `false` for it. known is false for the TS undefined.
func literalCondition(condition *ast.Node, constructor *ast.Node, creation *ast.Node) (value bool, known bool) {
	node := securitybindings.StripExpression(tsx.Unreparse(condition))
	if ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand, operandKnown := literalCondition(node.AsPrefixUnaryExpression().Operand, constructor, creation)
		return !operand, operandKnown
	}
	if !ast.IsIdentifier(node) {
		return false, false
	}
	index := slices.IndexFunc(tsx.Parameters(constructor), func(parameter *ast.Node) bool {
		return ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == node.Text()
	})
	list := tsx.Arguments(creation)
	body := constructor.Body()
	if index == -1 || body == nil || slices.ContainsFunc(sliceTo(list, index+1), ast.IsSpreadElement) || rebinds(body, node.Text()) {
		return false, false
	}
	argument := securitybindings.StripExpression(argumentAt(list, index))
	if argument != nil && argument.Kind == ast.KindTrueKeyword {
		return true, true
	}
	if argument != nil && argument.Kind == ast.KindFalseKeyword {
		return false, true
	}
	return false, false
}

// Whether a nested function declares its own `name` (parameter, own name, `var`, or a declaration
// directly in its body), so every use of the name inside it refers to that binding, not the outer one.
func shadows(fn *ast.Node, name string) bool {
	if !ast.IsFunctionLike(fn) {
		return false
	}
	if (ast.IsFunctionExpression(fn) || ast.IsFunctionDeclaration(fn)) && fn.Name() != nil && fn.Name().Text() == name {
		return true
	}
	if slices.ContainsFunc(tsx.Parameters(fn), func(parameter *ast.Node) bool { return bindsName(parameter.Name(), name) }) {
		return true
	}
	body := fn.Body()
	if body == nil || !ast.IsBlock(body) {
		return false
	}
	declared := false
	var visit func(node *ast.Node, direct bool)
	visit = func(node *ast.Node, direct bool) {
		if declared {
			return
		}
		if node != body && ast.IsFunctionLike(node) {
			declared = direct && ast.IsFunctionDeclaration(node) && node.Name() != nil && node.Name().Text() == name
			return
		}
		if ast.IsVariableDeclaration(node) {
			isVar := node.Parent.Flags&ast.NodeFlagsBlockScoped == 0
			if (isVar || direct) && bindsName(node.Name(), name) {
				declared = true
			}
		}
		if ast.IsClassDeclaration(node) && direct && node.Name() != nil && node.Name().Text() == name {
			declared = true
		}
		keepsScope := node == body || (direct && (ast.IsVariableStatement(node) || ast.IsVariableDeclarationList(node)))
		tsx.ForEachChild(node, func(child *ast.Node) { visit(child, keepsScope) })
	}
	visit(body, true)
	return declared
}

func bindsName(binding *ast.Node, name string) bool {
	if ast.IsIdentifier(binding) {
		return binding.Text() == name
	}
	if !ast.IsObjectBindingPattern(binding) && !ast.IsArrayBindingPattern(binding) {
		return false
	}
	return slices.ContainsFunc(binding.Elements(), func(element *ast.Node) bool {
		// An array hole is a binding element without a name.
		return ast.IsBindingElement(element) && element.Name() != nil && bindsName(element.Name(), name)
	})
}

// The parts of a shadowing function that still run in the enclosing scope: a computed method key
// and decorators. Parameter defaults are visited too, conservatively (a miss only bails out).
func visitOuterParts(fn *ast.Node, visit func(node *ast.Node)) {
	if ast.IsMethodDeclaration(fn) || ast.IsGetAccessorDeclaration(fn) || ast.IsSetAccessorDeclaration(fn) {
		if ast.IsComputedPropertyName(fn.Name()) {
			visit(fn.Name())
		}
	}
	if ast.CanHaveDecorators(fn) {
		for _, decorator := range fn.Decorators() {
			visit(decorator)
		}
	}
	if ast.IsFunctionLike(fn) {
		for _, parameter := range tsx.Parameters(fn) {
			if parameter.Initializer() != nil {
				visit(parameter.Initializer())
			}
		}
	}
}

// Whether the constructor body assigns `name` or declares another binding with that name. A nested
// function that declares its own `name` is skipped except for the parts that run in the
// constructor's scope: its body cannot touch the constructor's binding.
func rebinds(body *ast.Node, name string) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if node != body && shadows(node, name) {
			visitOuterParts(node, visit)
			return
		}
		parent := tsx.Parent(node)
		if ast.IsIdentifier(node) && node.Text() == name {
			declared := (ast.IsVariableDeclaration(parent) ||
				ast.IsParameterDeclaration(parent) ||
				ast.IsBindingElement(parent) ||
				ast.IsFunctionDeclaration(parent) ||
				ast.IsClassDeclaration(parent)) &&
				parent.Name() == node
			assigned := (ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == node && ast.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)) ||
				((ast.IsPrefixUnaryExpression(parent) || ast.IsPostfixUnaryExpression(parent)) && isIncrementOperator(unaryOperator(parent))) ||
				isDestructuringTarget(node)
			found = declared || assigned
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}

// The class that declares a member: a getter or field sits in the class body, a parameter property
// in its constructor, and a JavaScript `this.name = value` field inside one of its methods.
func declaringClass(declaration *ast.Node) *ast.Node {
	if ast.IsParameterDeclaration(declaration) {
		return classOf(tsx.Parent(tsx.Parent(declaration)))
	}
	if isThisAssignment(declaration) {
		return enclosingClass(declaration)
	}
	return classOf(tsx.Parent(declaration))
}

// A JavaScript field declared by `this.name = value`: the binder records the assignment or its
// left side.
func isThisAssignment(declaration *ast.Node) bool {
	target := declaration
	if ast.IsBinaryExpression(declaration) {
		target = declaration.AsBinaryExpression().Left
	}
	return ast.IsPropertyAccessExpression(target) && target.Expression().Kind == ast.KindThisKeyword
}

// The class whose `this` a node sees, past arrows but not past a `function`, which has its own.
func enclosingClass(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if classNode := classOf(current); classNode != nil {
			return classNode
		}
		if ast.IsFunctionDeclaration(current) || ast.IsFunctionExpression(current) {
			return nil
		}
	}
	return nil
}

// AccessorRead returns the project getter or constructor-assigned field that access reads, or nil when the property is
// plain data or declared outside the project.
func AccessorRead(access *ast.Node, typeChecker *checker.Checker) *AccessorReadResult {
	var declarations []*ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(access.Name()); symbol != nil {
		declarations = symbol.Declarations
	}
	var getter *ast.Node
	for _, node := range declarations {
		if ast.IsGetAccessorDeclaration(node) {
			getter = node
			break
		}
	}
	declaration := getter
	if declaration == nil && len(declarations) == 1 {
		declaration = declarations[0]
	}
	if declaration == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return nil
	}
	classNode := declaringClass(declaration)
	var creation *ast.Node
	if classNode != nil {
		creation = creationOf(access.Expression(), classNode, typeChecker)
	}
	var instance *model.TaintInstance
	if classNode != nil && creation != nil {
		instance = &model.TaintInstance{ClassNode: classNode, Creation: creation}
	}
	if getter != nil {
		if classNode == nil && !ast.IsObjectLiteralExpression(tsx.Parent(getter)) {
			return nil
		}
		returned := queryloopsguard.ReturnedExpressions(getter)
		if returned == nil {
			returned = []*ast.Node{}
		}
		return &AccessorReadResult{Returned: returned, Instance: instance}
	}
	if instance == nil {
		return nil
	}
	if ast.IsPropertyDeclaration(declaration) || ast.IsParameterDeclaration(declaration) || isThisAssignment(declaration) {
		return &AccessorReadResult{FieldInputs: instanceFieldInputs(instance, access.Name().Text(), nil, typeChecker), Instance: instance}
	}
	return nil
}

// ThisFieldRead reads `this.name` inside the class of the instance being read; nil when undefined.
func ThisFieldRead(access *ast.Node, instance *model.TaintInstance, typeChecker *checker.Checker) []FieldInput {
	if instance == nil || access.Expression().Kind != ast.KindThisKeyword {
		return nil
	}
	if enclosingClass(access) == instance.ClassNode {
		return instanceFieldInputs(instance, access.Name().Text(), access, typeChecker)
	}
	return nil
}
