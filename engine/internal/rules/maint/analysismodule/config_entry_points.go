// Port of lib/maintainability/entry-points/config-entry-points.ts.
package analysismodule

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Tool configs that name source files by path: test runners, bundlers and Playwright/Cypress.
var (
	configFile     = jsre.MustCompile(`(?:^|\/)(?:(?:vite|vitest|jest|playwright|cypress|rollup|webpack|tsup|karma|ava)[\w.-]*\.config\.[cm]?[jt]s|\.mocharc\.[cm]?js)$`, "")
	jsonConfigFile = jsre.MustCompile(`(?:^|\/)(?:\.mocharc\.json|jest\.config\.json)$`, "")
)

// Only options that load a file or run a set of files; `exclude` or `include` lists say nothing
// about use. The order is the TS Set's insertion order.
var fileOptionNames = []string{
	"globalSetup", "globalTeardown", "setupFiles", "setupFilesAfterEnv", "setupFilesAfterEach", "spec", "file",
	"require", "input", "entry", "testDir",
}

func isFileOption(name string) bool {
	for _, option := range fileOptionNames {
		if option == name {
			return true
		}
	}
	return false
}

// callFilePath returns ok=false for undefined.
func callFilePath(call *ast.Node) (string, bool) {
	callee := outerExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return "", false
	}
	receiver := outerExpression(callee.Expression())
	method := callee.Name().Text()
	arguments := tsx.Arguments(call)
	if method == "resolve" && ast.IsIdentifier(receiver) && receiver.Text() == "require" && len(arguments) == 1 {
		first := outerExpression(arguments[0])
		if ast.IsStringLiteralLike(first) {
			return first.Text(), true
		}
		return "", false
	}
	var baseArg *ast.Node
	if len(arguments) > 0 {
		baseArg = outerExpression(arguments[0])
	}
	anchoredAtDir := baseArg != nil &&
		((ast.IsIdentifier(baseArg) && baseArg.Text() == "__dirname") ||
			(ast.IsPropertyAccessExpression(baseArg) &&
				baseArg.Name().Text() == "dirname" &&
				ast.IsMetaProperty(baseArg.Expression()) &&
				baseArg.Expression().AsMetaProperty().KeywordToken == ast.KindImportKeyword))
	if (method == "resolve" || method == "join") &&
		ast.IsIdentifier(receiver) &&
		receiver.Text() == "path" &&
		len(arguments) >= 2 &&
		anchoredAtDir {
		segments := []string{}
		for _, argument := range arguments[1:] {
			part := outerExpression(argument)
			if !ast.IsStringLiteralLike(part) {
				return "", false
			}
			segments = append(segments, part.Text())
		}
		return strings.Join(segments, "/"), true
	}
	return "", false
}

func stringsOf(expression *ast.Node) []string {
	if ast.IsStringLiteralLike(expression) {
		return []string{expression.Text()}
	}
	if ast.IsCallExpression(expression) {
		if resolved, found := callFilePath(expression); found {
			return []string{resolved}
		}
		return []string{}
	}
	if ast.IsArrayLiteralExpression(expression) {
		values := []string{}
		for _, element := range expression.Elements() {
			values = append(values, stringsOf(element)...)
		}
		return values
	}
	if ast.IsObjectLiteralExpression(expression) {
		values := []string{}
		for _, property := range expression.Properties() {
			if ast.IsPropertyAssignment(property) {
				values = append(values, stringsOf(outerExpression(property.Initializer()))...)
			}
		}
		return values
	}
	return []string{}
}

func stringsOfJson(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []any:
		values := []string{}
		for _, item := range typed {
			values = append(values, stringsOfJson(item)...)
		}
		return values
	}
	return []string{}
}

// configFilePaths: paths from file options in a config script, relative to the config's folder.
func configFilePaths(sourceFile *ast.SourceFile) []string {
	paths := []string{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsPropertyAssignment(node) || !(ast.IsIdentifier(node.Name()) || ast.IsStringLiteral(node.Name())) {
			return
		}
		if isFileOption(node.Name().Text()) {
			paths = append(paths, stringsOf(outerExpression(node.Initializer()))...)
		}
	})
	return paths
}

func jsonConfigFilePaths(config jsonObject) []string {
	paths := []string{}
	for _, option := range fileOptionNames {
		value, _ := config.Get(option)
		paths = append(paths, stringsOfJson(value)...)
	}
	return paths
}

// outerExpression is `ts.skipOuterExpressions(node)` over a node as TypeScript's tree holds it.
func outerExpression(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}
