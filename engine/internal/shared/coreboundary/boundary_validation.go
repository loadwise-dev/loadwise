package coreboundary

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreuncaught"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Normalized ports normalized: `text.replaceAll(/\s+/g, ”).replaceAll('?.', '.')`.
func Normalized(text string) string {
	withoutSpace := strings.Map(func(character rune) rune {
		if jskit.IsWhitespace(character) {
			return -1
		}
		return character
	}, text)
	return strings.ReplaceAll(withoutSpace, "?.", ".")
}

// validatorMethods is a set of validator method names; the throwing set is compared by identity.
type validatorMethods struct {
	names map[string]bool
}

var throwingMethods = &validatorMethods{names: map[string]bool{"parse": true, "assert": true, "assertEquals": true, "validateSync": true}}
var awaitedMethods = &validatorMethods{names: map[string]bool{
	"parse": true, "assert": true, "assertEquals": true, "validateSync": true, "parseAsync": true, "validateAsync": true,
}}
var errorReturningMethods = &validatorMethods{names: map[string]bool{"validate": true}}

// A visible schema transformation guarantees the shape of its result, not the original input.
func transformsInput(receiver *ast.Node, typeChecker *checker.Checker) bool {
	schema := skipOuterExpressions(receiver)
	if ast.IsIdentifier(schema) {
		if initializer := sharedmisc.ConstInitializer(schema, typeChecker); initializer != nil {
			schema = initializer
		}
	}
	for ast.IsCallExpression(schema) {
		method, ok := coresyntaxast.MemberAccess(skipOuterExpressions(expressionOf(schema)))
		if !ok {
			return false
		}
		if method.Name == "transform" || method.Name == "preprocess" {
			return true
		}
		schema = skipOuterExpressions(method.Receiver)
	}
	return false
}

// validatorInput returns nil where the TS returns undefined.
func validatorInput(value *ast.Node, methods *validatorMethods, typeChecker *checker.Checker) *ast.Node {
	expression := skipOuterExpressions(value)
	awaited := ast.IsAwaitExpression(expression)
	call := expression
	if awaited {
		call = skipOuterExpressions(expressionOf(expression))
	}
	if !ast.IsCallExpression(call) || call.AsCallExpression().QuestionDotToken != nil {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) || callee.AsPropertyAccessExpression().QuestionDotToken != nil {
		return nil
	}
	accepted := methods
	if awaited && methods == throwingMethods {
		accepted = awaitedMethods
	}
	if !accepted.names[callee.Name().Text()] || !coreuncaught.IsValidatingCall(call, typeChecker) {
		return nil
	}
	if transformsInput(expressionOf(callee), typeChecker) {
		return nil
	}
	// A locally implemented method can simply return its input. Its name supplies no validation contract.
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || queryloopsguard.IsProjectFunction(declaration) {
		return nil
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return arguments[0]
}

// An error-returning validator succeeds only after the caller rejects its error.
func rememberValidationError(declaration *ast.Node, errors map[string]*ast.Node, typeChecker *checker.Checker) {
	name, initializer := declaration.Name(), declaration.Initializer()
	if initializer == nil || !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsObjectBindingPattern(name) {
		return
	}
	input := validatorInput(initializer, errorReturningMethods, typeChecker)
	if input == nil {
		return
	}
	for _, element := range name.AsBindingPattern().Elements.Nodes {
		binding := element.AsBindingElement()
		property := binding.PropertyName
		if property == nil {
			property = binding.Name()
		}
		if ast.IsIdentifier(property) && property.Text() == "error" && ast.IsIdentifier(binding.Name()) {
			errors[binding.Name().Text()] = input
		}
	}
}

type validationCheck struct {
	input *ast.Node
	end   int
}

type validationHistory struct {
	checks []validationCheck
	next   int
}

// Reads arrive in source order, so each check is advanced past at most once. Nil where the TS returns undefined.
func latestInput(history *validationHistory, position int) *ast.Node {
	if history == nil {
		return nil
	}
	checks := history.checks
	for history.next < len(checks) && checks[history.next].end <= position {
		history.next++
	}
	if history.next-1 < 0 {
		return nil
	}
	return checks[history.next-1].input
}

// writtenTarget returns nil where the TS returns undefined.
func writtenTarget(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsCallExpression(node) && len(tsx.Arguments(node)) >= 2 {
		method, ok := coresyntaxast.MemberAccess(skipOuterExpressions(expressionOf(node)))
		if ok && method.Name == "assign" && coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(method.Receiver), "Object", typeChecker) {
			return tsx.Arguments(node)[0]
		}
	}
	if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return node.AsBinaryExpression().Left
	}
	if ast.IsDeleteExpression(node) {
		return expressionOf(node)
	}
	if (ast.IsForOfStatement(node) || ast.IsForInStatement(node)) && !ast.IsVariableDeclarationList(node.Initializer()) {
		return node.Initializer()
	}
	if ast.IsPrefixUnaryExpression(node) {
		operator := node.AsPrefixUnaryExpression().Operator
		if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			return node.AsPrefixUnaryExpression().Operand
		}
	}
	if ast.IsPostfixUnaryExpression(node) {
		operator := node.AsPostfixUnaryExpression().Operator
		if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			return node.AsPostfixUnaryExpression().Operand
		}
	}
	return nil
}

// An unknown computed key can replace any member of its owner. A literal key
// inferred for a const binding lets unrelated siblings keep their validation.
func computedWritePath(target *ast.Node, typeChecker *checker.Checker) (string, bool) {
	current := skipOuterExpressions(target)
	members := []string{}
	for coreresource.IsAccess(current) {
		key, isKey := "", false
		if ast.IsPropertyAccessExpression(current) {
			key, isKey = current.Name().Text(), true
		} else {
			key, isKey = literalTypeKey(typeChecker.GetTypeAtLocation(current.AsElementAccessExpression().ArgumentExpression))
		}
		if isKey {
			members = append(members, key)
		} else {
			members = members[:0]
		}
		current = skipOuterExpressions(expressionOf(current))
	}
	if !ast.IsIdentifier(current) {
		return "", false
	}
	path := current.Text()
	for index := len(members) - 1; index >= 0; index-- {
		path += "." + members[index]
	}
	return path, true
}

// literalTypeKey is `type.value` when it is a string or a number, as String(value) would show it.
func literalTypeKey(literal *checker.Type) (string, bool) {
	if literal.Flags()&(checker.TypeFlagsStringLiteral|checker.TypeFlagsNumberLiteral) == 0 {
		return "", false
	}
	switch value := literal.AsLiteralType().Value().(type) {
	case string:
		return value, true
	case jsnum.Number:
		return jskit.NumberToString(float64(value)), true
	}
	return "", false
}

// Object.assign writes only its first argument. Known literal keys leave unrelated fields intact.
func assignedMembers(call *ast.Node, paths *jskit.Set[string], typeChecker *checker.Checker) {
	arguments := tsx.Arguments(call)
	target, sources := arguments[0], arguments[1:]
	owner, ok := coresyntaxast.MemberPath(target)
	if !ok {
		return
	}
	for _, source := range sources {
		value := skipOuterExpressions(source)
		if !ast.IsObjectLiteralExpression(value) {
			paths.Add(owner)
			break
		}
		for _, property := range value.Properties() {
			key, hasKey := coresyntaxast.StaticPropertyName(property.Name(), typeChecker)
			if hasKey {
				paths.Add(owner + "." + key)
			} else {
				paths.Add(owner)
			}
		}
	}
}

type stableAliasName struct {
	name     string
	original string
}

// reboundSince reports whether one of the writes at or after position, other than the one computing its value from
// read, replaces binding.
func reboundSince(assignments []*ast.Node, binding *ast.Symbol, position int, read *ast.Node, typeChecker *checker.Checker) bool {
	// Writes are in source order. Older writes cannot undo a later validation.
	for index := len(assignments) - 1; index >= 0; index-- {
		target := assignments[index]
		if target.Pos() < position {
			break
		}
		// An assignment stores its result only after evaluating the right-hand side.
		parent := tsx.Parent(target)
		if ast.IsBinaryExpression(parent) {
			binary := parent.AsBinaryExpression()
			if tsx.Unreparse(binary.Left) == target && binary.Right.Pos() <= read.Pos() && read.End() <= binary.Right.End() {
				continue
			}
		}
		if typeChecker.ResolveName(binding.Name, target, ast.SymbolFlagsValue, false) == binding {
			return true
		}
	}
	return false
}

// Index direct statements once. An unconditional check applies to later reads in this block
// and its branches, but never to siblings, the enclosing block, or a nested function.
func CreateValidatedRootLookup(typeChecker *checker.Checker, exitsEarly func(statement *ast.Node) bool) ValidatedRootLookup {
	byBlock := map[*ast.Node]map[string]*validationHistory{}
	validations := func(block *ast.Node) map[string]*validationHistory {
		if cached, ok := byBlock[block]; ok {
			return cached
		}
		errors := map[string]*ast.Node{}
		checked := map[string]*validationHistory{}
		record := func(input *ast.Node, end int) {
			if input == nil {
				return
			}
			key, ok := coresyntaxast.MemberPath(input)
			if !ok {
				return
			}
			history := checked[key]
			if history == nil {
				history = &validationHistory{}
			}
			history.checks = append(history.checks, validationCheck{input: input, end: end})
			checked[key] = history
		}
		recordDeclaration := func(declaration *ast.Node) {
			if declaration.Initializer() != nil {
				record(validatorInput(declaration.Initializer(), throwingMethods, typeChecker), declaration.End())
			}
			rememberValidationError(declaration, errors, typeChecker)
		}
		for _, statement := range tsx.Statements(block) {
			if ast.IsExpressionStatement(statement) {
				record(validatorInput(expressionOf(statement), throwingMethods, typeChecker), statement.End())
			}
			if ast.IsVariableStatement(statement) {
				for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
					recordDeclaration(declaration)
				}
			}
			if ast.IsIfStatement(statement) {
				branch := statement.AsIfStatement()
				condition := tsx.Unreparse(branch.Expression)
				if ast.IsIdentifier(condition) && exitsEarly(branch.ThenStatement) {
					record(errors[condition.Text()], statement.End())
				}
			}
		}
		byBlock[block] = checked
		return checked
	}
	// The caller visits nodes in source order. A write to req, req.body, or ctx.request
	// invalidates checks on the replaced value, even inside a branch.
	writes := map[*ast.Node]map[string][]*ast.Node{}

	ownerIdentifier := func(value *ast.Node) *ast.Node {
		owner := skipOuterExpressions(value)
		for coreresource.IsAccess(owner) {
			owner = skipOuterExpressions(expressionOf(owner))
		}
		if ast.IsIdentifier(owner) {
			return owner
		}
		return nil
	}

	ownerBinding := func(value *ast.Node) *ast.Symbol {
		owner := ownerIdentifier(value)
		if owner == nil {
			return nil
		}
		return typeChecker.GetSymbolAtLocation(owner)
	}

	replacedSince := func(scope *ast.Node, key string, binding *ast.Symbol, position int, read *ast.Node) bool {
		targets := writes[scope]
		if targets == nil {
			return false
		}
		path := key
		for path != "" {
			if reboundSince(targets[path], binding, position, read, typeChecker) {
				return true
			}
			separator := strings.LastIndex(path, ".")
			if separator < 0 {
				break
			}
			path = path[:separator]
		}
		return false
	}

	// A const alias still refers to the old object if its source has since been replaced. Nil where the TS returns
	// undefined.
	stableAlias := func(scope *ast.Node, target *ast.Node) *stableAliasName {
		owner := ownerIdentifier(target)
		if owner == nil {
			return nil
		}
		input := sharedmisc.ConstInitializer(owner, typeChecker)
		if input == nil || ast.GetSourceFileOfNode(input) != ast.GetSourceFileOfNode(target) {
			return nil
		}
		original, ok := coresyntaxast.MemberPath(input)
		if !ok {
			return nil
		}
		binding := ownerBinding(input)
		if binding == nil || typeChecker.ResolveName(binding.Name, target, ast.SymbolFlagsValue, false) != binding {
			return nil
		}
		if replacedSince(scope, original, binding, input.Pos(), target) {
			return nil
		}
		return &stableAliasName{name: owner.Text(), original: original}
	}

	recordInScope := func(scope *ast.Node, target *ast.Node, paths *jskit.Set[string]) {
		alias := stableAlias(scope, target)
		targets := writes[scope]
		if targets == nil {
			targets = map[string][]*ast.Node{}
		}
		add := func(path string) {
			targets[path] = append(targets[path], target)
		}
		for _, path := range paths.Values() {
			add(path)
			if alias != nil && (path == alias.name || strings.HasPrefix(path, alias.name+".")) {
				add(alias.original + path[len(alias.name):])
			}
		}
		writes[scope] = targets
	}

	recordWrite := func(node *ast.Node) {
		target := writtenTarget(node, typeChecker)
		if target == nil {
			return
		}
		paths := jskit.NewSet[string]()
		if ast.IsCallExpression(node) {
			assignedMembers(node, paths, typeChecker)
			if paths.Len() == 0 {
				return
			}
		} else {
			coresyntaxast.AssignmentTargetNames(target, paths, paths)
		}
		if paths.Len() == 0 {
			path, ok := computedWritePath(target, typeChecker)
			if !ok {
				return
			}
			paths.Add(path)
		}
		sourceFileNode := ast.GetSourceFileOfNode(node).AsNode()
		scope := tsx.FindAncestor(node, ast.IsFunctionLike)
		if scope == nil {
			scope = sourceFileNode
		}
		for {
			recordInScope(scope, target, paths)
			if coresyntaxast.ImmediateInvocation(scope) == nil || (ast.IsFunctionExpression(scope) && scope.AsFunctionExpression().AsteriskToken != nil) {
				break
			}
			if coreresource2.IsAsync(scope) && !coreresource2.IsAwaitedAsyncInvocation(scope, typeChecker) {
				break
			}
			scope = tsx.FindAncestor(tsx.Parent(scope), ast.IsFunctionLike)
			if scope == nil {
				scope = sourceFileNode
			}
		}
	}

	unchangedSince := func(input, read, scope *ast.Node) bool {
		binding := ownerBinding(input)
		receiver, known := coresyntaxast.MemberPath(expressionOf(read))
		return known && binding != nil && binding == ownerBinding(read) && !replacedSince(scope, receiver, binding, input.Pos(), read)
	}
	isValidatedInScope := func(root *ast.Node, read *ast.Node, scope *ast.Node) bool {
		key, ok := coresyntaxast.MemberPath(root)
		if !ok {
			return false
		}
		for parent := tsx.Parent(read); parent != nil && !ast.IsFunctionLike(parent); parent = tsx.Parent(parent) {
			if !ast.IsBlock(parent) && !ast.IsSourceFile(parent) {
				continue
			}
			input := latestInput(validations(parent)[key], read.Pos())
			if input == nil {
				continue
			}
			binding := ownerBinding(root)
			if binding == nil || binding != ownerBinding(input) {
				return false
			}
			// Reading req.body.user.email also requires req.body.user itself to have survived validation.
			receiver, hasReceiver := coresyntaxast.MemberPath(expressionOf(read))
			return hasReceiver && !replacedSince(scope, receiver, binding, input.Pos(), read)
		}
		return false
	}

	return ValidatedRootLookup{RecordWrite: recordWrite, IsValidatedInScope: isValidatedInScope, UnchangedSince: unchangedSince}
}

// ValidatedRootLookup is the object createValidatedRootLookup returns.
type ValidatedRootLookup struct {
	UnchangedSince     func(input, read, scope *ast.Node) bool
	RecordWrite        func(node *ast.Node)
	IsValidatedInScope func(root *ast.Node, read *ast.Node, scope *ast.Node) bool
}
