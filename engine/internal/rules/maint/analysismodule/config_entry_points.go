package analysismodule

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Tool configs that name source files by path: test runners, bundlers and Playwright/Cypress.
var (
	configFile     = jsre.MustCompile(`(?:^|\/)(?:(?:(?:electron\.vite|tsdown|(?:vite|vitest|jest|playwright|cypress|rollup|webpack|tsup|karma|ava)[\w.-]*)\.config|webpack\.config\.[\w-]+)\.[cm]?[jt]s|\.mocharc\.[cm]?js)$`, "")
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
	if (method == "resolve" || method == "join") && ast.IsIdentifier(receiver) && receiver.Text() == "path" {
		return anchoredFilePath(arguments)
	}
	return "", false
}

func anchoredFilePath(arguments []*ast.Node) (string, bool) {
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
	if len(arguments) >= 2 && anchoredAtDir {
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

func stringsOf(expression *ast.Node, resolveCall func(*ast.Node) (string, bool)) []string {
	if ast.IsStringLiteralLike(expression) {
		return []string{expression.Text()}
	}
	if ast.IsCallExpression(expression) {
		if resolved, found := resolveCall(expression); found {
			return []string{resolved}
		}
		return []string{}
	}
	if ast.IsArrayLiteralExpression(expression) {
		values := []string{}
		for _, element := range expression.Elements() {
			values = append(values, stringsOf(element, resolveCall)...)
		}
		return values
	}
	if ast.IsObjectLiteralExpression(expression) {
		values := []string{}
		for _, property := range expression.Properties() {
			if ast.IsPropertyAssignment(property) {
				values = append(values, stringsOf(outerExpression(property.Initializer()), resolveCall)...)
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
	roots := []*ast.Node{sourceFile.AsNode()}
	if strings.HasPrefix(path.Base(sourceFile.FileName()), "vite.config.") {
		if exported := defaultConfigValue(sourceFile); exported != nil {
			if configs := entryImports(sourceFile).configRoots(exported); len(configs) > 0 {
				roots = configs
			}
		}
	}
	var paths []string
	for _, root := range roots {
		maintanalysis.WalkNodes(root, func(node *ast.Node) {
			if !ast.IsPropertyAssignment(node) || !(ast.IsIdentifier(node.Name()) || ast.IsStringLiteral(node.Name())) {
				return
			}
			if !isFileOption(node.Name().Text()) {
				return
			}
			if !ast.IsSourceFile(root) && !stableConfigPath(node, root) {
				return
			}
			paths = append(paths, stringsOf(outerExpression(node.Initializer()), callFilePath)...)
		})
	}
	return paths
}

func stableConfigPath(node, root *ast.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if ast.IsFunctionLike(current) {
			return false
		}
		if ast.IsObjectLiteralExpression(current) && configFields(current) == nil {
			return false
		}
		if current == root {
			return true
		}
	}
	return false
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
