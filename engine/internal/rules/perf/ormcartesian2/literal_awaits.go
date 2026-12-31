package ormcartesian2

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const literalAwaitsRuleID = "serial-awaits-in-literal"

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "async/literal-awaits#check",
		Unit:  "R-perf-orm-cartesian-2",
		Rules: []string{literalAwaitsRuleID},
		Node:  LiteralAwaitsCheck,
	})
}

// literalAwait is an `await` that sits directly in a literal's value slot (LiteralAwait).
type literalAwait struct {
	literal *ast.Node
	awaited *ast.Node
}

func literalSlots(literal *ast.Node) []*ast.Node {
	if literal.Kind == ast.KindArrayLiteralExpression {
		return literal.AsArrayLiteralExpression().Elements.Nodes
	}
	return literal.AsObjectLiteralExpression().Properties.Nodes
}

func directAwaits(literal *ast.Node) []*ast.Node {
	var awaits []*ast.Node
	for _, value := range literalSlots(literal) {
		if value.Kind == ast.KindPropertyAssignment {
			value = value.Initializer()
		}
		if unwrapped := coresyntaxast.SkipParentheses(tsx.Unreparse(value)); unwrapped.Kind == ast.KindAwaitExpression {
			awaits = append(awaits, unwrapped)
		}
	}
	return awaits
}

// isWriteOperator is `writeOperators.has(operator)`.
func isWriteOperator(operator ast.Kind) bool {
	return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
}

// writesSomething is writesSomething.
func writesSomething(literal *ast.Node) bool {
	writes := false
	tsx.ForEachDescendant(literal, func(node *ast.Node) {
		if writes {
			return
		}
		switch node.Kind {
		case ast.KindBinaryExpression:
			operator := node.AsBinaryExpression().OperatorToken.Kind
			if operator >= ast.KindFirstAssignment && operator <= ast.KindLastAssignment {
				writes = true
			}
		case ast.KindPrefixUnaryExpression:
			writes = isWriteOperator(node.AsPrefixUnaryExpression().Operator)
		case ast.KindPostfixUnaryExpression:
			writes = isWriteOperator(node.AsPostfixUnaryExpression().Operator)
		}
	})
	return writes
}

// literalAwaiting is literalAwaiting: the array or object literal whose direct value is `await <call>`, when
// `call` is the awaited operand.
func literalAwaiting(call *ast.Node) (literalAwait, bool) {
	current := tsx.Parent(call)
	for current.Kind == ast.KindParenthesizedExpression {
		current = tsx.Parent(current)
	}
	if current.Kind != ast.KindAwaitExpression || coresyntaxast.SkipParentheses(tsx.Unreparse(current.Expression())) != call {
		return literalAwait{}, false
	}
	slot := tsx.Parent(current)
	for slot.Kind == ast.KindParenthesizedExpression {
		slot = tsx.Parent(slot)
	}
	if slot.Kind == ast.KindPropertyAssignment {
		slot = tsx.Parent(slot)
	}
	if slot.Kind == ast.KindArrayLiteralExpression || slot.Kind == ast.KindObjectLiteralExpression {
		return literalAwait{literal: slot, awaited: current}, true
	}
	return literalAwait{}, false
}

var combinators = map[string]bool{"all": true, "allSettled": true, "race": true, "any": true}

// isCombinatorCall is isCombinatorCall.
func isCombinatorCall(call *ast.Node) bool {
	callee := coresyntaxast.SkipParentheses(tsx.Unreparse(call.Expression()))
	return callee.Kind == ast.KindPropertyAccessExpression &&
		tsx.Unreparse(callee.Expression()).Kind == ast.KindIdentifier &&
		tsx.Unreparse(callee.Expression()).Text() == "Promise" &&
		combinators[callee.Name().Text()]
}

// isCombinatorArgument is isCombinatorArgument. promise-combinator-serial-await already reports
// `Promise.all([await a(), await b()])`.
func isCombinatorArgument(literal *ast.Node) bool {
	parent := tsx.Parent(literal)
	for parent.Kind == ast.KindParenthesizedExpression {
		parent = tsx.Parent(parent)
	}
	return parent.Kind == ast.KindCallExpression && isArgumentOf(parent, literal) && isCombinatorCall(parent)
}

// isArgumentOf is `call.arguments.some((argument) => argument === node)`.
func isArgumentOf(call *ast.Node, node *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if tsx.Unreparse(argument) == node {
			return true
		}
	}
	return false
}

var transactionMethods = map[string]bool{"transaction": true, "$transaction": true}

// transactionClientName is transactionClientName: the client parameter of the transaction callback that encloses
// `node`, such as `manager` in `dataSource.transaction(async (manager) => ...)`.
func transactionClientName(node *ast.Node) (string, bool) {
	callback := tsx.FindAncestor(node, ast.IsFunctionLike)
	if callback == nil {
		return "", false
	}
	owner := tsx.Parent(callback)
	if owner == nil || owner.Kind != ast.KindCallExpression || !isArgumentOf(owner, callback) {
		return "", false
	}
	callee := coresyntaxast.SkipParentheses(tsx.Unreparse(owner.Expression()))
	if callee.Kind != ast.KindPropertyAccessExpression || !transactionMethods[callee.Name().Text()] {
		return "", false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 || parameters[0].Name().Kind != ast.KindIdentifier {
		return "", false
	}
	return parameters[0].Name().Text(), true
}

// isReceiverLink is the loop condition `ts.isPropertyAccessExpression(x) || ts.isElementAccessExpression(x) ||
// ts.isCallExpression(x)` of sharesTransactionClient and rootIdentifier.
func isReceiverLink(node *ast.Node) bool {
	return node.Kind == ast.KindPropertyAccessExpression ||
		node.Kind == ast.KindElementAccessExpression ||
		node.Kind == ast.KindCallExpression
}

// sharesTransactionClient is sharesTransactionClient: calls that all run on one transaction client share a single
// connection, so Promise.all cannot overlap them.
func sharesTransactionClient(literal *ast.Node, awaits []*ast.Node) bool {
	client, found := transactionClientName(literal)
	if !found || client == "" {
		return false
	}
	for _, awaited := range awaits {
		call := coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression()))
		if call.Kind != ast.KindCallExpression {
			return false
		}
		if passesClient(call, client) {
			continue
		}
		receiver := coresyntaxast.SkipParentheses(tsx.Unreparse(call.Expression()))
		for isReceiverLink(receiver) {
			receiver = coresyntaxast.SkipParentheses(tsx.Unreparse(receiver.Expression()))
		}
		if receiver.Kind != ast.KindIdentifier || receiver.Text() != client {
			return false
		}
	}
	return true
}

// passesClient is the first `return true` of the callback in sharesTransactionClient.
func passesClient(call *ast.Node, client string) bool {
	for _, argument := range tsx.Arguments(call) {
		argument = tsx.Unreparse(argument)
		if argument.Kind == ast.KindIdentifier && argument.Text() == client {
			return true
		}
	}
	return false
}

func awaitedCallNames(awaits []*ast.Node) []*string {
	names := make([]*string, len(awaits))
	for index, awaited := range awaits {
		operand := coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression()))
		if operand.Kind != ast.KindCallExpression {
			continue
		}
		if name, ok := coresyntaxast.CalleeName(operand, coresyntaxast.SkipParentheses); ok {
			names[index] = &name
		}
	}
	return names
}

// combinatorCallNames is combinatorCallNames. TypeScript's set may also hold `undefined`; the only reader
// discards undefined names, so unnamed callees are left out here.
func combinatorCallNames(node *ast.Node, names map[string]bool) map[string]bool {
	if node.Kind == ast.KindCallExpression && isCombinatorCall(node) && len(tsx.Arguments(node)) > 0 {
		tsx.ForEachDescendant(tsx.Unreparse(tsx.Arguments(node)[0]), func(child *ast.Node) {
			if child.Kind != ast.KindCallExpression {
				return
			}
			if name, named := coresyntaxast.CalleeName(child, coresyntaxast.SkipParentheses); named {
				names[name] = true
			}
		})
	}
	tsx.ForEachChild(node, func(child *ast.Node) { combinatorCallNames(child, names) })
	return names
}

// isSerialTwinOfCombinator is isSerialTwinOfCombinator: `manager ? [await a(), await b()] : await
// Promise.all([a(), b()])`, the serial arm is the deliberate twin of a Promise.all over the same calls, usually
// because it runs on one shared transaction connection.
func isSerialTwinOfCombinator(literal *ast.Node, awaits []*ast.Node) bool {
	branch := literal
	for tsx.Parent(branch).Kind == ast.KindParenthesizedExpression || tsx.Parent(branch).Kind == ast.KindAsExpression {
		branch = tsx.Parent(branch)
	}
	conditional := tsx.Parent(branch)
	if conditional.Kind != ast.KindConditionalExpression {
		return false
	}
	expression := conditional.AsConditionalExpression()
	if tsx.Unreparse(expression.Condition) == branch {
		return false
	}
	sibling := expression.WhenFalse
	if tsx.Unreparse(expression.WhenTrue) != branch {
		sibling = expression.WhenTrue
	}
	parallelNames := combinatorCallNames(tsx.Unreparse(sibling), map[string]bool{})
	for _, name := range awaitedCallNames(awaits) {
		if name == nil || !parallelNames[*name] {
			return false
		}
	}
	return true
}

// inProcessModules: libraries whose async API is in-process CPU work (ASN.1 and certificate encoding), not I/O.
var inProcessModules = jsre.MustCompile(`^(?:@peculiar\/(?:x509|asn1-[\w-]+)|pkijs|asn1js)$`, "")

// cheapSubtleMethods: WebCrypto methods that finish in microseconds for the small inputs they get; key generation
// is left out because it can be slow enough for overlapping to help.
var cheapSubtleMethods = map[string]bool{"digest": true, "importKey": true, "exportKey": true}

// rootIdentifier is rootIdentifier; nil stands for undefined.
func rootIdentifier(expression *ast.Node) *ast.Node {
	current := coresyntaxast.SkipParentheses(expression)
	for isReceiverLink(current) {
		current = coresyntaxast.SkipParentheses(tsx.Unreparse(current.Expression()))
	}
	if current.Kind == ast.KindIdentifier {
		return current
	}
	return nil
}

// importedModule is importedModule; "" stands for undefined (`?? ”` is its only reader).
func importedModule(file *ast.SourceFile, name string) string {
	for _, statement := range tsx.Statements(file.AsNode()) {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ModuleSpecifier.Kind != ast.KindStringLiteral {
			continue
		}
		if importsBinding(declaration, name) {
			return declaration.ModuleSpecifier.Text()
		}
	}
	return ""
}

func importsBinding(declaration *ast.ImportDeclaration, name string) bool {
	if declaration.ImportClause == nil {
		return false
	}
	clause := declaration.ImportClause.AsImportClause()
	if clause.Name() != nil && clause.Name().Text() == name {
		return true
	}
	bindings := clause.NamedBindings
	if bindings == nil {
		return false
	}
	switch bindings.Kind {
	case ast.KindNamespaceImport:
		return bindings.Name().Text() == name
	case ast.KindNamedImports:
		for _, element := range bindings.AsNamedImports().Elements.Nodes {
			if element.Name().Text() == name {
				return true
			}
		}
	}
	return false
}

// isInProcessWork is isInProcessWork: awaits that only wrap in-process CPU work gain nothing from Promise.all,
// such as `await x509.SubjectKeyIdentifierExtension.create(key)` or `await crypto.subtle.digest(...)`.
func isInProcessWork(awaited *ast.Node, file *ast.SourceFile) bool {
	call := coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression()))
	if call.Kind != ast.KindCallExpression {
		return false
	}
	callee := coresyntaxast.SkipParentheses(tsx.Unreparse(call.Expression()))
	if callee.Kind == ast.KindPropertyAccessExpression && cheapSubtleMethods[callee.Name().Text()] {
		owner := coresyntaxast.SkipParentheses(tsx.Unreparse(callee.Expression()))
		ownerName := ""
		switch owner.Kind {
		case ast.KindPropertyAccessExpression:
			ownerName = owner.Name().Text()
		case ast.KindIdentifier:
			ownerName = owner.Text()
		}
		if ownerName == "subtle" {
			return true
		}
	}
	root := rootIdentifier(callee)
	return root != nil && inProcessModules.Test(importedModule(file, root.Text()))
}

// reportAnchor is reportAnchor: the literal is reported once, at the first awaited call after its first await,
// because only awaited calls reach `check`: `[await a(), await pending, await c()]` anchors on `c()`.
func reportAnchor(awaits []*ast.Node) *ast.Node {
	for _, awaited := range awaits[1:] {
		if coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression())).Kind == ast.KindCallExpression {
			return awaited
		}
	}
	return nil
}

type literalAwaitPlan struct {
	anchor *ast.Node
	awaits []*ast.Node
}

var literalAwaitPlans = rule.NewKey[map[*ast.Node]literalAwaitPlan]("ormcartesian2.literalAwaitPlans")

// The call hook visits every awaited operand. Collect sibling awaits once, but
// wait for the anchor's own visit to preserve report order in nested literals.
func awaitsAtAnchor(context *rule.Context, found literalAwait) []*ast.Node {
	slots := literalSlots(found.literal)
	if len(slots) < 2 {
		return nil
	}
	if len(slots) == 2 {
		// Only the last slot can be the anchor, so pairs need no cache.
		if found.awaited.Pos() < slots[1].Pos() {
			return nil
		}
		return directAwaits(found.literal)
	}
	plans := literalAwaitPlans.InFile(context, func() map[*ast.Node]literalAwaitPlan {
		return make(map[*ast.Node]literalAwaitPlan)
	})
	plan, known := plans[found.literal]
	if !known {
		awaits := directAwaits(found.literal)
		if len(awaits) >= 2 {
			plan = literalAwaitPlan{anchor: reportAnchor(awaits), awaits: awaits}
		}
		plans[found.literal] = plan
	}
	if plan.anchor != found.awaited {
		return nil
	}
	plans[found.literal] = literalAwaitPlan{}
	return plan.awaits
}

// Nest dynamic modules register dependencies at startup. Registration order can matter.
func nestModuleImports(literal *ast.Node, awaits []*ast.Node, file *ast.SourceFile) bool {
	property := tsx.Parent(literal)
	if !ast.IsArrayLiteralExpression(literal) || !ast.IsPropertyAssignment(property) ||
		!ast.IsIdentifier(property.Name()) || property.Name().Text() != "imports" {
		return false
	}
	metadata := tsx.Parent(property)
	module, _ := coresyntaxast.EffectiveProperty(metadata, "module", nil, 0)
	if module == nil || !ast.IsPropertyAssignment(module) || tsx.Parent(module) != metadata {
		return false
	}
	method := tsx.FindAncestor(property, ast.IsFunctionLike)
	if method == nil || !ast.IsMethodDeclaration(method) || !ast.IsIdentifier(method.Name()) ||
		method.Name().Text() != "register" || ast.GetCombinedModifierFlags(method)&ast.ModifierFlagsStatic == 0 {
		return false
	}
	result := tsx.DeclaredType(method)
	if !literalTypeNamed(result, "Promise") || len(result.TypeArguments()) != 1 ||
		!literalTypeNamed(result.TypeArguments()[0], "DynamicModule") || importedModule(file, "DynamicModule") != "@nestjs/common" {
		return false
	}
	for _, awaited := range awaits {
		call := coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression()))
		if !ast.IsCallExpression(call) {
			return false
		}
		callee := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "register" ||
			!ast.IsIdentifier(callee.Expression()) || !strings.HasSuffix(callee.Expression().Text(), "Module") {
			return false
		}
	}
	return true
}

func literalTypeNamed(node *ast.Node, name string) bool {
	if node == nil || !ast.IsTypeReferenceNode(node) {
		return false
	}
	typeName := node.AsTypeReferenceNode().TypeName
	return ast.IsIdentifier(typeName) && typeName.Text() == name
}

func LiteralAwaitsCheck(context *rule.Context, call *ast.Node) {
	found, ok := literalAwaiting(call)
	if !ok || isCombinatorArgument(found.literal) {
		return
	}
	awaits := awaitsAtAnchor(context, found)
	if len(awaits) < 2 || writesSomething(found.literal) {
		return
	}
	if sharesTransactionClient(found.literal, awaits) || nestModuleImports(found.literal, awaits, context.File) {
		return
	}
	if countWithIO(awaits, context.File) < 2 {
		return
	}
	if isSerialTwinOfCombinator(found.literal, awaits) {
		return
	}
	shape := "object"
	if found.literal.Kind == ast.KindArrayLiteralExpression {
		shape = "array"
	}
	context.Report(call, literalAwaitsRuleID,
		fmt.Sprintf("This %s literal awaits %s values one after another, so it looks parallel but takes the sum of all the waits instead of the slowest one. ", shape, jskit.NumberToString(float64(len(awaits))))+
			"Independent calls can overlap with `await Promise.all([...])`. Verify that their resources support concurrency and that later calls may start even if an earlier one fails.",
		"", independentReadDetails(context, found.literal, awaits))
}

// countWithIO is `awaits.filter((awaited) => !isInProcessWork(awaited)).length`.
func countWithIO(awaits []*ast.Node, file *ast.SourceFile) int {
	count := 0
	for _, awaited := range awaits {
		if !isInProcessWork(awaited, file) {
			count++
		}
	}
	return count
}
