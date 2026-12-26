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

// BabelJsx answers whether Babel builds a file with the classic runtime. It reads each directory once, so make one
// per scan; it is safe for concurrent use.
type BabelJsx struct {
	directories rule.Memo[string, babelDirectory]
}

type babelDirectory struct {
	projectWide    babelRuntime
	packageOnly    babelRuntime
	hasPackage     bool
	hasOtherTool   bool
	runsBabel      bool
	repositoryRoot bool
}

// RequiresReactInScope reports whether the Babel config that governs the file compiles its JSX to React.createElement.
func (babel *BabelJsx) RequiresReactInScope(fileSystem vfs.FS, fileName string) bool {
	insidePackage := true
	builtElsewhere, runsBabel := false, false
	for directory := tspath.GetDirectoryPath(tspath.NormalizePath(fileName)); ; {
		found := babel.directories.Get(directory, func() babelDirectory { return readBabelDirectory(fileSystem, directory) })
		builtElsewhere = builtElsewhere || (insidePackage && found.hasOtherTool)
		runsBabel = runsBabel || found.runsBabel
		runtime := found.projectWide
		if insidePackage && found.packageOnly != babelSilent {
			runtime = found.packageOnly
		}
		if runtime != babelSilent {
			return runtime == babelClassic && (!builtElsewhere || runsBabel)
		}
		insidePackage = insidePackage && !found.hasPackage
		parent := tspath.GetDirectoryPath(directory)
		if found.repositoryRoot || parent == directory {
			return false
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
			found.projectWide = max(found.projectWide, configRuntime(fileSystem, directory, name, text))
		}
	}
	for _, name := range packageBabelConfigs {
		if text, ok := read(name); ok {
			found.packageOnly = max(found.packageOnly, configRuntime(fileSystem, directory, name, text))
		}
	}
	if text, ok := read("package.json"); ok {
		found.hasPackage = true
		manifest := objectOfJSON(text)
		if babel := propertyValue(manifest, "babel"); babel != nil {
			found.packageOnly = max(found.packageOnly, runtimeOf(fileSystem, directory, babel, false))
		}
		found.runsBabel = slices.ContainsFunc(babelRunners, func(name string) bool { return declaredRange(manifest, name) != "" })
	}
	for _, name := range otherBuilderConfigs {
		text, ok := read(name)
		if ok && !slices.ContainsFunc(babelInOtherBuilder, func(marker string) bool { return strings.Contains(text, marker) }) {
			found.hasOtherTool = true
		}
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

func configRuntime(fileSystem vfs.FS, directory string, name string, text string) babelRuntime {
	if name == ".babelrc" || strings.HasSuffix(name, ".json") {
		return runtimeOf(fileSystem, directory, objectOfJSON(text), false)
	}
	kind := core.GetScriptKindFromFileName(name)
	return runtimeOf(fileSystem, directory, parseScript("/"+name, text, kind).AsNode(), true)
}

type configFacts struct {
	automatic, classic, uncertain, listsSettings bool
}

// runtimeOf reads every preset and plugin list under the node, so `env` and `overrides` count too.
func runtimeOf(fileSystem vfs.FS, directory string, config *ast.Node, script bool) babelRuntime {
	if config == nil {
		return babelClassic
	}
	facts := configFacts{}
	WalkNodes(config, func(node *ast.Node) {
		switch {
		case ast.IsStringLiteralLike(node):
			facts.addEntry(fileSystem, directory, node)
		case ast.IsPropertyAssignment(node) || ast.IsShorthandPropertyAssignment(node):
			facts.addProperty(node)
		}
	})
	switch {
	case facts.classic:
		return babelClassic
	case facts.automatic:
		return babelAutomatic
	case facts.uncertain || (script && !facts.listsSettings):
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
		facts.uncertain = facts.uncertain || !ast.IsPropertyAssignment(property) || !listsPresets(property.AsPropertyAssignment().Initializer)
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
	if list := entry.Parent; ast.IsArrayLiteralExpression(list) {
		elements := list.AsArrayLiteralExpression().Elements.Nodes
		if elements[0] == entry && len(elements) > 1 && !ast.IsStringLiteralLike(elements[1]) && !ast.IsArrayLiteralExpression(elements[1]) && !ast.IsCallExpression(elements[1]) {
			runtime, named = runtimeOption(elements[1])
		}
	}
	switch {
	case named && runtime == "automatic":
		facts.automatic = true
	case named:
		facts.classic = true
	case slices.Contains(reactPluginNames, name) || presetMajor(fileSystem, directory, name) < firstAutomaticPresetMajor:
		facts.classic = true
	default:
		facts.automatic = true
	}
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
