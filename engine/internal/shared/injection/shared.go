// Port of lib/security/injection/shared.ts.
package injection

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taint"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const secondHopReason = "Reached through two calls; confirm the intermediate functions do not validate the value."

// Bounds the alias chains followed when a value is created by a library call in another statement.
const maxAliasDepth = 4

// fallbackOperators are the operators whose operands may both be the created value.
var fallbackOperators = []ast.Kind{ast.KindBarBarToken, ast.KindQuestionQuestionToken}

// FactoryTest: a call or `new` expression that creates a value, such as `mysql.createPool(...)`.
type FactoryTest func(creation *ast.Node) bool

// FieldWrite is one element of fieldWritesOf's result: { name, assignment }. Name is "" for a computed key, which the
// TypeScript leaves undefined.
type FieldWrite struct {
	Name       string
	Assignment *ast.Node
}

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// ` (`req.query.sort`)` for a message, or an empty string without a trace.
// SourceSuffix: trace may be nil.
func SourceSuffix(trace *model.Trace) string {
	if trace == nil {
		return ""
	}
	return " (`" + trace.Label + "`)"
}

// Two call boundaries leave room for validation the engine did not see (security design section
// 2.5). "" is the TypeScript's undefined.
func hopReason(trace *model.Trace) string {
	if trace != nil && trace.Hops >= 2 {
		return secondHopReason
	}
	return ""
}

// ReportTraced: contextualReason is nil where the TypeScript omits it (`??` keeps an explicit empty string).
func ReportTraced(context *model.SecurityRuleContext, node *ast.Node, ruleID string, message string, trace *model.Trace, contextualReason *string) {
	reason := hopReason(trace)
	if contextualReason != nil {
		reason = *contextualReason
	}
	// `trace && { taint: trace }`
	var details *rule.Object
	if trace != nil {
		details = rule.NewObject().Set("taint", trace)
	}
	context.Report(node, ruleID, message, reason, details)
}

// The called property name, or undefined.
// MethodName returns the called property name, "" where the TypeScript returns undefined (a property name is
// never empty). call is a CallExpression.
func MethodName(call *ast.Node) string {
	callee := skipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

// `eval`, `RegExp`, `setTimeout`: an identifier that is not declared anywhere in the project.
// IsGlobalName: identifier is any node; names is a read-only membership set.
func IsGlobalName(identifier *ast.Node, names map[string]bool, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(identifier) || !names[identifier.Text()] {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// The export a library call stands for: 'render' for `ejs.render(...)`, `render(...)` and
// `ejs.default.render(...)`.
// CalledExport returns "" where the TypeScript returns undefined; found may be nil.
func CalledExport(found *model.LibraryCall) string {
	if found == nil {
		return ""
	}
	if found.Method != nil && *found.Method != "" && (found.Exported == nil || *found.Exported != *found.Method) {
		return *found.Method
	}
	if found.Exported == nil {
		return ""
	}
	return *found.Exported
}

// valueDeclaration is valueDeclaration of shared.ts; nil where the TypeScript returns undefined. identifier is a
// MemberName.
func valueDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var symbol *ast.Symbol
	parent := tsx.Parent(identifier)
	if parent != nil && ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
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

// The expression a `const` (or an imported `const`, default export or `module.exports =`) was
// initialised with.
// InitializerOf returns nil where the TypeScript returns undefined. identifier is a MemberName.
func InitializerOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := valueDeclaration(identifier, typeChecker)
	if declaration == nil {
		return nil
	}
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		initializer := declaration.Initializer()
		if initializer == nil {
			return nil
		}
		return skipOuterExpressions(initializer)
	}
	if ast.IsExportAssignment(declaration) {
		return skipOuterExpressions(declaration.Expression())
	}
	if ast.IsBinaryExpression(declaration) {
		return skipOuterExpressions(declaration.AsBinaryExpression().Right)
	}
	return nil
}

// The field writes (`options.shell = true`) to the local object `identifier` names, which change
// what its literal initializer says.
// FieldWritesOf: identifier is an Identifier.
func FieldWritesOf(identifier *ast.Node, typeChecker *checker.Checker) []FieldWrite {
	declaration := valueDeclaration(identifier, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return []FieldWrite{}
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if scope == nil {
		return []FieldWrite{}
	}
	writes := []FieldWrite{}
	for _, write := range taint.FieldWritesTo(declaration, scope, typeChecker) {
		if len(write.Path) != 1 {
			continue
		}
		name := ""
		if write.Path[0] != nil {
			name = *write.Path[0]
		}
		writes = append(writes, FieldWrite{Name: name, Assignment: write.Assignment})
	}
	return writes
}

// The arguments in the positions the callee receives them: `f(...['a', b])` passes `'a'`, then `b`.
// A spread of anything else stays a spread, since the positions it fills are unknown.
// PositionalArguments: args are Expressions.
func PositionalArguments(args []*ast.Node) []*ast.Node {
	positional := []*ast.Node{}
	for _, argument := range args {
		var spread *ast.Node
		if ast.IsSpreadElement(argument) {
			spread = skipOuterExpressions(argument.Expression())
		}
		if spread != nil && ast.IsArrayLiteralExpression(spread) {
			positional = append(positional, PositionalArguments(spread.Elements())...)
		} else {
			positional = append(positional, argument)
		}
	}
	return positional
}

// The value of `module.exports = value` or `export = value` in a project source file.
func moduleExportValue(sourceFile *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if sourceFile.AsSourceFile().IsDeclarationFile {
		return nil
	}
	moduleSymbol := typeChecker.GetSymbolAtLocation(sourceFile)
	var exported *ast.Symbol
	if moduleSymbol != nil {
		exported = moduleSymbol.Exports[ast.InternalSymbolNameExportEquals]
	}
	var assignment *ast.Node
	if exported != nil {
		assignment = exported.ValueDeclaration
		if assignment == nil && len(exported.Declarations) > 0 {
			assignment = exported.Declarations[0]
		}
	}
	if assignment != nil && ast.IsBinaryExpression(assignment) {
		return skipOuterExpressions(assignment.AsBinaryExpression().Right)
	}
	if assignment != nil && ast.IsExportAssignment(assignment) {
		return skipOuterExpressions(assignment.Expression())
	}
	return nil
}

// `require('./db')` becomes the value that module exports, or nil (the TypeScript's undefined); anything else is
// returned unchanged.
func requiredModule(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsCallExpression(expression) {
		callee := tsx.Unreparse(expression.Expression())
		arguments := tsx.Arguments(expression)
		if ast.IsIdentifier(callee) && callee.Text() == "require" && len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) {
			symbol := typeChecker.GetSymbolAtLocation(arguments[0])
			var declaration *ast.Node
			if symbol != nil {
				declaration = symbol.ValueDeclaration
				if declaration == nil && len(symbol.Declarations) > 0 {
					declaration = symbol.Declarations[0]
				}
			}
			if declaration != nil && ast.IsSourceFile(declaration) {
				return moduleExportValue(declaration, typeChecker)
			}
			return nil
		}
	}
	return expression
}

func isNamespaceImport(expression *ast.Node, typeChecker *checker.Checker) bool {
	object := skipOuterExpressions(expression)
	if !ast.IsIdentifier(object) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(object)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsNamespaceImport(declaration) {
			return true
		}
	}
	return false
}

// mysql2's `pool.promise()` wraps the same pool: the expression it was called on, or nil.
func promiseWrapped(value *ast.Node) *ast.Node {
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) > 0 {
		return nil
	}
	callee := skipOuterExpressions(value.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "promise" {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

func isFallbackOperator(kind ast.Kind) bool {
	for _, operator := range fallbackOperators {
		if operator == kind {
			return true
		}
	}
	return false
}

// True when `expression` is a value created by a call or `new` that `isFactory(callOrNew)` accepts,
// followed through `const` aliases, imports, `require`, `await`, `.promise()` and `a || b` /
// `a ?? b`: `const pool = mysql.createPool(...)`, then `pool`.
// CreatedBy: expression may be nil; depth starts at 0.
func CreatedBy(expression *ast.Node, isFactory FactoryTest, typeChecker *checker.Checker, depth int) bool {
	if expression == nil || depth > maxAliasDepth {
		return false
	}
	stripped := securitybindings.StripExpression(expression)
	value := requiredModule(stripped, typeChecker)
	if value != stripped {
		return CreatedBy(value, isFactory, typeChecker, depth+1)
	}
	if ast.IsIdentifier(value) {
		return CreatedBy(InitializerOf(value, typeChecker), isFactory, typeChecker, depth+1)
	}
	// `db.reviews` after `import * as db from './db'`: the export's own name resolves to its
	// declaration.
	if ast.IsPropertyAccessExpression(value) && isNamespaceImport(value.Expression(), typeChecker) {
		return CreatedBy(InitializerOf(value.Name(), typeChecker), isFactory, typeChecker, depth+1)
	}
	wrapped := promiseWrapped(value)
	if wrapped != nil {
		return CreatedBy(wrapped, isFactory, typeChecker, depth+1)
	}
	if ast.IsCallExpression(value) || ast.IsNewExpression(value) {
		return isFactory(value)
	}
	if ast.IsBinaryExpression(value) && isFallbackOperator(value.AsBinaryExpression().OperatorToken.Kind) {
		binary := value.AsBinaryExpression()
		return CreatedBy(binary.Left, isFactory, typeChecker, depth+1) || CreatedBy(binary.Right, isFactory, typeChecker, depth+1)
	}
	return false
}

// The object literal an expression is, or that a local `const` holds.
// LocalLiteral returns nil where the TypeScript returns undefined. node is an Expression.
func LocalLiteral(node *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := skipOuterExpressions(node)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		initializer = InitializerOf(value, context.Checker)
	}
	if initializer == nil {
		return nil
	}
	local := skipOuterExpressions(initializer)
	if ast.IsObjectLiteralExpression(local) {
		return local
	}
	return nil
}
