// Port of lib/security/request-forgery/request-target-helpers.ts.
package secmisc

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Basic lookups shared by the request-forgery rules: argument and option values, response receivers, hop tiering, and
// stable references to the traced value.

const secondHopReason = "Reached through two calls; confirm the intermediate functions do not validate the value."

// Parameter names that hold an HTTP response (Express, Fastify, Koa, Hono) in practice.
var responseNames = map[string]bool{"res": true, "response": true, "reply": true, "ctx": true, "context": true, "c": true}

// Response methods that return the response, so a chain through them still ends on it.
var chainedResponseMethods = map[string]bool{
	"status": true, "code": true, "type": true, "set": true, "header": true, "cookie": true, "clearCookie": true,
}

// Trace labels for the Host header: `req.headers.host`, `req.hostname`, `req.get('host')`, `@Headers('host') host`.
var hostHeaderLabel = jsre.MustCompile(
	"(?:headers?\\W+(?:x-forwarded-)?host\\b|\\b(?:req|request|ctx)\\.host(?:name)?\\b|\\.(?:get|header)\\(['\"`](?:x-forwarded-)?host['\"`]|@HostParam)",
	"i")

// NameText is the text of an identifier or string-like name; ok is false when the TS returns undefined.
func NameText(name *ast.Node) (text string, ok bool) {
	if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
		return name.Text(), true
	}
	return "", false
}

// PropertyValue is the value of property `name` in an object literal argument, for `{ url }` and `{ url: target }`. Nil
// when undefined.
func PropertyValue(argument *ast.Node, name string) *ast.Node {
	literal := securitybindings.StripExpression(argument)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for _, property := range literal.Properties() {
		if ast.IsPropertyAssignment(property) {
			if text, ok := NameText(property.Name()); ok && text == name {
				return tsx.Unreparse(property.Initializer())
			}
		}
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == name {
			return property.Name()
		}
	}
	return nil
}

// CalleeName is the callee's identifier or property name; ok is false when the TS returns undefined.
func CalleeName(call *ast.Node) (name string, ok bool) {
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// IsResponseReceiver: `res.redirect(...)`: the receiver is an identifier named like a response, or `this.res`, possibly
// through chained setters such as `res.status(302).redirect(...)`.
func IsResponseReceiver(expression *ast.Node) bool {
	receiver := securitybindings.StripExpression(expression)
	for ast.IsCallExpression(receiver) {
		callee := tsx.Unreparse(receiver.Expression())
		if !ast.IsPropertyAccessExpression(callee) || !chainedResponseMethods[callee.Name().Text()] {
			break
		}
		receiver = securitybindings.StripExpression(tsx.Unreparse(callee.Expression()))
	}
	if ast.IsIdentifier(receiver) {
		return responseNames[receiver.Text()]
	}
	return ast.IsPropertyAccessExpression(receiver) &&
		tsx.Unreparse(receiver.Expression()).Kind == ast.KindThisKeyword &&
		responseNames[receiver.Name().Text()]
}

func IsHostHeader(trace model.Trace) bool {
	return hostHeaderLabel.Test(trace.Label)
}

// HopReason is the second-hop reason; ok is false when the TS returns undefined.
func HopReason(trace model.Trace) (reason string, ok bool) {
	if trace.Hops >= 2 {
		return secondHopReason, true
	}
	return "", false
}

// ConstantDeclaration is the `const` variable declaration (with initializer) an identifier refers to, or nil.
func ConstantDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	if coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return declaration
	}
	return nil
}

// ScopeOf is the body of the function around `sink`, or its source file.
func ScopeOf(sink *ast.Node) *ast.Node {
	function := tsx.FindAncestor(sink, ast.IsFunctionLike)
	if function != nil {
		if body := function.Body(); body != nil {
			return body
		}
	}
	return ast.GetSourceFileOfNode(sink).AsNode()
}

// StableIdentifier returns the identifier when it is a parameter or constant that is not reassigned around the sink,
// else nil. `properties` is the TS default `false`.
func StableIdentifier(node *ast.Node, sink *ast.Node, typeChecker *checker.Checker, properties bool) *ast.Node {
	value := securitybindings.StripExpression(node)
	if value == nil || !ast.IsIdentifier(value) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !(ast.IsParameterDeclaration(declaration) || ConstantDeclaration(value, typeChecker) != nil) {
		return nil
	}
	sinkScope := ScopeOf(sink)
	readScope := ScopeOf(value)
	declarationScope := ScopeOf(declaration)
	reassignedAfter := func(scope *ast.Node, capture *ast.Node) bool {
		if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
			return taintpath.IsReassigned(scope, symbol, typeChecker, properties, nil)
		}
		captureStart := tsx.Start(ast.GetSourceFileOfNode(capture), capture)
		for _, statement := range tsx.Statements(scope) {
			if statement.End() > captureStart && taintpath.IsReassigned(statement, symbol, typeChecker, properties, nil) {
				return true
			}
		}
		return false
	}
	if !taintpath.IsReassigned(sinkScope, symbol, typeChecker, properties, nil) &&
		(readScope == sinkScope ||
			(!reassignedAfter(readScope, value) &&
				(declarationScope == readScope ||
					declarationScope == sinkScope ||
					!reassignedAfter(declarationScope, readScope)))) {
		return value
	}
	return nil
}

func SameValue(node *ast.Node, reference *ast.Node, typeChecker *checker.Checker) bool {
	value := securitybindings.StripExpression(node)
	expected := securitybindings.StripExpression(reference)
	if value == nil || expected == nil {
		return false
	}
	if ast.IsStringLiteralLike(expected) {
		return ast.IsStringLiteralLike(value) && value.Text() == expected.Text()
	}
	if !ast.IsIdentifier(value) || !ast.IsIdentifier(expected) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(expected)
	return symbol != nil && typeChecker.GetSymbolAtLocation(value) == symbol
}

// MethodCall is `receiver.method(argument)` with exactly one argument.
type MethodCall struct {
	Call     *ast.Node
	Receiver *ast.Node
}

// RequestTargetHelpersMethodCall is `methodCall` of request-target-helpers.ts. Nil when undefined.
func RequestTargetHelpersMethodCall(node *ast.Node, method string) *MethodCall {
	if node == nil || !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 1 {
		return nil
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(node.Expression()))
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == method {
		return &MethodCall{Call: node, Receiver: tsx.Unreparse(callee.Expression())}
	}
	return nil
}
