package analysis

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var libraryVersion = regexp.MustCompile(`^/\*!\s*\*\s*([\w$]+) JavaScript Library v\d+\.\d+\.\d+\b`)
var importShim = regexp.MustCompile(`^this\.([\w$]+)ImportScript\s*=\s*function\(\)\s*\{\s*\};`)
var browserifyEntry = regexp.MustCompile(`\}\]\},\{\},\[\d+\]\)\s*\(\d+\)\s*\}\);$`)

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

// A concatenated distribution can contain local extensions. Only annotate
// statements belonging to its module loader or compiled runtime.
func contextualizeCompiledLibrary(source *ast.SourceFile, header string, findings []*rule.Finding) {
	wrapped := wrappedDistribution(source, header)
	modulePrefix := ""
	if shim := importShim.FindStringSubmatch(header); shim != nil &&
		strings.Count(header, "module.exports = factory();") >= 2 && strings.Count(header, "define.amd") >= 2 {
		modulePrefix = shim[1] + ".define("
	}
	closure := hasCompiledClosureRuntime(source, header)
	if (!wrapped && modulePrefix == "" && !closure) || !javaScriptName.Test(source.FileName()) {
		return
	}
	for _, finding := range findings {
		if finding.String("contextualReason") != "" || (finding.RuleID() != "high-branch-complexity" && finding.RuleID() != "deep-control-flow") {
			continue
		}
		if !wrapped && !compiledLibraryStatement(source, finding, modulePrefix, closure) {
			continue
		}
		finding.Set("contextualReason", "This code is part of a compiled library. Review its original source before editing the distribution.")
	}
}
