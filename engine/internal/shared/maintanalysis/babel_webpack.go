package maintanalysis

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A programmatic React preset on babel-loader can replace an automatic preset from .babelrc.
type webpackReactRules struct {
	tests    []func(string) bool
	jestTest func(string) bool
}

var jestTestPath = regexp.MustCompile(`(?:^|/)(?:__tests__/.*|(?:[^/]+\.)?(?:spec|test))\.[jt]sx?$`)

func (rules webpackReactRules) matches(file string) bool {
	if rules.jestTest != nil && jestTestPath.MatchString(file) && rules.jestTest(file) {
		return false
	}
	return !strings.Contains(file, "/node_modules/") && slices.ContainsFunc(rules.tests, func(test func(string) bool) bool {
		return test(file)
	})
}

func readWebpackReactRules(files vfs.FS, directory string, read func(string) (string, bool)) webpackReactRules {
	var result webpackReactRules
	for _, name := range []string{"webpack.config.js", "webpack.config.cjs", "webpack.config.mjs", "webpack.config.ts"} {
		text, ok := read(name)
		if !ok || !strings.Contains(text, "babel-loader") {
			continue
		}
		dependencies := map[string]bool{}
		WalkNodes(babelConfig(name, text).node, func(node *ast.Node) {
			if ast.IsVariableDeclaration(node) && ast.IsVarConst(node) && ast.IsIdentifier(node.Name()) &&
				ast.IsSourceFile(node.Parent.Parent.Parent) && isDependencyPath(node.Initializer()) {
				dependencies[node.Name().Text()] = true
			}
			if !ast.IsPropertyAssignment(node) || writtenName(node) != "module" {
				return
			}
			rules := propertyValue(node.AsPropertyAssignment().Initializer, "rules")
			if rules == nil || !ast.IsArrayLiteralExpression(rules) {
				return
			}
			for _, rule := range rules.AsArrayLiteralExpression().Elements.Nodes {
				if test := webpackRuleTest(rule, dependencies); test != nil && classicLoader(files, directory, rule) {
					result.tests = append(result.tests, test)
				}
			}
		})
	}
	if len(result.tests) != 0 {
		result.jestTest = babelJestTransform(read)
	}
	return result
}

// Jest transforms its own test files outside Webpack. Only use its default discovery paths when the project
// actually runs babel-jest and has not replaced the paths or the transformer.
func babelJestTransform(read func(string) (string, bool)) func(string) bool {
	text, _ := read("package.json")
	manifest := objectOfJSON(text)
	config := propertyValue(manifest, "jest")
	for _, name := range []string{"jest.config.js", "jest.config.cjs", "jest.config.mjs", "jest.config.ts", "jest.config.cts", "jest.config.json"} {
		content, ok := read(name)
		if !ok {
			continue
		}
		if config != nil {
			return nil
		}
		config = jestConfigObject(name, content)
		if config == nil {
			return nil
		}
	}
	if config != nil && !usesDefaultTestPaths(config) {
		return nil
	}
	pattern := jestTransformPattern(manifest, propertyValue(config, "transform"))
	if pattern == nil {
		return nil
	}
	extensions := propertyValue(config, "moduleFileExtensions")
	if extensions == nil {
		return pattern
	}
	if !ast.IsArrayLiteralExpression(extensions) {
		return nil
	}
	return func(file string) bool {
		return pattern(file) && slices.ContainsFunc(extensions.AsArrayLiteralExpression().Elements.Nodes, func(ext *ast.Node) bool {
			return ast.IsStringLiteralLike(ext) && strings.HasSuffix(file, "."+ext.Text())
		})
	}
}

func jestTransformPattern(manifest, transform *ast.Node) func(string) bool {
	if transform == nil {
		if declaredRange(manifest, "babel-jest") != "" && declaredRange(manifest, "jest") != "" {
			return jestTestPath.MatchString
		}
		return nil
	}
	if !ast.IsObjectLiteralExpression(transform) || len(transform.AsObjectLiteralExpression().Properties.Nodes) != 1 {
		return nil
	}
	entry := transform.AsObjectLiteralExpression().Properties.Nodes[0]
	if !ast.IsPropertyAssignment(entry) || !ast.IsStringLiteralLike(entry.Name()) || !ast.IsStringLiteralLike(entry.Initializer()) || entry.Initializer().Text() != "babel-jest" {
		return nil
	}
	return transformTest(writtenName(entry), "")
}

func transformTest(pattern, flags string) func(string) bool {
	// Stateful tests depend on previous files. Unicode sets are unsupported by jsre.
	if strings.ContainsAny(flags, "gyv") {
		return nil
	}
	compiled, err := jsre.Compile(pattern, flags)
	if err != nil {
		return nil
	}
	return compiled.Test
}

func jestConfigObject(name, content string) *ast.Node {
	config := babelConfig(name, content)
	if !config.script {
		return config.node
	}
	statements := config.node.AsSourceFile().Statements.Nodes
	if len(statements) != 1 {
		return nil
	}
	statement := statements[0]
	if ast.IsExportAssignment(statement) {
		return statement.Expression()
	}
	if ast.IsExpressionStatement(statement) && ast.IsBinaryExpression(statement.Expression()) {
		binary := statement.Expression().AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsModuleExportsAccessExpression(binary.Left) {
			return binary.Right
		}
	}
	return nil
}

func usesDefaultTestPaths(config *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(config) {
		return false
	}
	for _, property := range config.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		switch writtenName(property) {
		case "", "testMatch", "testRegex", "testPathIgnorePatterns", "projects", "roots", "rootDir", "preset":
			return false
		case "transformIgnorePatterns":
			ignored := property.Initializer()
			if !ast.IsArrayLiteralExpression(ignored) || slices.ContainsFunc(ignored.AsArrayLiteralExpression().Elements.Nodes, func(pattern *ast.Node) bool {
				return !ast.IsStringLiteralLike(pattern) || !strings.HasPrefix(pattern.Text(), "node_modules/")
			}) {
				return false
			}
		}
	}
	return true
}

func classicLoader(files vfs.FS, directory string, rule *ast.Node) bool {
	loader := propertyValue(rule, "use")
	if loader == nil {
		loader = rule
	}
	if ast.IsArrayLiteralExpression(loader) {
		return slices.ContainsFunc(loader.AsArrayLiteralExpression().Elements.Nodes, func(item *ast.Node) bool {
			return classicLoader(files, directory, item)
		})
	}
	name := propertyValue(loader, "loader")
	if name == nil || !ast.IsStringLiteralLike(name) || name.Text() != "babel-loader" {
		return false
	}
	presets := propertyValue(propertyValue(loader, "options"), "presets")
	if presets == nil || !listsPresets(presets) {
		return false
	}
	var settings babelSettings
	settings.read(files, directory, parsedBabelConfig{node: presets})
	return settings.runtime == babelClassic && settings.element == "" && settings.fragment == ""
}

// Accept only file tests whose other conditions cannot restrict project sources.
func webpackRuleTest(rule *ast.Node, dependencies map[string]bool) func(string) bool {
	test := propertyValue(rule, "test")
	if test == nil || !ast.IsRegularExpressionLiteral(test) {
		return nil
	}
	for _, property := range rule.AsObjectLiteralExpression().Properties.Nodes {
		switch writtenName(property) {
		case "test", "loader", "use", "options":
		case "exclude":
			if !onlyDependencies(propertyValue(rule, "exclude"), dependencies) {
				return nil
			}
		default:
			return nil
		}
	}
	literal := test.Text()
	end := strings.LastIndexByte(literal, '/')
	if end <= 0 || literal[0] != '/' {
		return nil
	}
	return transformTest(literal[1:end], literal[end+1:])
}

func onlyDependencies(value *ast.Node, dependencies map[string]bool) bool {
	if value == nil {
		return false
	}
	if ast.IsArrayLiteralExpression(value) {
		items := value.AsArrayLiteralExpression().Elements.Nodes
		return len(items) == 1 && onlyDependencies(items[0], dependencies)
	}
	if ast.IsIdentifier(value) {
		return dependencies[value.Text()]
	}
	return ast.IsRegularExpressionLiteral(value) && value.Text() == "/node_modules/" || isDependencyPath(value)
}

func isDependencyPath(value *ast.Node) bool {
	if value == nil || !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) {
		return false
	}
	receiver := value.Expression().Expression()
	if !ast.IsIdentifier(receiver) || receiver.Text() != "path" {
		return false
	}
	method := value.Expression().Name().Text()
	args := value.AsCallExpression().Arguments.Nodes
	return (method == "resolve" || method == "join") && len(args) == 2 && ast.IsIdentifier(args[0]) &&
		args[0].Text() == "__dirname" && ast.IsStringLiteralLike(args[1]) && args[1].Text() == "node_modules"
}
