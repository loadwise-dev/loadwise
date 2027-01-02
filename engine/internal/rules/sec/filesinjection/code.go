// `code-injection`: request data evaluated as JavaScript or loaded as a module.
// `template-injection`: request data compiled as a server-side template, whose expressions run with
// the server's privileges.
// `insecure-deserialization`: request data revived by a serializer that rebuilds functions from it.
package filesinjection

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var evaluatingGlobals = map[string]bool{"eval": true, "Function": true, "setTimeout": true, "setInterval": true, "require": true}
var globalObjects = []string{"globalThis", "window", "global", "self"}
var vmFunctions = map[string]bool{"runInNewContext": true, "runInContext": true, "runInThisContext": true, "compileFunction": true, "Script": true}
var parameterEvaluators = map[string]bool{"eval": true, "Function": true}

// The rule ids of the code checks.
const (
	codeInjectionRuleId           = "code-injection"
	templateInjectionRuleId       = "template-injection"
	insecureDeserializationRuleId = "insecure-deserialization"
)

const parameterReason = "Contextual: the evaluated text comes from a function parameter; confirm callers never pass untrusted input."

// Module -> exports whose first argument is template text.
var templateCompilers = map[string]map[string]bool{
	"ejs":        {"render": true, "compile": true},
	"pug":        {"render": true, "compile": true},
	"handlebars": {"compile": true, "precompile": true},
	"nunjucks":   {"renderString": true, "compile": true},
	"mustache":   {"render": true},
	"lodash":     {"template": true},
	// lodash.template and lodash/template export the function itself, as `default`.
	"lodash.template": {"default": true},
	"lodash/template": {"default": true},
	"underscore":      {"template": true},
	"dot":             {"template": true, "compile": true},
	// eta 3 instance methods; `render` takes a template name there, not template text.
	"eta": {"renderString": true, "renderStringAsync": true, "compile": true},
	// Liquid cannot run JavaScript, but a caller-written template can read any value in scope.
	"liquidjs": {"parse": true, "parseAndRender": true, "parseAndRenderSync": true},
}

var templateMethodNames = map[string]bool{
	"render":             true,
	"compile":            true,
	"precompile":         true,
	"renderString":       true,
	"renderStringAsync":  true,
	"template":           true,
	"default":            true,
	"parse":              true,
	"parseAndRender":     true,
	"parseAndRenderSync": true,
}

// Module -> exports that evaluate function source found in their input, so a crafted payload runs
// code while it is parsed (node-serialize's `_$$ND_FUNC$$_` IIFE, for one).
var functionRevivers = map[string]map[string]bool{
	"node-serialize":  {"unserialize": true},
	"serialize-to-js": {"deserialize": true},
	"funcster":        {"deepDeserialize": true},
}
var reviverMethodNames = map[string]bool{"unserialize": true, "deserialize": true, "deepDeserialize": true}

func codeMessage(label string) string {
	return "`" + label + "` is evaluated as code here. Parse the input as data (`JSON.parse`, a schema) or map it to a fixed set of functions."
}

func deserializationMessage(label string) string {
	return "`" + label + "` is deserialized by a library that can rebuild and run functions from it. Parse it with `JSON.parse` or a schema instead."
}

func templateMessage(label string) string {
	return "`" + label + "` is compiled as a template, which lets a caller run template code on the server. Keep templates fixed and pass input only as data."
}

// `const run = eval;` makes `run(...)` an evaluator call, also through `const again = run`. The
// visited identifiers stop a cycle.
func resolveAlias(callee *ast.Node, context *model.SecurityRuleContext, visited map[*ast.Node]bool) *ast.Node {
	if !ast.IsIdentifier(callee) || visited[callee] {
		return callee
	}
	visited[callee] = true
	initializer := injection.InitializerOf(callee, context.Checker)
	if initializer != nil {
		return resolveAlias(initializer, context, visited)
	}
	return callee
}

// The function a call invokes: `(0, eval)` calls `eval`.
func calledFunction(callee *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(callee))
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
		return calledFunction(value.AsBinaryExpression().Right)
	}
	return value
}

// 'eval' for `eval`, `globalThis.eval` and `window['eval']`, unless a local binding shadows the name
// or the global object. "" stands for undefined.
func globalFunctionName(callee *ast.Node, names map[string]bool, typeChecker *checker.Checker) string {
	if injection.IsGlobalName(callee, names, typeChecker) {
		return callee.Text()
	}
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return ""
	}
	name, found := coresyntaxast.StaticMemberName(callee)
	owner := sharedmisc.UnwrapExpression(expressionOf(callee))
	if !found || !names[name] {
		return ""
	}
	for _, global := range globalObjects {
		if coresyntaxast.IsUnshadowedGlobal(owner, global, typeChecker) {
			return name
		}
	}
	return ""
}

var vmModuleNames = []string{"node:vm", "'vm'", `"vm"`, "`vm`"}
var vmPrograms = rule.NewKey[bool]("filesinjection.programLoadsVM")

// mayRunVM spares a program without Node's `vm` from resolving the library of every plain call. A default report
// also leaves out a file that reaches `vm` only through another file's alias.
func mayRunVM(context *model.SecurityRuleContext) bool {
	if context.Scan.ProofOnly(codeInjectionRuleId) {
		return secexposure.FileMentions(context.File, vmModuleNames)
	}
	return vmPrograms.InProgram(context.Program, func() bool {
		return slices.ContainsFunc(context.Program.TS.GetSourceFiles(), func(source *ast.SourceFile) bool {
			return queryloopsguard.IsProjectSource(source) && secexposure.FileMentions(source, vmModuleNames)
		})
	})
}

// The arguments evaluated as code by this call or `new` expression.
func codeInputs(node *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	arguments := astkit.Arguments(node)
	if len(arguments) == 0 {
		return nil
	}
	callee := calledFunction(expressionOf(node))
	evaluator := resolveAlias(callee, context, map[*ast.Node]bool{})
	if ast.IsCallExpression(node) && callee.Kind == ast.KindImportKeyword {
		return []*ast.Node{arguments[0]}
	}
	// `eval(...['1', extra])` evaluates only the first element.
	args := injection.PositionalArguments(arguments)
	globalName := globalFunctionName(evaluator, evaluatingGlobals, context.Checker)
	if globalName != "" {
		if globalName == "Function" {
			return args
		}
		if ast.IsNewExpression(node) {
			return nil
		}
		first := at(args, 0)
		// A function passed to a timer is not evaluated as text.
		if first != nil && !ast.IsFunctionLike(first) {
			return []*ast.Node{first}
		}
		return nil
	}
	if ast.IsPropertyAccessExpression(callee) && !vmFunctions[callee.Name().Text()] {
		return nil
	}
	if !mayRunVM(context) {
		return nil
	}
	library := context.LibraryCall(node)
	name := injection.CalledExport(library)
	if libraryModuleIs(library, "vm") && name != "" && vmFunctions[name] {
		return []*ast.Node{at(args, 0)}
	}
	return nil
}

func templateInput(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(call))
	if ast.IsPropertyAccessExpression(callee) && !templateMethodNames[callee.Name().Text()] {
		return nil
	}
	library := context.LibraryCall(call)
	var compiler map[string]bool
	if library != nil && library.Module != nil {
		compiler = templateCompilers[*library.Module]
	}
	name := injection.CalledExport(library)
	if name != "" && compiler[name] {
		return arguments[0]
	}
	return nil
}

func revivedInput(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(call))
	if ast.IsPropertyAccessExpression(callee) && !reviverMethodNames[callee.Name().Text()] {
		return nil
	}
	library := context.LibraryCall(call)
	var revivers map[string]bool
	if library != nil && library.Module != nil {
		revivers = functionRevivers[*library.Module]
	}
	name := injection.CalledExport(library)
	if name != "" && revivers[name] {
		return arguments[0]
	}
	return nil
}

// Whether any identifier in `expression` is a function parameter, such as the value of a
// `JSON.parse` reviver.
func derivesFromParameter(expression *ast.Node, typeChecker *checker.Checker) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || ast.IsFunctionLike(node) {
			return
		}
		if ast.IsIdentifier(node) {
			symbol := typeChecker.GetSymbolAtLocation(node)
			found = symbol != nil && slices.ContainsFunc(symbol.Declarations, ast.IsParameterDeclaration)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return found
}

// `eval`, `Function` and the vm functions only: a parameter reaching `require`, `import` or a timer
// is a common idiom.
func isEvaluatorCall(node *ast.Node, context *model.SecurityRuleContext) bool {
	callee := resolveAlias(calledFunction(expressionOf(node)), context, map[*ast.Node]bool{})
	if globalFunctionName(callee, parameterEvaluators, context.Checker) != "" {
		return true
	}
	return context.LibraryCall(node) != nil
}

// CheckCode expects node to be a CallExpression or NewExpression.
func CheckCode(node *ast.Node, context *model.SecurityRuleContext) {
	for _, argument := range codeInputs(node, context) {
		// `new Function(...parts)` evaluates whatever the spread supplies.
		input := argument
		if argument != nil && ast.IsSpreadElement(argument) {
			input = expressionOf(argument)
		}
		if input == nil || ast.IsStringLiteralLike(input) {
			continue
		}
		trace := context.Taint.Trace(input, model.SinkKindCode, nil)
		// A value carried through two or more functions gets its own hiding reason from ReportTraced. `require`,
		// `import` and a timer do not run the value itself as code.
		if trace != nil && trace.SourceKind == "request" && trace.Hops < 2 && isEvaluatorCall(node, context) {
			details := rule.NewObject().Set("taint", trace).Set("confidence", "confirmed").Set("confidenceReason", evidence.RequestRunAsCode)
			context.Report(input, codeInjectionRuleId, codeMessage(trace.Label), "", details)
		} else if trace != nil {
			injection.ReportTraced(context, model.TracedReport{Node: input, RuleID: codeInjectionRuleId, Message: codeMessage(trace.Label), Trace: trace})
		} else if isEvaluatorCall(node, context) && derivesFromParameter(input, context.Checker) {
			injection.ReportTraced(context, model.TracedReport{Node: input, RuleID: codeInjectionRuleId, Message: codeMessage(context.NodeText(input)), ContextualReason: stringPointer(parameterReason)})
		}
	}
}

// CheckTemplate expects node to be a CallExpression.
func CheckTemplate(call *ast.Node, context *model.SecurityRuleContext) {
	input := templateInput(call, context)
	if input == nil || ast.IsStringLiteralLike(input) {
		return
	}
	trace := context.Taint.Trace(input, model.SinkKindTemplate, nil)
	if trace != nil {
		injection.ReportTraced(context, model.TracedReport{Node: input, RuleID: templateInjectionRuleId, Message: templateMessage(trace.Label), Trace: trace})
	}
}

// CheckDeserialization expects node to be a CallExpression.
func CheckDeserialization(call *ast.Node, context *model.SecurityRuleContext) {
	input := revivedInput(call, context)
	if input == nil || ast.IsStringLiteralLike(input) || ast.IsSpreadElement(input) {
		return
	}
	trace := context.Taint.Trace(input, model.SinkKindCode, nil)
	if trace != nil {
		injection.ReportTraced(context, model.TracedReport{Node: input, RuleID: insecureDeserializationRuleId, Message: deserializationMessage(trace.Label), Trace: trace})
	}
}
