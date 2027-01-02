// The evidence that shows a nosql-operator-injection finding by default.
package injectionmysql

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A body or query field can arrive as an object; `$where` also runs the text of a path parameter.
var clientObjectSource = jsre.MustCompile(`^req\.(?:body|query)\b`, "")
var clientTextSource = jsre.MustCompile(`^req\.(?:body|query|params)\b`, "")
var querySource = jsre.MustCompile(`^req\.query\b`, "")

// Schema libraries that a file reading the request may check it with.
var schemaModules = []string{"'zod'", `"zod"`, "'joi'", `"joi"`, "'yup'", `"yup"`, "'ajv'", `"ajv"`, "'superstruct'", "'class-validator'", `"class-validator"`, "'valibot'", `"valibot"`}

// The sentence names MongoDB, and MikroORM reads the same operators on SQL databases.
var sqlCapableORM = jsre.MustCompile(`@mikro-orm/`, "")

var usesMongoByProgram = rule.NewKey[bool]("injectionmysql.usesMongoByProgram")

// usesMongo: some file names a MongoDB client, opens a collection or writes a script.
func usesMongo(program *rule.Program) bool {
	return usesMongoByProgram.InProgram(program, func() bool {
		return injectionrequestforgery.ProjectText(program, func(text string) bool {
			return strings.Contains(text, "ongo") || strings.Contains(text, "ollection(") || strings.Contains(text, "$where")
		})
	})
}

// Packages and the Mongoose option that remove operators from request values.
var operatorRemoval = jsre.MustCompile(`mongo-sanitize|sanitizeFilter`, "")

var jsonBodyParser = jsre.MustCompile(`\bjson\(|\bbodyParser\(|extended['"]?\s*:\s*true`, "")
var formBodyParser = jsre.MustCompile(`\burlencoded\(`, "")
var flatQueryParser = jsre.MustCompile(`query parser['"]\s*,\s*(?:false|['"]simple)`, "")
var nestedQueryParser = jsre.MustCompile(`query parser['"]\s*,\s*(?:true|['"]extended)`, "")

// requestShapes is what the project's parsers and sanitizers leave of an object a client sends.
type requestShapes struct {
	removesOperators, bodyIsFlat, queryIsFlat, queryIsNested bool
}

var requestShapesByProgram = rule.NewKey[requestShapes]("injectionmysql.requestShapesByProgram")

func requestShapesOf(program *rule.Program) requestShapes {
	return requestShapesByProgram.InProgram(program, func() requestShapes {
		mentions := func(pattern *jsre.Regexp) bool { return injectionrequestforgery.ProjectMentions(program, pattern) }
		return requestShapes{
			removesOperators: mentions(operatorRemoval),
			bodyIsFlat:       mentions(formBodyParser) && !mentions(jsonBodyParser),
			queryIsFlat:      mentions(flatQueryParser),
			queryIsNested:    mentions(nestedQueryParser),
		}
	})
}

// mayTakeClientFilter: `list.find((entry) => ...)` and `find('name')` hold no filter that could be proven.
func mayTakeClientFilter(call *ast.Node, context *model.SecurityRuleContext) bool {
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		return !ast.IsFunctionLike(argument) && !ast.IsLiteralExpression(argument)
	}) && (context.Program == nil || usesMongo(context.Program))
}

func reportQueryInput(context *model.SecurityRuleContext, report model.TracedReport, source *jsre.Regexp) {
	if report.ContextualReason != nil || !isClientShaped(context, report, source) {
		injection.ReportTraced(context, report)
		return
	}
	details := rule.NewObject().Set("taint", report.Trace).Set("confidence", confirmedConfidence).Set("confidenceReason", evidence.ClientShapedQuery)
	contextual, _ := secmisc.HopReason(*report.Trace)
	context.Report(report.Node, report.RuleID, report.Message, contextual, details)
}

func isClientShaped(context *model.SecurityRuleContext, report model.TracedReport, source *jsre.Regexp) bool {
	trace := report.Trace
	if !source.Test(trace.Label) || context.Program == nil || trace.SourceNode == nil || sqlCapableORM.Test(context.File.Text()) {
		return false
	}
	sourceText := ast.GetSourceFileOfNode(trace.SourceNode).Text()
	if slices.ContainsFunc(schemaModules, func(name string) bool { return strings.Contains(sourceText, name) }) {
		return false
	}
	// Flat text is enough for a script, and for a filter whose keys the client chooses.
	isText := source == clientTextSource
	if !isText && (requestShapesOf(context.Program).removesOperators || (!trace.Whole && !canHoldObject(trace, context))) {
		return false
	}
	if isText && isCleanedText(report.Node, context, 0) {
		return false
	}
	query := tsx.FindAncestor(report.Node, ast.IsCallExpression)
	if query == nil {
		query = report.Node
	}
	return !injectionrequestforgery.IsTracedValueChecked(report.Node, query, trace, context, injectionrequestforgery.ValueChecks{MethodCalls: !isText})
}

// A replaced character class that keeps only listed characters, or one that handles quotes.
var cleaningPattern = jsre.MustCompile(`^/\(?\[\^|^/\\[WD]|['"]`, "")

const maxCleanedDepth = 6

// isCleanedText: every request value in the script text went through a `replace` that leaves no script characters. The
// trace follows such a helper, so this asks again.
func isCleanedText(expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := skipOuterExpressions(expression)
	if node == nil || depth > maxCleanedDepth || context.Taint.Trace(node, model.SinkKindCode, nil) == nil {
		return true
	}
	areCleaned := func(parts ...*ast.Node) bool {
		return !slices.ContainsFunc(parts, func(part *ast.Node) bool { return !isCleanedText(part, context, depth+1) })
	}
	switch {
	case ast.IsIdentifier(node):
		initializer := injection.InitializerOf(node, context.Checker)
		return initializer != nil && areCleaned(initializer)
	case ast.IsTemplateExpression(node):
		return !slices.ContainsFunc(node.AsTemplateExpression().TemplateSpans.Nodes, func(span *ast.Node) bool { return !areCleaned(span.Expression()) })
	case ast.IsBinaryExpression(node):
		return areCleaned(node.AsBinaryExpression().Left, node.AsBinaryExpression().Right)
	case ast.IsConditionalExpression(node):
		return areCleaned(node.AsConditionalExpression().WhenTrue, node.AsConditionalExpression().WhenFalse)
	case ast.IsCallExpression(node):
		if replacesScriptCharacters(node) {
			return true
		}
		declaration := astkit.ResolvedDeclaration(node, context.Checker)
		return declaration != nil && ast.IsFunctionLike(declaration) && declaration.Body() != nil && replacesScriptCharacters(declaration.Body())
	}
	return false
}

func replacesScriptCharacters(node *ast.Node) bool {
	if ast.IsCallExpression(node) && strings.HasPrefix(injection.MethodName(node), "replace") {
		pattern := astkit.Argument(node, 0)
		if pattern != nil && (ast.IsRegularExpressionLiteral(pattern) || ast.IsStringLiteralLike(pattern)) && cleaningPattern.Test(pattern.Text()) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, replacesScriptCharacters)
}

// canHoldObject: a form parser without `extended` and the query parser of Express 5 only produce texts and lists.
func canHoldObject(trace *model.Trace, context *model.SecurityRuleContext) bool {
	shapes := requestShapesOf(context.Program)
	if !querySource.Test(trace.Label) {
		return !shapes.bodyIsFlat
	}
	if shapes.queryIsFlat || shapes.queryIsNested {
		return shapes.queryIsNested
	}
	express := perfmisc.ExpressDependency(context.Program, ast.GetSourceFileOfNode(trace.SourceNode).FileName())
	return express.Declared && express.Major != nil && *express.Major < 5
}
