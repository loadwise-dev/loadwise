package analysis

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var libraryVersion = regexp.MustCompile(`^/\*!\s*\*\s*([\w$]+) JavaScript Library v\d+\.\d+\.\d+\b`)
var importShim = regexp.MustCompile(`^this\.([\w$]+)ImportScript\s*=\s*function\(\)\s*\{\s*\};`)
var browserifyEntry = regexp.MustCompile(`\}\]\},\{\},\[\d+\]\)\s*\(\d+\)\s*\}\);$`)
var editorRelease = regexp.MustCompile(`^/\*\*\s*\* TinyMCE version \d+\.\d+\.\d+ \(\d{4}-\d{2}-\d{2}\)\s*\*/\s*\(function \(\) \{\s*'use strict';`)
var pluginManager = regexp.MustCompile(`var ([\w$]+) = tinymce\.util\.Tools\.resolve\('tinymce\.PluginManager'\);`)

// Check both ends of a single IIFE. A copied version banner or a local script
// concatenated with a release is insufficient to classify the whole module.
func browserRelease(source *ast.SourceFile, header string) bool {
	if (!strings.HasPrefix(header, "(() => {") && !strings.HasPrefix(header, "/**")) || !singleScriptExpression(source) {
		return false
	}
	statements := source.Statements.Nodes
	call := statements[len(statements)-1].Expression()
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 0 {
		return false
	}
	text := source.Text()
	tail := strings.TrimSpace(text[max(0, len(text)-generatedHeaderLength):])
	factory := ast.SkipParentheses(call.Expression())
	if ast.IsArrowFunction(factory) && strings.HasPrefix(header, "(() => {") {
		return strings.Contains(header, "var __defProp = Object.defineProperty;") &&
			strings.Contains(header, "var __spreadProps = ") && strings.Contains(header, "// bazel-out/") &&
			strings.Contains(header, "/bin/packages/service-worker/worker/src/") &&
			strings.Contains(tail, "/bin/packages/service-worker/worker/main.mjs") &&
			strings.Contains(tail, "new Driver(scope, adapter, new CacheDatabase(adapter));") &&
			strings.Contains(tail, "@license") && strings.Contains(tail, "https://angular.io/license")
	}
	if !ast.IsFunctionExpression(factory) || !strings.HasPrefix(header, "/**") || !editorRelease.MatchString(header) {
		return false
	}
	if manager := pluginManager.FindStringSubmatch(header); manager != nil {
		return strings.Contains(tail, manager[1]+".add('") && strings.Contains(tail, "Plugin();") && strings.HasSuffix(tail, "})();")
	}
	return strings.Contains(tail, "window.tinyMCE = tinymce;") && strings.Contains(tail, "module.exports = tinymce;") &&
		strings.Contains(tail, "exportToWindowGlobal(") && strings.Contains(tail, "exportToModuleLoaders(") && strings.HasSuffix(tail, "})();")
}

// A modified Ace worker may contain local logic. Only the file size belongs
// to the assembled worker, and only when every module uses the Ace loader.
func assembledAceWorker(source *ast.SourceFile, header string) bool {
	statements := source.Statements.Nodes
	const firstModule = 2
	if len(statements) <= firstModule || !strings.HasPrefix(header, "/") || !strings.Contains(header, "node_modules/ace-builds/") ||
		!strings.Contains(leadingComments(header), `modified version of "node_modules/ace-builds/`) ||
		!strings.Contains(header, "window.ace = window;") ||
		tsx.Text(source, statements[0]) != `"no use strict";` ||
		!ast.IsExpressionStatement(statements[1]) || ast.IsCommaExpression(statements[1].Expression()) ||
		!strings.HasPrefix(tsx.Text(source, statements[1]), "!(function(window)") {
		return false
	}
	mirror, worker := false, false
	for _, statement := range statements[firstModule:] {
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
			return false
		}
		call := statement.Expression()
		args := tsx.Arguments(call)
		if tsx.Text(source, call.Expression()) != "ace.define" || len(args) != 3 ||
			!ast.IsStringLiteral(args[0]) || !strings.HasPrefix(args[0].Text(), "ace/") ||
			!ast.IsArrayLiteralExpression(args[1]) || !ast.IsFunctionExpression(args[2]) {
			return false
		}
		name := args[0].Text()
		mirror = mirror || name == "ace/worker/mirror"
		worker = worker || strings.HasPrefix(name, "ace/mode/") && strings.HasSuffix(name, "_worker")
	}
	return mirror && worker
}

var esbuildHelper = regexp.MustCompile(`^var __(?:create|defProp|getOwnPropDesc|getOwnPropNames|getProtoOf|hasOwnProp) = Object\.[\w.]+;$|^var __(?:defNormalProp|commonJS|copyProps|toESM|publicField) = \([\w, ]+\) => `)

// The source following esbuild's own helpers can be handwritten. Bound the
// exception to helper declarations before the first bundled dependency.
func esbuildHelperBoundary(header string) int {
	if !strings.HasPrefix(header, "var __create = Object.create;") {
		return 0
	}
	prelude, rest, found := strings.Cut(header, "// node_modules/")
	if !found || !strings.Contains(rest, " = __commonJS({") ||
		!strings.Contains(prelude, "var __getOwnPropNames = Object.getOwnPropertyNames;") ||
		!strings.Contains(prelude, "var __commonJS = (cb, mod) => function __require()") ||
		!strings.Contains(prelude, "var __toESM = (mod, isNodeMode, target) =>") {
		return 0
	}
	return len(prelude)
}

// Browserify's standalone loader can rename require to _dereq_. A release
// banner alone is insufficient for a handwritten UMD module.
func wrappedDistribution(source *ast.SourceFile, header string) bool {
	// One statement can still join a distribution and a local extension.
	statements := source.Statements.Nodes
	if !singleScriptExpression(source) || ast.IsCommaExpression(ast.SkipParentheses(statements[len(statements)-1].Expression())) {
		return false
	}
	body := header
	text := source.Text()
	tail := strings.TrimSpace(text[max(0, len(text)-generatedHeaderLength):])
	if strings.HasPrefix(header, "/*") {
		banner, rest, closed := strings.Cut(header, "*/")
		if !closed {
			return false
		}
		body = strings.TrimSpace(rest)
		if name := libraryVersion.FindStringSubmatch(banner); name != nil &&
			strings.Contains(banner, "Copyright") && strings.Contains(banner, "license") &&
			strings.HasPrefix(body, "(function( global, factory )") && strings.Contains(body, "module.exports = global.document") {
			end, wrapped := strings.CutSuffix(tail, "}));")
			return wrapped && strings.Contains(tail, "define.amd") && strings.Contains(tail, "window."+name[1]+" = window.$ = "+name[1]+";") &&
				strings.HasSuffix(strings.TrimSpace(end), "return "+name[1]+";")
		}
	}
	return strings.HasPrefix(body, "!function(") && strings.Contains(body, "module.exports=") &&
		strings.Contains(body, "define.amd") && strings.Contains(body, "[0].call(") &&
		strings.Contains(body, "({1:[function(_dereq_,module,exports){") && browserifyEntry.MatchString(tail)
}

func hasCompiledClosureRuntime(source *ast.SourceFile, header string) bool {
	const runtime = "var COMPILED=!0,goog=goog||{};goog.global=this;goog.isDef=function("
	start := strings.Index(header, runtime)
	if start < 0 || !strings.Contains(header, "goog.exportPath_=function(") {
		return false
	}
	for _, statement := range source.Statements.Nodes {
		if statement.End() > start {
			return ast.IsVariableStatement(statement) && tsx.Start(source, statement) == start
		}
	}
	return false
}

func compiledLibraryStatement(source *ast.SourceFile, finding *rule.Finding, modulePrefix string, closure bool) bool {
	statement, _ := containingStatement(source, finding)
	if statement == nil || !ast.IsExpressionStatement(statement) || ast.IsCommaExpression(ast.SkipParentheses(statement.Expression())) {
		return false
	}
	body := tsx.Text(source, statement)
	if modulePrefix != "" && strings.HasPrefix(body, modulePrefix) {
		return strings.Contains(body, ", function() {")
	}
	if !closure {
		return false
	}
	if strings.HasPrefix(body, "goog.") {
		return strings.Contains(body, "=function(") && strings.Contains(body, "goog.global.")
	}
	return strings.HasPrefix(body, "cljs.core.") && strings.Contains(body, ".cljs$core$IFn$_invoke$arity$")
}

func jsweetOutput(source *ast.SourceFile, header string) bool {
	statements := source.Statements.Nodes
	if !strings.Contains(header, "/* Generated from Java with JSweet ") || len(statements) < 2 || len(source.Diagnostics()) != 0 ||
		!strings.HasPrefix(tsx.Text(source, statements[0]), "var __extends = (this && this.__extends)") {
		return false
	}
	banner := source.Text()[statements[0].End():tsx.Start(source, statements[1])]
	return strings.HasPrefix(strings.TrimSpace(banner), "/* Generated from Java with JSweet ")
}

func jsweetMetadata(source *ast.SourceFile, declaration *ast.Node, name string) bool {
	for _, statement := range tsx.Statements(declaration.Parent) {
		if statement.Pos() > declaration.End()+generatedHeaderLength {
			break
		}
		if statement.Pos() >= declaration.End() && ast.IsExpressionStatement(statement) {
			text := tsx.Text(source, statement)
			if strings.HasPrefix(text, name+`["__class"] = "`) && strings.HasSuffix(text, "."+name+`";`) {
				return true
			}
		}
	}
	return false
}

// JSweet can share a namespace with local code. Match a generated constructor
// and its corresponding Java class metadata rather than the whole namespace.
func inJSweetClass(source *ast.SourceFile, finding *rule.Finding) bool {
	_, pos := containingStatementIndex(source, finding)
	for node := astnav.GetTokenAtPosition(source, pos); node != nil; node = node.Parent {
		if !ast.IsVariableStatement(node) || !ast.IsBlock(node.Parent) {
			continue
		}
		text := tsx.Text(source, node)
		name, body, ok := strings.Cut(text, " = (function (_super) {")
		name = strings.TrimPrefix(name, "var ")
		if ok && strings.HasPrefix(strings.TrimSpace(body), "__extends("+name+", _super);") {
			return jsweetMetadata(source, node, name)
		}
	}
	return false
}

// A concatenated distribution can contain local extensions. Only annotate
// statements belonging to its module loader or compiled runtime.
func contextualizeCompiledLibrary(source *ast.SourceFile, header string, findings []*rule.Finding) {
	if !javaScriptName.Test(source.FileName()) {
		return
	}
	release := browserRelease(source, header)
	helpers := esbuildHelperBoundary(header)
	worker := assembledAceWorker(source, header)
	wrapped := wrappedDistribution(source, header)
	modulePrefix := ""
	if shim := importShim.FindStringSubmatch(header); shim != nil &&
		strings.Count(header, "module.exports = factory();") >= 2 && strings.Count(header, "define.amd") >= 2 {
		modulePrefix = shim[1] + ".define("
	}
	closure := hasCompiledClosureRuntime(source, header)
	jsweet := jsweetOutput(source, header)
	if !wrapped && modulePrefix == "" && !closure && !release && helpers == 0 && !worker && !jsweet {
		return
	}
	for _, finding := range findings {
		if finding.String("contextualReason") != "" {
			continue
		}
		switch finding.RuleID() {
		case "large-module":
			if !worker {
				continue
			}
		case "long-parameter-list":
			if !release {
				continue
			}
		case "var-declaration":
			if helpers == 0 {
				continue
			}
			statement, pos := containingStatement(source, finding)
			if statement == nil || statement.End() > helpers || !ast.IsVariableStatement(statement) ||
				tsx.Start(source, statement) != pos || !esbuildHelper.MatchString(tsx.Text(source, statement)) {
				continue
			}
		case "high-branch-complexity", "deep-control-flow":
			if !release && !wrapped && !(jsweet && inJSweetClass(source, finding)) && !compiledLibraryStatement(source, finding, modulePrefix, closure) {
				continue
			}
		default:
			continue
		}
		finding.Set("contextualReason", "This code is part of a compiled library. Review its original source before editing the distribution.")
	}
}
