// template-autoescape-disabled: a template engine configured to stop HTML-escaping every value it renders.
package exposureprototype

import (
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// TemplateAutoescapeNamespace holds the template autoescape checks. Every file of this package has its own table, so
// the name carries the file stem. Registered in register.go.
var TemplateAutoescapeNamespace model.SecurityCheckModule

const templateAutoescapeRuleId = "template-autoescape-disabled"
const templateAutoescapeMessage = "HTML escaping is turned off for every template this engine renders, so a user-controlled value shown in any view can run as script. Keep escaping on and mark trusted HTML one value at a time."
const liquidMessage = "This liquidjs engine does not HTML-escape the values it renders, so a user-controlled value shown in an HTML view can run as script. Set `outputEscape: 'escape'` and mark trusted HTML with the `raw` filter."
const toolingReason = "Runs in CLI or test tooling rather than a server request path."

// Replacing the escape function with one that returns its input is also how these engines render plain text (emails,
// code, config files), where no HTML escaping is wanted.
const identityEscapeReason = "Contextual: an escape function that returns its input is also used to render plain text such as emails or config files; confirm this engine never renders HTML."
const liquidReason = "Contextual: liquidjs leaves output unescaped by default, which is right when it renders text such as emails or config files; confirm this engine never renders HTML."

// Handlebars also renders SQL, CQL, JSON and webhook bodies, where `noEscape` is required; only a file that
// visibly renders HTML keeps the finding at default level.
const plainTextHandlebarsReason = "Contextual: Handlebars with noEscape also renders plain text such as SQL statements, JSON or webhook bodies, and this file shows no HTML rendering; confirm this template never produces HTML."

var htmlRenderingContext = jsre.MustCompile(`\bres\.(?:send|write|end|render)\s*\(|\.(?:inner|outer)HTML\b|dangerouslySetInnerHTML|text\/html|\.(?:html?|hbs|handlebars)['"\x60]|\bhtml\s*:|\bapp\.engine\s*\(|view engine`, "")

// escapeSetting is [index of the options argument, option name, value that disables escaping].
type escapeSetting struct {
	argumentIndex int
	optionName    string
	disables      func(node *ast.Node) bool
}

var escapeSettings = map[string]map[string]escapeSetting{
	"swig": {"setDefaults": {0, "autoescape", secexposure.IsFalse}},
	"nunjucks": {
		"configure":   {-1, "autoescape", secexposure.IsFalse},
		"Environment": {1, "autoescape", secexposure.IsFalse},
	},
	"handlebars": {
		"compile":    {1, "noEscape", secexposure.IsTrue},
		"precompile": {1, "noEscape", secexposure.IsTrue},
	},
	"eta": {
		"Eta":       {0, "autoEscape", secexposure.IsFalse},
		"configure": {0, "autoEscape", secexposure.IsFalse},
	},
}

// ejs function -> index of its options argument; ejs reads the escape function from `escape` or `escapeFunction`.
var ejsOptionIndex = map[string]int{"render": 2, "compile": 1, "renderFile": 2}
var ejsEscapeOptions = []string{"escape", "escapeFunction"}

// express-handlebars passes `compilerOptions` on to Handlebars `compile`.
var expressHandlebarsFactories = map[string]bool{"default": true, "create": true, "engine": true, "ExpressHandlebars": true}
var escapeMethods = map[string]bool{
	"setDefaults": true, "configure": true, "Environment": true, "compile": true, "precompile": true, "Eta": true,
	"render": true, "renderFile": true, "create": true, "engine": true, "ExpressHandlebars": true, "Liquid": true,
}

// templateAutoescapeReport is `report`; contextualReason "" is undefined.
func templateAutoescapeReport(node *ast.Node, context *model.SecurityRuleContext, text, contextualReason, module string) {
	runtime := sharedmisc.ClassifyExecutionContextOf(context.Context, context.File, nil).Runtime
	reason := contextualReason
	if runtime == sharedmisc.RuntimeCLITooling || runtime == sharedmisc.RuntimeTestFixture {
		reason = toolingReason
	}
	var details *rule.Object
	if reason == "" && text == templateAutoescapeMessage && rendersWebViews(node, module) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.PageTemplatesUnescaped)
	}
	context.Report(node, templateAutoescapeRuleId, text, reason, details)
}

// rendersWebViews reports whether the file hands this template engine to a web server: `app.engine(ext, render)` or
// `app.set("view engine", name)` names the module, or setting is inside that call. Another engine may render the pages
// while this one makes plain text.
func rendersWebViews(setting *ast.Node, module string) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && len(tsx.Arguments(node)) == 2 {
			callee := unwrap(node.Expression())
			first, second := astkit.Argument(node, 0), astkit.Argument(node, 1)
			if ast.IsPropertyAccessExpression(callee) && ast.IsStringLiteralLike(first) {
				method := callee.Name().Text()
				if (method == "engine" || method == "set" && first.Text() == "view engine") &&
					(slices.Contains(strings.FieldsFunc(nodeText(second), splitsModuleNames), module) || second.Pos() <= setting.Pos() && setting.End() <= second.End()) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(ast.GetSourceFileOfNode(setting).AsNode())
}

func splitsModuleNames(character rune) bool {
	return character != '-' && !unicode.IsLetter(character) && !unicode.IsDigit(character)
}

// `(text) => text` or `function (text) { return text; }`.
func isIdentityFunction(node *ast.Node) bool {
	if node == nil || !(ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)) {
		return false
	}
	parameters := tsx.Parameters(node)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	name := parameters[0].Name().Text()
	body := node.Body()
	var returned *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			returned = statements[0].Expression()
		}
	} else {
		returned = body
	}
	value := unwrap(returned)
	return value != nil && ast.IsIdentifier(value) && value.Text() == name
}

func checkEjs(call *ast.Node, name string, context *model.SecurityRuleContext) {
	index, known := ejsOptionIndex[name]
	if !known {
		return
	}
	options := secexposure.ObjectLiteralOf(astkit.Argument(call, index), context.Checker)
	for _, optionName := range ejsEscapeOptions {
		if options == nil {
			continue
		}
		option := secexposure.LiteralsFindProperty(options, optionName)
		if option != nil && isIdentityFunction(option.Value) {
			templateAutoescapeReport(option.Property, context, templateAutoescapeMessage, identityEscapeReason, "ejs")
		}
	}
}

// A spread may override `compilerOptions` or `noEscape`, so either object must be fully literal.
func checkExpressHandlebars(call *ast.Node, name string, context *model.SecurityRuleContext) {
	if !expressHandlebarsFactories[name] {
		return
	}
	options := secexposure.ObjectLiteralOf(astkit.Argument(call, 0), context.Checker)
	if options == nil || !secexposure.IsFullyLiteral(options) {
		return
	}
	compilerOptions := secexposure.LiteralsFindProperty(options, "compilerOptions")
	if compilerOptions == nil {
		return
	}
	compiler := secexposure.ObjectLiteralOf(compilerOptions.Value, context.Checker)
	if compiler == nil || !secexposure.IsFullyLiteral(compiler) {
		return
	}
	option := secexposure.LiteralsFindProperty(compiler, "noEscape")
	if option != nil && secexposure.IsTrue(option.Value) {
		templateAutoescapeReport(option.Property, context, templateAutoescapeMessage, "", "express-handlebars")
	}
}

// liquidjs escapes nothing unless `outputEscape` is set to an escaper; an identity callback escapes nothing either.
// Options that are not a fully literal object may set it elsewhere, so they stay quiet.
func checkLiquid(call *ast.Node, name string, context *model.SecurityRuleContext) {
	if name != "Liquid" || !ast.IsNewExpression(call) {
		return
	}
	argument := astkit.Argument(call, 0)
	var options *ast.Node
	if argument != nil {
		options = secexposure.ObjectLiteralOf(argument, context.Checker)
		if options == nil || !secexposure.IsFullyLiteral(options) {
			return
		}
		outputEscape := secexposure.LiteralsFindProperty(options, "outputEscape")
		if outputEscape != nil && !isIdentityFunction(outputEscape.Value) {
			return
		}
	}
	target := options
	if target == nil {
		target = call
	}
	templateAutoescapeReport(target, context, liquidMessage, liquidReason, "liquidjs")
}

func checkSetting(call *ast.Node, info *model.LibraryCall, name string, context *model.SecurityRuleContext) {
	if info.Module == nil {
		return
	}
	functions, known := escapeSettings[*info.Module]
	if !known {
		return
	}
	setting, known := functions[name]
	if !known || len(tsx.Arguments(call)) == 0 {
		return
	}
	// `nunjucks.configure(options)` or `nunjucks.configure(path, options)`: the options come last.
	index := setting.argumentIndex
	if index < 0 {
		index += len(tsx.Arguments(call))
	}
	options := secexposure.ObjectLiteralOf(astkit.Argument(call, index), context.Checker)
	if options == nil {
		return
	}
	option := secexposure.LiteralsFindProperty(options, setting.optionName)
	if option == nil || !setting.disables(option.Value) {
		return
	}
	reason := ""
	if *info.Module == "handlebars" && !htmlRenderingContext.Test(context.File.Text()) {
		reason = plainTextHandlebarsReason
	}
	templateAutoescapeReport(option.Property, context, templateAutoescapeMessage, reason, *info.Module)
}

func templateAutoescapeCheck(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	calleeName := ""
	hasCalleeName := ast.IsPropertyAccessExpression(callee)
	if hasCalleeName {
		calleeName = callee.Name().Text()
		if !escapeMethods[calleeName] {
			return
		}
	}
	// `new Liquid()` with no options is the one call checked without arguments.
	liquidConstructor := false
	if ast.IsNewExpression(call) {
		if hasCalleeName {
			liquidConstructor = calleeName == "Liquid"
		} else {
			liquidConstructor = ast.IsIdentifier(callee) && callee.Text() == "Liquid"
		}
	}
	if len(tsx.Arguments(call)) == 0 && !liquidConstructor {
		return
	}
	info := context.LibraryCall(call)
	if info == nil {
		return
	}
	name := info.Method
	if name == nil {
		name = info.Exported
	}
	if info.Module == nil || *info.Module == "" || name == nil || *name == "" {
		return
	}
	switch *info.Module {
	case "ejs":
		checkEjs(call, *name, context)
	case "express-handlebars":
		checkExpressHandlebars(call, *name, context)
	case "liquidjs":
		checkLiquid(call, *name, context)
	default:
		checkSetting(call, info, *name, context)
	}
}

// `Mustache.escape = (text) => text` turns escaping off for every Mustache render.
func templateAutoescapeCheckAssignment(node *ast.Node, context *model.SecurityRuleContext) {
	binary := node.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target := unwrap(binary.Left)
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "escape" {
		return
	}
	imported := securitybindings.ImportedFrom(unwrap(target.Expression()), context.Checker)
	if imported == nil || imported.Module != "mustache" {
		return
	}
	if isIdentityFunction(unwrap(binary.Right)) {
		templateAutoescapeReport(node, context, templateAutoescapeMessage, identityEscapeReason, "mustache")
	}
}
