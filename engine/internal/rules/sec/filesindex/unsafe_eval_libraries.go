// Port of lib/security/unsafe-eval-libraries.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// `vm-sandbox-escape` for npm packages sold as a "safe eval": safe-eval, notevil and static-eval.
// Each has public sandbox escapes, so evaluating anything but fixed text with them runs host code.

// Module -> exports that evaluate their first argument. '*' and 'default' are the module function
// itself (`require('safe-eval')`, `import safeEval from 'safe-eval'`).
var evaluatorExports = map[string]map[string]bool{
	"safe-eval":   {"*": true, "default": true},
	"notevil":     {"*": true, "default": true, "eval": true},
	"static-eval": {"*": true, "default": true},
}

// moduleNames is Object.keys(evaluatorExports), in declaration order.
var moduleNames = []string{"safe-eval", "notevil", "static-eval"}

const maxAliasDepth = 4

// `require('notevil').eval(code)`, `require('notevil')['eval']` and `(await import('notevil')).eval`:
// the shared resolver reads a module receiver only through a variable. Returns nil where the TypeScript returns
// undefined.
func requiredMember(callee *ast.Node, context *model.SecurityRuleContext) *model.ModuleBinding {
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
	owner := coresyntaxast.ResolveRequiredModule(receiver, context.Checker)
	if owner == nil {
		owner = coresyntaxast.ResolveDynamicImport(receiver)
	}
	member, hasMember := coresyntaxast.StaticMemberName(callee)
	if owner == nil || !hasMember {
		return nil
	}
	return &model.ModuleBinding{Module: owner.Module, Exported: &member}
}

// invokedCall is the `{ callee, args }` object invokedFunction returns.
type invokedCall struct {
	callee    *ast.Node
	arguments []*ast.Node
}

// The function an evaluation runs and its arguments: `f(code)`, `new f(code)`, `f.call(self, code)`
// or `f.apply(self, [code])`. Returns nil where the TypeScript returns undefined.
func invokedFunction(call *ast.Node) *invokedCall {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	arguments := tsx.Arguments(call)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(callee) {
		return &invokedCall{callee: callee, arguments: arguments}
	}
	target := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
	if callee.Name().Text() == "call" {
		return &invokedCall{callee: target, arguments: arguments[min(1, len(arguments)):]}
	}
	if callee.Name().Text() != "apply" {
		return &invokedCall{callee: callee, arguments: arguments}
	}
	var list *ast.Node
	if len(arguments) > 1 {
		list = sharedmisc.UnwrapExpression(arguments[1])
	}
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	for _, element := range list.Elements() {
		if ast.IsSpreadElement(element) {
			return nil
		}
	}
	return &invokedCall{callee: target, arguments: list.Elements()}
}

// evaluatorModule returns "" where the TypeScript returns undefined.
func evaluatorModule(callee *ast.Node, context *model.SecurityRuleContext) string {
	binding := coresyntaxast.ImportedMember(callee, context.Checker)
	if binding == nil {
		binding = coresyntaxast.ResolveRequiredModule(callee, context.Checker)
	}
	if binding == nil {
		binding = requiredMember(callee, context)
	}
	if binding == nil || binding.Exported == nil || *binding.Exported == "" {
		return ""
	}
	exports, known := evaluatorExports[binding.Module]
	if !known {
		return ""
	}
	if exports[*binding.Exported] {
		return binding.Module
	}
	return ""
}

// constValue returns nil where the TypeScript returns undefined.
func constValue(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if ast.IsIdentifier(expression) {
		return sharedmisc.ConstInitializer(expression, context.Checker)
	}
	return nil
}

// variableDeclaration returns nil where the TypeScript returns undefined.
func variableDeclaration(binding *ast.Node) *ast.Node {
	declaration := binding
	for declaration != nil && ast.IsBindingElement(declaration) && declaration.AsBindingElement().DotDotDotToken == nil {
		declaration = declaration.Parent.Parent
	}
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		return declaration
	}
	return nil
}

// The value a local holds: a `const`, a `let` or `var` never assigned again, or the object a
// destructured name reads from (`const { body } = parse(source)`). Returns nil where the TypeScript returns undefined.
func localValue(identifier *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	var declaration *ast.Node
	if symbol != nil {
		declaration = variableDeclaration(symbol.ValueDeclaration)
	}
	if symbol == nil || declaration == nil || declaration.Initializer() == nil {
		return nil
	}
	constant := declaration.Parent.Flags&ast.NodeFlagsConst != 0
	if !constant {
		hasOtherInitializer := false
		for _, binding := range symbol.Declarations {
			other := variableDeclaration(binding)
			if other != declaration && other != nil && other.Initializer() != nil {
				hasOtherInitializer = true
				break
			}
		}
		scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
			return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
		})
		if hasOtherInitializer || scope == nil || taintpath.IsReassigned(scope, symbol, context.Checker, false, nil) {
			return nil
		}
	}
	return sharedmisc.UnwrapExpression(declaration.Initializer())
}

// Literals, no-substitution templates and `+` joins of them, directly or through `const`s.
func isFixedText(code *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	if ast.IsStringLiteralLike(code) {
		return true
	}
	if depth >= maxAliasDepth {
		return false
	}
	if ast.IsBinaryExpression(code) && code.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := code.AsBinaryExpression()
		return isFixedText(sharedmisc.UnwrapExpression(binary.Left), context, depth+1) &&
			isFixedText(sharedmisc.UnwrapExpression(binary.Right), context, depth+1)
	}
	initializer := constValue(code, context)
	return initializer != nil && isFixedText(initializer, context, depth+1)
}

// static-eval takes `parse(source).body[0].expression`. Taint stops at the parser call, so the
// parser's input stands for the AST. Locals, destructuring and member reads are followed on the way. Returns nil where
// the TypeScript returns undefined.
func parserInput(tree *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	current := sharedmisc.UnwrapExpression(tree)
	for aliases := 0; current != nil && aliases <= maxAliasDepth; {
		if ast.IsCallExpression(current) {
			arguments := tsx.Arguments(current)
			if len(arguments) == 0 {
				return nil
			}
			return arguments[0]
		}
		if ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) {
			current = sharedmisc.UnwrapExpression(tsx.Unreparse(current.Expression()))
		} else {
			if ast.IsIdentifier(current) {
				current = localValue(current, context)
			} else {
				current = nil
			}
			aliases++
		}
	}
	return nil
}

// CheckUnsafeEvalLibraryCall is checkUnsafeEvalLibraryCall of unsafe-eval-libraries.ts. The node is a CallExpression
// or NewExpression.
func CheckUnsafeEvalLibraryCall(call *ast.Node, context *model.SecurityRuleContext) {
	// Avoid resolving bindings in files that cannot import one of these packages. The answer is cached
	// per file: scanning the whole text on every call made this check quadratic in large files.
	if !secexposure.FileMentions(context.File, moduleNames) {
		return
	}
	invoked := invokedFunction(call)
	library := ""
	if invoked != nil {
		library = evaluatorModule(invoked.callee, context)
	}
	var codeArgument, scopeArgument *ast.Node
	if invoked != nil {
		if len(invoked.arguments) > 0 {
			codeArgument = invoked.arguments[0]
		}
		if len(invoked.arguments) > 1 {
			scopeArgument = invoked.arguments[1]
		}
	}
	if library == "" || codeArgument == nil || ast.IsSpreadElement(codeArgument) {
		return
	}
	code := sharedmisc.UnwrapExpression(codeArgument)
	var source *ast.Node
	if library == "static-eval" {
		source = parserInput(codeArgument, context)
	}
	trace := context.Taint.Trace(codeArgument, model.SinkKindCode, nil)
	if trace == nil && source != nil {
		trace = context.Taint.Trace(source, model.SinkKindCode, nil)
	}
	// static-eval's variables are values the AST may read, not code it runs.
	if trace == nil && scopeArgument != nil && library != "static-eval" {
		trace = context.Taint.Trace(scopeArgument, model.SinkKindCode, nil)
	}
	// static-eval takes a parsed AST and is meant for build-time code, so only request data counts.
	if trace == nil && (library == "static-eval" || isFixedText(code, context, 0)) {
		return
	}

	contextualReason := ""
	var details *rule.Object
	if trace != nil {
		details = rule.NewObject().Set("taint", trace)
	} else {
		contextualReason = "The analysis could not trace the evaluated code to an untrusted source. Verify who supplies it."
	}
	context.Report(
		call,
		"vm-sandbox-escape",
		"`"+library+"` is not a sandbox: it has public escapes that run host code. Parse the input as data, or run it in `isolated-vm` or an OS-level sandbox.",
		contextualReason,
		details,
	)
}
