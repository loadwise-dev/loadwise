package maintanalysis

// Under Babel's classic JSX runtime, `<div />` compiles to `React.createElement`, so the React import is used even
// when tsconfig says "react-jsx": TypeScript then only checks types and Babel writes the output.

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type babelRuntime int

const (
	// The config says nothing about JSX, so the next one up decides.
	babelSilent babelRuntime = iota
	babelAutomatic
	// Classic, or a config that cannot be read with certainty: removing the React import could break the build.
	babelClassic
)

// Babel 8 made the automatic runtime the default.
const firstAutomaticPresetMajor = 8

var projectWideBabelConfigs = []string{
	"babel.config.js", "babel.config.cjs", "babel.config.mjs", "babel.config.json", "babel.config.ts", "babel.config.cts",
}

// Babel reads these, and package.json's "babel" key, only for files of their own package.
var packageBabelConfigs = []string{".babelrc", ".babelrc.json", ".babelrc.js", ".babelrc.cjs", ".babelrc.mjs", ".babelrc.cts"}

var (
	reactPresetNames = []string{"@babel/preset-react", "@babel/react", "babel-preset-react"}
	reactPluginNames = []string{"@babel/plugin-transform-react-jsx", "@babel/transform-react-jsx", "transform-react-jsx"}
	// Tools that compile JSX themselves, and what shows that Babel still runs beside them.
	otherBuilderConfigs = []string{
		"vite.config.js", "vite.config.cjs", "vite.config.mjs", "vite.config.ts", "vite.config.cts", "vite.config.mts",
		"tsup.config.js", "tsup.config.cjs", "tsup.config.mjs", "tsup.config.ts",
	}
	babelInOtherBuilder = []string{"babelrc", "configFile", "plugin-babel"}
	babelRunners        = []string{"jest", "babel-jest", "babel-loader", "@rollup/plugin-babel", "@babel/cli"}
	dependencyGroups    = []string{"dependencies", "devDependencies", "peerDependencies"}
)

// BabelJsx resolves JSX settings and reads each directory once per scan. It is safe for concurrent use.
type BabelJsx struct {
	directories rule.Memo[string, babelDirectory]
}

type babelSettings struct {
	runtime           babelRuntime
	element, fragment string
}

type babelDirectory struct {
	projectWide, packageOnly babelSettings
	webpackClassic           webpackReactRules
	hasPackage               bool
	// Taro 1 and 2 compile JSX to calls on the Taro import in their own package.
	taro           bool
	hasOtherTool   bool
	runsBabel      bool
	repositoryRoot bool
}

// OptionsFor uses the effective Babel runtime for bindings, without changing the shared compiler options.
func (babel *BabelJsx) OptionsFor(fileSystem vfs.FS, source *ast.SourceFile, options *core.CompilerOptions) *core.CompilerOptions {
	if !strings.Contains(source.Text(), "</") && !strings.Contains(source.Text(), "/>") {
		return options
	}
	settings := babel.settingsFor(fileSystem, source.FileName())
	switch settings.runtime {
	case babelAutomatic:
		if options.Jsx == core.JsxEmitNone {
			automatic := options.Clone()
			automatic.Jsx = core.JsxEmitReactJSX
			return automatic
		}
	case babelClassic:
		if settings.element != "" || settings.fragment != "" {
			configured := options.Clone()
			configured.Jsx, configured.JsxFactory = core.JsxEmitReact, settings.element
			if settings.fragment != "" {
				configured.JsxFragmentFactory = settings.fragment
			}
			return configured
		}
		automatic := options.Jsx == core.JsxEmitReactJSX || options.Jsx == core.JsxEmitReactJSXDev
		if automatic && strings.Contains(source.Text(), "React") {
			classic := options.Clone()
			classic.Jsx = core.JsxEmitReact
			return classic
		}
	}
	return options
}

// A package's own Babel config takes precedence, and none of its package-only settings apply to a nested package.
func (found babelDirectory) settings(insidePackage bool) babelSettings {
	if !insidePackage {
		return found.projectWide
	}
	settings := found.projectWide
	if found.packageOnly.runtime != babelSilent {
		settings = found.packageOnly
	}
	if found.taro && settings.runtime != babelAutomatic && settings.element == "" && settings.fragment == "" {
		return babelSettings{runtime: babelClassic, element: "Taro"}
	}
	return settings
}

func (babel *BabelJsx) settingsFor(fileSystem vfs.FS, fileName string) babelSettings {
	insidePackage := true
	builtElsewhere, runsBabel := false, false
	for directory := tspath.GetDirectoryPath(tspath.NormalizePath(fileName)); ; {
		found := babel.directories.Get(directory, func() babelDirectory { return readBabelDirectory(fileSystem, directory) })
		builtElsewhere = builtElsewhere || (insidePackage && found.hasOtherTool)
		runsBabel = runsBabel || found.runsBabel
		settings := found.settings(insidePackage)
		if settings.runtime != babelSilent {
			if builtElsewhere && !runsBabel {
				return babelSettings{}
			}
			if insidePackage && settings.runtime == babelAutomatic && found.webpackClassic.matches(fileName) {
				return babelSettings{runtime: babelClassic}
			}
			return settings
		}
		insidePackage = insidePackage && !found.hasPackage
		parent := tspath.GetDirectoryPath(directory)
		if found.repositoryRoot || parent == directory {
			return babelSettings{}
		}
		directory = parent
	}
}

func readBabelDirectory(fileSystem vfs.FS, directory string) babelDirectory {
	at := func(name string) string { return tspath.CombinePaths(directory, name) }
	// Nearly every folder has none of these files. The existence check answers from one listing of the folder, where
	// each failed open costs as much as a read.
	read := func(name string) (string, bool) {
		if !fileSystem.FileExists(at(name)) {
			return "", false
		}
		return fileSystem.ReadFile(at(name))
	}
	found := babelDirectory{repositoryRoot: fileSystem.DirectoryExists(at(".git")) || fileSystem.FileExists(at(".git"))}
	for _, name := range projectWideBabelConfigs {
		if text, ok := read(name); ok {
			found.projectWide.read(fileSystem, directory, babelConfig(name, text))
		}
	}
	for _, name := range packageBabelConfigs {
		if text, ok := read(name); ok {
			found.packageOnly.read(fileSystem, directory, babelConfig(name, text))
		}
	}
	if text, ok := read("package.json"); ok {
		found.hasPackage = true
		manifest := objectOfJSON(text)
		if babel := propertyValue(manifest, "babel"); babel != nil {
			found.packageOnly.read(fileSystem, directory, parsedBabelConfig{node: babel})
		}
		taro := majorOf(declaredRange(manifest, "@tarojs/taro"))
		found.taro = taro == 1 || taro == 2
		found.runsBabel = slices.ContainsFunc(babelRunners, func(name string) bool { return declaredRange(manifest, name) != "" })
	}
	for _, name := range otherBuilderConfigs {
		text, ok := read(name)
		if ok && !slices.ContainsFunc(babelInOtherBuilder, func(marker string) bool { return strings.Contains(text, marker) }) {
			found.hasOtherTool = true
		}
	}
	if found.projectWide.runtime == babelAutomatic || found.packageOnly.runtime == babelAutomatic {
		found.webpackClassic = readWebpackReactRules(fileSystem, directory, read)
	}
	return found
}

func parseScript(fileName string, text string, kind core.ScriptKind) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, kind)
}

// objectOfJSON reads JSON, with the comments and trailing commas Babel allows, as a JavaScript expression.
func objectOfJSON(text string) *ast.Node {
	source := parseScript("/config.js", "("+strings.TrimPrefix(text, "\uFEFF")+"\n)", core.ScriptKindJS)
	statements := source.Statements.Nodes
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) {
		return nil
	}
	return ast.SkipParentheses(statements[0].Expression())
}

type parsedBabelConfig struct {
	node   *ast.Node
	script bool
}

func babelConfig(name string, text string) parsedBabelConfig {
	if name == ".babelrc" || strings.HasSuffix(name, ".json") {
		return parsedBabelConfig{node: objectOfJSON(text)}
	}
	return parsedBabelConfig{node: parseScript("/"+name, text, core.GetScriptKindFromFileName(name)).AsNode(), script: true}
}

// A `pragma` under `env` or `overrides` applies to part of the files only.
func isPartialSetting(node *ast.Node) bool {
	return ast.FindAncestor(node.Parent, func(ancestor *ast.Node) bool {
		return ast.IsPropertyAssignment(ancestor) && (writtenName(ancestor) == "env" || writtenName(ancestor) == "overrides")
	}) != nil
}

type configFacts struct {
	automatic, classic, uncertain, listsSettings bool
	element, fragment                            string
	presetOwner                                  string
}

// A conditional classic runtime still needs React. A conditional automatic runtime cannot prove it unused.
func (settings *babelSettings) read(fileSystem vfs.FS, directory string, config parsedBabelConfig) {
	if config.node == nil {
		settings.runtime = babelClassic
		return
	}
	facts := configFacts{}
	WalkNodes(config.node, func(node *ast.Node) {
		switch {
		case ast.IsStringLiteralLike(node):
			facts.addEntry(fileSystem, directory, node)
		case ast.IsPropertyAssignment(node) || ast.IsShorthandPropertyAssignment(node):
			facts.addProperty(node)
		case facts.presetOwner != "" && ast.IsBinaryExpression(node):
			assignment := node.AsBinaryExpression()
			if assignment.OperatorToken.Kind == ast.KindEqualsToken && facts.presetReference(assignment.Left) {
				facts.uncertain = true
			}
		}
	})
	runtime := facts.runtime(config.script)
	settings.runtime = max(settings.runtime, runtime)
	if runtime == babelClassic && settings.element == "" && settings.fragment == "" {
		settings.element, settings.fragment = facts.element, facts.fragment
	}
}

func (facts configFacts) runtime(script bool) babelRuntime {
	switch {
	case facts.classic || facts.uncertain:
		return babelClassic
	case facts.automatic:
		return babelAutomatic
	case script && !facts.listsSettings:
		return babelClassic
	}
	return babelSilent
}

func (facts *configFacts) addProperty(property *ast.Node) {
	switch writtenName(property) {
	case "extends":
		facts.uncertain = true
	case "presets":
		facts.listsSettings = true
		facts.uncertain = facts.uncertain || !facts.knownPresets(property)
	case "plugins", "env", "overrides":
		facts.listsSettings = true
	default:
		return
	}
	// A spread beside the lists can replace them with anything.
	if slices.ContainsFunc(property.Parent.AsObjectLiteralExpression().Properties.Nodes, ast.IsSpreadAssignment) {
		facts.uncertain = true
	}
}

// An environment can reuse the same preset array as the top-level config. Only trust a reference
// to the const object whose literal presets we already read in this file.
func (facts *configFacts) knownPresets(property *ast.Node) bool {
	if !ast.IsPropertyAssignment(property) {
		return false
	}
	list := property.AsPropertyAssignment().Initializer
	if facts.presetReference(list) {
		return ast.FindAncestor(property.Parent, func(parent *ast.Node) bool {
			return ast.IsFunctionLike(parent) || ast.IsBlock(parent)
		}) == nil
	}
	if !listsPresets(list) {
		return false
	}
	declaration := property.Parent.Parent
	if ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) && ast.IsVarConst(declaration) &&
		ast.IsSourceFile(declaration.Parent.Parent.Parent) {
		facts.presetOwner = declaration.Name().Text()
	}
	return true
}

func (facts configFacts) presetReference(node *ast.Node) bool {
	return ast.IsPropertyAccessExpression(node) && node.Name().Text() == "presets" &&
		ast.IsIdentifier(node.Expression()) && node.Expression().Text() == facts.presetOwner
}

// listsPresets: every preset is named in place, and none is a local file that could add the React preset.
func listsPresets(list *ast.Node) bool {
	if !ast.IsArrayLiteralExpression(list) {
		return false
	}
	for _, entry := range list.AsArrayLiteralExpression().Elements.Nodes {
		if ast.IsArrayLiteralExpression(entry) {
			elements := entry.AsArrayLiteralExpression().Elements.Nodes
			if len(elements) == 0 {
				return false
			}
			entry = elements[0]
		}
		if ast.IsCallExpression(entry) && len(entry.AsCallExpression().Arguments.Nodes) == 1 {
			entry = entry.AsCallExpression().Arguments.Nodes[0]
		}
		if !ast.IsStringLiteralLike(entry) || strings.HasPrefix(entry.Text(), ".") || strings.HasPrefix(entry.Text(), "/") {
			return false
		}
	}
	return true
}

// addEntry reads one string that may name the React preset or JSX plugin, with the options beside it.
func (facts *configFacts) addEntry(fileSystem vfs.FS, directory string, literal *ast.Node) {
	entry := literal
	// `require.resolve('@babel/preset-react')`
	if ast.IsCallExpression(entry.Parent) {
		entry = entry.Parent
	}
	name := literal.Text()
	isShortName := name == "react" && isInPresetList(entry)
	if !isShortName && !slices.Contains(reactPresetNames, name) && !slices.Contains(reactPluginNames, name) {
		return
	}
	runtime, named := "", false
	if options := entryOptions(entry); options != nil {
		runtime, named = runtimeOption(options)
		if runtime != "automatic" && !isPartialSetting(entry) && facts.element == "" && facts.fragment == "" {
			facts.element = factoryName(options, "pragma")
			facts.fragment = factoryName(options, "pragmaFrag")
		}
	}
	switch {
	case named && runtime == "automatic":
		facts.automatic = facts.automatic || !isPartialSetting(entry)
	case named:
		facts.classic = true
	case slices.Contains(reactPluginNames, name) || presetMajor(fileSystem, directory, name) < firstAutomaticPresetMajor:
		facts.classic = true
	default:
		facts.automatic = facts.automatic || !isPartialSetting(entry)
	}
}

func entryOptions(entry *ast.Node) *ast.Node {
	if !ast.IsArrayLiteralExpression(entry.Parent) {
		return nil
	}
	elements := entry.Parent.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) < 2 || elements[0] != entry || ast.IsStringLiteralLike(elements[1]) || ast.IsArrayLiteralExpression(elements[1]) || ast.IsCallExpression(elements[1]) {
		return nil
	}
	return elements[1]
}

func factoryName(options *ast.Node, key string) string {
	if value := propertyValue(options, key); value != nil && ast.IsStringLiteralLike(value) {
		return firstDotSegment(value.Text())
	}
	return ""
}

func isInPresetList(entry *ast.Node) bool {
	list := entry.Parent
	if ast.IsArrayLiteralExpression(list) && ast.IsArrayLiteralExpression(list.Parent) {
		list = list.Parent
	}
	return ast.IsArrayLiteralExpression(list) && ast.IsPropertyAssignment(list.Parent) && writtenName(list.Parent) == "presets"
}

// runtimeOption is the `runtime` of a preset's options; named is false when the options leave it to the default.
// Options that are computed give an empty runtime that is named, which counts as classic.
func runtimeOption(options *ast.Node) (runtime string, named bool) {
	if !ast.IsObjectLiteralExpression(options) {
		return "", true
	}
	for _, property := range options.AsObjectLiteralExpression().Properties.Nodes {
		if writtenName(property) == "" {
			return "", true
		}
		if writtenName(property) == "runtime" {
			if ast.IsPropertyAssignment(property) && ast.IsStringLiteralLike(property.AsPropertyAssignment().Initializer) {
				return property.AsPropertyAssignment().Initializer.Text(), true
			}
			return "", true
		}
	}
	return "", false
}

// writtenName is the property's name, or "" for a spread and for a computed name.
func writtenName(property *ast.Node) string {
	if name := property.Name(); name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
		return name.Text()
	}
	return ""
}

func propertyValue(object *ast.Node, name string) *ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	for _, property := range object.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsPropertyAssignment(property) && writtenName(property) == name {
			return property.AsPropertyAssignment().Initializer
		}
	}
	return nil
}

func declaredRange(manifest *ast.Node, dependency string) string {
	for _, group := range dependencyGroups {
		if value := propertyValue(propertyValue(manifest, group), dependency); value != nil && ast.IsStringLiteralLike(value) {
			return value.Text()
		}
	}
	return ""
}

// presetMajor is the major version of the installed or declared React preset, or 0 when neither is found.
func presetMajor(fileSystem vfs.FS, directory string, name string) int {
	if name != "@babel/preset-react" && name != "@babel/react" {
		return 0
	}
	const preset = "@babel/preset-react"
	declared := ""
	for {
		if text, ok := fileSystem.ReadFile(tspath.CombinePaths(directory, "node_modules", preset, "package.json")); ok {
			if version := propertyValue(objectOfJSON(text), "version"); version != nil && ast.IsStringLiteralLike(version) {
				return majorOf(version.Text())
			}
		}
		if text, ok := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json")); ok && declared == "" {
			declared = declaredRange(objectOfJSON(text), preset)
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return majorOf(declared)
		}
		directory = parent
	}
}

// majorOf reads the leading number of a version or of a simple range such as "^8.0.0".
func majorOf(version string) int {
	digits := strings.TrimLeft(version, "^~>=v ")
	end := 0
	for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
		end++
	}
	major, err := strconv.Atoi(digits[:end])
	if err != nil {
		return 0
	}
	return major
}
