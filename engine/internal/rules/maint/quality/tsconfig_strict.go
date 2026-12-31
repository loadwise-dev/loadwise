package quality

import (
	"encoding/json"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A base can also be named `tsconfig-base.json` or `tsconfig_common.json`.
	tsconfigFile = jsre.MustCompile(`(?:^|\/)tsconfig(?:[._-][\w-]+)*\.json$`, "i")
	// Configs that exist to compile tests, tooling or sample projects are allowed to be looser.
	nonProductionConfig = jsre.MustCompile(`(?:^|[./_-])(?:test|tests|spec|e2e|jest|vitest|cypress|playwright|storybook)(?:[./_-]|$)`, "i")
	nonProductionFolder = jsre.MustCompile(`(?:^|\/)(?:templates?|boilerplates?|starters?|samples?|(?:example|sample)[-_][^/]+)\/`, "i")
	// One plain comparator such as `5.4.2`, `^5.4.0` or `~4.9`; `>=5`, `*`, `latest` and unions are unknown.
	singleVersionRange = jsre.MustCompile(`^(?:npm:typescript@)?[\^~=v]?\s*(\d+)(?:\.(?:\d+|[x*]))*(?:-[\w.]+)?$`, "")
)

var loosenedChecks = []string{"strictNullChecks", "noImplicitAny"}

// StrictnessProblem is `{ node, message }`.
type strictnessProblem struct {
	node    *ast.Node
	message string
}

// optionValue is `boolean | 'absent' | 'unknown'`: `unknown` is a value the scan cannot see, such as a package
// `extends` or a config outside the project.
type optionValue string

const (
	optionTrue    optionValue = "true"
	optionFalse   optionValue = "false"
	optionAbsent  optionValue = "absent"
	optionUnknown optionValue = "unknown"
)

type configSource struct {
	sourceFile *ast.SourceFile
	root       *ast.Node
	options    *ast.Node
}

type typescriptMajorResult struct {
	major int
	known bool
}

type scanContext struct {
	fileSystem     vfs.FS
	root           string
	inventory      []string
	checkedConfigs map[string]bool
	// Relative `extends` may leave the scanned folder (a workspace package) but not the repository.
	repositoryRoot   string
	configs          map[string]*configSource
	typescriptMajors map[string]typescriptMajorResult
	// extendedConfigs is nil until computed (the TS optional field).
	extendedConfigs map[string]bool
}

const bothMainChecksOffEffect = "null and undefined values and implicit `any` types pass the compiler and fail at runtime"

func mainCheckEffect(name string) string {
	if name == "strictNullChecks" {
		return "null and undefined values pass the compiler and fail at runtime"
	}
	return "implicit `any` types pass the compiler unchecked"
}

const stepwiseAdvice = "or turn it on in steps by fixing the errors per flag."

// strictFamilyEffects holds the strict-family flags that `strict: true` turns on and a config can turn back off, in
// the key order of the TS record. `strictPropertyInitialization` is left out because decorator-based frameworks
// (TypeORM, class-validator, DI containers) disable it by design; `alwaysStrict` only controls emitted "use strict"
// prologues, not type checking.
var strictFamilyEffects = []struct{ name, effect string }{
	{"strictFunctionTypes", "callbacks with incompatible parameter types pass the compiler"},
	{"strictBindCallApply", "`bind`, `call` and `apply` accept arguments of the wrong type"},
	{"noImplicitThis", "a `this` with an implicit `any` type passes unchecked"},
	{"useUnknownInCatchVariables", "catch clause variables are typed `any` instead of `unknown`"},
	{"strictBuiltinIteratorReturn", "results of built-in iterators are typed `any` instead of `undefined`"},
}

// TypeScript 6.0 turned `strict` on by default.
const strictByDefaultMajor = 6
const maxExtendsDepth = 16

// unreadableConfig is the panic value standing for an exception of `fs.readFileSync`, caught per config file.
type unreadableConfig struct{}

func virtualPath(file string) string { return system.NormalizeSlashes(file) }

// isFile is `fs.statSync(file, { throwIfNoEntry: false })?.isFile()`.
func isFile(fileSystem vfs.FS, file string) bool { return fileSystem.FileExists(virtualPath(file)) }

// isAbsolutePath is path.isAbsolute: a leading slash counts on Windows too.
func isAbsolutePath(file string) bool {
	return strings.HasPrefix(file, "/") || strings.HasPrefix(file, "\\") || tspath.IsRootedDiskPath(file)
}

func parseJSONText(fileName string, text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, core.ScriptKindJSON)
}

func objectProperties(object *ast.Node, name string) []*ast.Node {
	var properties []*ast.Node
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		propertyName := property.Name()
		if (ast.IsStringLiteral(propertyName) || ast.IsIdentifier(propertyName)) && propertyName.Text() == name {
			properties = append(properties, property)
		}
	}
	return properties
}

// objectProperty is the last property of that name, nil when there is none.
func objectProperty(object *ast.Node, name string) *ast.Node {
	properties := objectProperties(object, name)
	if len(properties) == 0 {
		return nil
	}
	return properties[len(properties)-1]
}

func isFalse(property *ast.Node) bool {
	value, ok := literalBoolean(property)
	return ok && !value
}

// compilerOptionsOf returns nil where the TS returns undefined. requireUnique is false in the TS default.
func compilerOptionsOf(sourceFile *ast.SourceFile, requireUnique bool) *ast.Node {
	statements := sourceFile.Statements.Nodes
	if len(statements) == 0 {
		return nil
	}
	root := statements[0].Expression()
	if root == nil || !ast.IsObjectLiteralExpression(root) {
		return nil
	}
	properties := objectProperties(root, "compilerOptions")
	if requireUnique && len(properties) != 1 {
		return nil
	}
	if len(properties) == 0 {
		return nil
	}
	initializer := properties[len(properties)-1].Initializer()
	if initializer != nil && ast.IsObjectLiteralExpression(initializer) {
		return initializer
	}
	return nil
}

func readConfig(context *scanContext, absolute string) *configSource {
	key := resolvePath("", absolute)
	if config, known := context.configs[key]; known {
		return config
	}
	var config *configSource
	if isFile(context.fileSystem, key) {
		// fs.readFileSync keeps a byte order mark, which vfs.FS.ReadFile drops.
		raw, ok := rule.ReadFileBytes(context.fileSystem, virtualPath(key))
		if !ok {
			// fs.readFileSync throws.
			panic(unreadableConfig{})
		}
		sourceFile := parseJSONText(system.NormalizeSlashes(key), string(raw))
		var rootObject *ast.Node
		if statements := sourceFile.Statements.Nodes; len(statements) > 0 {
			rootObject = statements[0].Expression()
		}
		if rootObject != nil && ast.IsObjectLiteralExpression(rootObject) {
			config = &configSource{sourceFile: sourceFile, root: rootObject, options: compilerOptionsOf(sourceFile, false)}
		}
	}
	context.configs[key] = config
	return config
}

// literalBoolean returns ok false where the TS returns undefined.
func literalBoolean(property *ast.Node) (value bool, ok bool) {
	if property == nil {
		return false, false
	}
	initializer := property.Initializer()
	if initializer == nil {
		return false, false
	}
	switch initializer.Kind {
	case ast.KindTrueKeyword:
		return true, true
	case ast.KindFalseKeyword:
		return false, true
	}
	return false, false
}

// Same lookup as TypeScript: the path as written, then with `.json` appended. Package names stay unresolved.
func extendedConfigPath(context *scanContext, configFile string, parent string) (string, bool) {
	normalized := system.NormalizeSlashes(parent)
	if !strings.HasPrefix(normalized, ".") && !isAbsolutePath(normalized) {
		return "", false
	}
	target := resolvePath(tspath.GetDirectoryPath(configFile), normalized)
	if !system.IsPathInside(context.repositoryRoot, target) {
		return "", false
	}
	if isFile(context.fileSystem, target) {
		return target, true
	}
	if strings.HasSuffix(normalized, ".json") {
		return "", false
	}
	return target + ".json", true
}

// extendsEntry is one `extends` value: a string, or undefined (isString false) for anything else.
type extendsEntry struct {
	text     string
	isString bool
}

func parentsOf(config *configSource) []extendsEntry {
	property := objectProperty(config.root, "extends")
	if property == nil {
		return []extendsEntry{}
	}
	value := property.Initializer()
	if ast.IsStringLiteral(value) {
		return []extendsEntry{{text: value.Text(), isString: true}}
	}
	if ast.IsArrayLiteralExpression(value) {
		entries := []extendsEntry{}
		for _, element := range value.Elements() {
			if ast.IsStringLiteral(element) {
				entries = append(entries, extendsEntry{text: element.Text(), isString: true})
			} else {
				entries = append(entries, extendsEntry{})
			}
		}
		return entries
	}
	return []extendsEntry{{}}
}

// extendedTarget is `typeof parent === 'string' ? extendedConfigPath(...) : undefined`.
func extendedTarget(context *scanContext, configFile string, parent extendsEntry) (string, bool) {
	if !parent.isString {
		return "", false
	}
	return extendedConfigPath(context, configFile, parent.text)
}

func resolvedOption(context *scanContext, configFile string, name string, depth int) optionValue {
	config := readConfig(context, configFile)
	if config == nil || depth > maxExtendsDepth {
		return optionUnknown
	}
	if config.options != nil {
		if own, ok := literalBoolean(objectProperty(config.options, name)); ok {
			if own {
				return optionTrue
			}
			return optionFalse
		}
	}
	// A later `extends` entry overrides an earlier one.
	parents := parentsOf(config)
	for index := len(parents) - 1; index >= 0; index-- {
		value := optionUnknown
		if target, ok := extendedTarget(context, configFile, parents[index]); ok {
			value = resolvedOption(context, target, name, depth+1)
		}
		if value != optionAbsent {
			return value
		}
	}
	return optionAbsent
}

// versionMajor returns ok false where the TS returns undefined.
func versionMajor(version any) (major int, ok bool) {
	text, isText := version.(string)
	if !isText {
		return 0, false
	}
	match := singleVersionRange.Exec(jskit.Trim(text))
	if match == nil {
		return 0, false
	}
	digits, _ := match.Group(1)
	major, err := strconv.Atoi(digits)
	if err != nil {
		// A number too large for an int: far above any compared major.
		return int(^uint(0) >> 1), true
	}
	return major, true
}

// readJson returns nil where the TS returns undefined.
func readJson(fileSystem vfs.FS, file string) map[string]any {
	if !isFile(fileSystem, file) {
		return nil
	}
	// fs.readFileSync keeps a byte order mark, which makes JSON.parse throw; vfs.FS.ReadFile drops it.
	raw, ok := rule.ReadFileBytes(fileSystem, virtualPath(file))
	if !ok {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	record, isRecord := value.(map[string]any)
	if !isRecord || !system.IsRecord(value) {
		return nil
	}
	return record
}

// declaredTypescript returns found false where the TS returns undefined.
func declaredTypescript(manifest map[string]any) (declared any, found bool) {
	if manifest == nil {
		return nil, false
	}
	for _, field := range []string{"devDependencies", "dependencies", "peerDependencies"} {
		dependencies, isRecord := manifest[field].(map[string]any)
		if !isRecord {
			continue
		}
		if value, present := dependencies["typescript"]; present {
			return value, true
		}
	}
	return nil, false
}

// The repository root ends the climb; a workspace package scanned alone takes its TypeScript from there.
func isClimbEnd(fileSystem vfs.FS, directory string) bool {
	gitEntry := virtualPath(tspath.CombinePaths(directory, ".git"))
	return tspath.GetDirectoryPath(directory) == directory || fileSystem.FileExists(gitEntry) || fileSystem.DirectoryExists(gitEntry)
}

func repositoryRootOf(fileSystem vfs.FS, directory string) string {
	current := resolvePath("", directory)
	for !isClimbEnd(fileSystem, current) {
		current = tspath.GetDirectoryPath(current)
	}
	return current
}

// nearest climbs from directory; read returns ok false where the TS callback returns undefined.
func nearest[Value any](fileSystem vfs.FS, directory string, read func(folder string) (Value, bool)) (Value, bool) {
	for current := resolvePath("", directory); ; current = tspath.GetDirectoryPath(current) {
		value, ok := read(current)
		if ok || isClimbEnd(fileSystem, current) {
			return value, ok
		}
	}
}

// The compiler that runs decides what a missing `strict` means: the nearest installed TypeScript, even a
// hoisted one above a package that declares another range, and only without one the nearest declaration.
func typescriptMajor(context *scanContext, directory string) (int, bool) {
	key := resolvePath("", directory)
	if cached, known := context.typescriptMajors[key]; known {
		return cached.major, cached.known
	}
	installed, hasInstalled := nearest(context.fileSystem, key, func(folder string) (map[string]any, bool) {
		manifest := readJson(context.fileSystem, tspath.CombinePaths(folder, "node_modules", "typescript", "package.json"))
		return manifest, manifest != nil
	})
	var major int
	var known bool
	if hasInstalled {
		major, known = versionMajor(installed["version"])
	} else {
		declared, found := nearest(context.fileSystem, key, func(folder string) (any, bool) {
			return declaredTypescript(readJson(context.fileSystem, tspath.CombinePaths(folder, "package.json")))
		})
		if found {
			major, known = versionMajor(declared)
		}
	}
	context.typescriptMajors[key] = typescriptMajorResult{major: major, known: known}
	return major, known
}

func strictIsOn(context *scanContext, configFile string) bool {
	strict := resolvedOption(context, configFile, "strict", 0)
	if strict == optionAbsent {
		major, _ := typescriptMajor(context, tspath.GetDirectoryPath(configFile))
		return major >= strictByDefaultMajor
	}
	return strict == optionTrue
}

// A hidden preset can enable individual checks independently of strict.
func checkIsOff(context *scanContext, configFile string, name string) bool {
	value := resolvedOption(context, configFile, name, 0)
	if value != optionAbsent {
		return value == optionFalse
	}
	return resolvedOption(context, configFile, "strict", 0) != optionUnknown && !strictIsOn(context, configFile)
}

// What the checks that stay off let through, so the message names only those; "" when none are off.
func offChecksEffect(context *scanContext, configFile string) string {
	var mainOff []string
	for _, name := range loosenedChecks {
		if checkIsOff(context, configFile, name) {
			mainOff = append(mainOff, name)
		}
	}
	if len(mainOff) == len(loosenedChecks) {
		return bothMainChecksOffEffect
	}
	if len(mainOff) > 0 {
		return mainCheckEffect(mainOff[0])
	}
	var familyOff []string
	for _, entry := range strictFamilyEffects {
		if checkIsOff(context, configFile, entry.name) {
			familyOff = append(familyOff, entry.effect)
		}
	}
	return strings.Join(familyOff, "; ")
}

func isScannedProductionTsconfig(context *scanContext, configFile string) bool {
	return system.IsPathInside(resolvePath("", context.root), configFile) &&
		isProductionTsconfig(context.fileSystem, context.root, system.RelativePosix(context.root, configFile))
}

// readConfigDirectory lists the files of root whose name matches, as ts.sys.readDirectory with `**` patterns does.
func readConfigDirectory(fileSystem vfs.FS, root string, matches func(name string) bool) []string {
	var found []string
	visited := map[string]bool{}
	var visit func(directory string)
	visit = func(directory string) {
		realDirectory := fileSystem.Realpath(directory)
		if visited[realDirectory] {
			return
		}
		visited[realDirectory] = true
		entries := fileSystem.GetAccessibleEntries(directory)
		files := slices.Clone(entries.Files)
		directories := slices.Clone(entries.Directories)
		sort.Strings(files)
		sort.Strings(directories)
		for _, name := range files {
			if matches(name) {
				found = append(found, directory+"/"+name)
			}
		}
		for _, name := range directories {
			// `**` skips dot folders and the implicit package folders of ts.sys.readDirectory.
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "bower_components" || name == "jspm_packages" {
				continue
			}
			visit(directory + "/" + name)
		}
	}
	visit(strings.TrimSuffix(virtualPath(resolvePath("", root)), "/"))
	return found
}

func isTsconfigName(fileSystem vfs.FS, name string) bool {
	comparable := name
	if !fileSystem.UseCaseSensitiveFileNames() {
		comparable = strings.ToLower(name)
	}
	return len(comparable) >= len("tsconfig.json") && strings.HasPrefix(comparable, "tsconfig") && strings.HasSuffix(comparable, ".json")
}

// Only configs this rule checks count: a test config or `jsconfig.json` extending a base would not report its gap.
func extendedConfigs(context *scanContext) map[string]bool {
	if context.extendedConfigs != nil {
		return context.extendedConfigs
	}
	targets := map[string]bool{}
	for _, file := range context.inventory {
		if !isProductionTsconfig(context.fileSystem, context.root, file) {
			continue
		}
		configFile := resolvePath(context.root, file)
		config := readConfig(context, configFile)
		if config == nil {
			continue
		}
		for _, parent := range parentsOf(config) {
			if target, ok := extendedTarget(context, configFile, parent); ok {
				targets[caseKey(context.fileSystem, target)] = true
			}
		}
	}
	context.extendedConfigs = targets
	return targets
}

func caseKey(fileSystem vfs.FS, file string) string {
	resolved := resolvePath("", file)
	if fileSystem.UseCaseSensitiveFileNames() {
		return resolved
	}
	return jskit.ToLowerCase(resolved)
}

func isEmptyArray(property *ast.Node) bool {
	if property == nil {
		return false
	}
	value := property.Initializer()
	return value != nil && ast.IsArrayLiteralExpression(value) && len(value.Elements()) == 0
}

func selectsNoFiles(config *configSource) bool {
	files := objectProperty(config.root, "files")
	include := objectProperty(config.root, "include")
	return (files != nil || include != nil) && (files == nil || isEmptyArray(files)) && (include == nil || isEmptyArray(include))
}

// A config that compiles nothing itself (a solution config) or that another config extends without
// selecting files of its own (a shared base) leaves strictness to the configs that use it. A config named
// `tsconfig.json` without `include` or `files` is not a shared base: tsc and editors compile its folder with it.
func leavesStrictnessToOthers(context *scanContext, configFile string, config *configSource) bool {
	if selectsNoFiles(config) {
		return true
	}
	if objectProperty(config.root, "files") != nil ||
		objectProperty(config.root, "include") != nil ||
		strings.ToLower(path.Base(configFile)) == "tsconfig.json" {
		return false
	}
	return extendedConfigs(context)[caseKey(context.fileSystem, configFile)]
}

// Whether this config compiles files without `strict` on a TypeScript that leaves it off by default.
func hasMissingStrictGap(context *scanContext, configFile string, config *configSource) bool {
	if resolvedOption(context, configFile, "strict", 0) != optionAbsent {
		return false
	}
	major, known := typescriptMajor(context, tspath.GetDirectoryPath(configFile))
	if !known || major >= strictByDefaultMajor {
		return false
	}
	// Turning on the two checks that matter most one by one is a deliberate setup, not a forgotten flag.
	allOn := true
	for _, name := range loosenedChecks {
		if resolvedOption(context, configFile, name, 0) != optionTrue {
			allOn = false
			break
		}
	}
	if allOn {
		return false
	}
	return !leavesStrictnessToOthers(context, configFile, config)
}

// A `tsconfig.build.json` extending a `tsconfig.json` that has the same gap inherits it, and the finding on
// that parent (or on its own parent) already covers it.
func inheritsReportedGap(context *scanContext, configFile string, config *configSource) bool {
	return slices.ContainsFunc(parentsOf(config), func(parent extendsEntry) bool {
		target, ok := extendedTarget(context, configFile, parent)
		if !ok {
			return false
		}
		parentConfig := readConfig(context, target)
		return parentConfig != nil &&
			isScannedProductionTsconfig(context, target) &&
			hasMissingStrictGap(context, target, parentConfig)
	})
}

func missingStrictProblem(context *scanContext, configFile string, config *configSource) *strictnessProblem {
	if !hasMissingStrictGap(context, configFile, config) || inheritsReportedGap(context, configFile, config) {
		return nil
	}
	effect := offChecksEffect(context, configFile)
	if effect == "" {
		return nil
	}
	anchor := objectProperty(config.root, "compilerOptions")
	if anchor == nil {
		anchor = objectProperty(config.root, "extends")
	}
	if anchor == nil {
		anchor = config.root
	}
	return &strictnessProblem{
		node:    anchor,
		message: "This tsconfig never sets `strict`, and TypeScript before 6.0 leaves it off by default, so " + effect + ". Add `\"strict\": true`, " + stepwiseAdvice,
	}
}

// The main checks report explicit opt-outs even when strict mode is off.
func parentReportsOptOut(context *scanContext, configFile string, config *configSource, name string) bool {
	return slices.ContainsFunc(parentsOf(config), func(parent extendsEntry) bool {
		target, ok := extendedTarget(context, configFile, parent)
		if !ok || !context.checkedConfigs[caseKey(context.fileSystem, target)] {
			return false
		}
		base := readConfig(context, target)
		if base == nil || selectsNoFiles(base) || resolvedOption(context, target, name, 0) != optionFalse {
			return false
		}
		return name == "strict" || slices.Contains(loosenedChecks, name) || strictIsOn(context, target)
	})
}

func hasStrictnessOverride(options *ast.Node) bool {
	if options == nil {
		return false
	}
	for _, name := range append([]string{"strict"}, loosenedChecks...) {
		if objectProperty(options, name) != nil {
			return true
		}
	}
	for _, check := range strictFamilyEffects {
		if objectProperty(options, check.name) != nil {
			return true
		}
	}
	return false
}

// An empty solution does not report its own opt-outs. Only skip past it when the whole
// chain passes a scanned base's explicit strict:false through unchanged.
func inheritsReportedSolutionOptOut(context *scanContext, configFile string, config *configSource, depth int) bool {
	if depth >= maxExtendsDepth || hasStrictnessOverride(config.options) {
		return false
	}
	parent := objectProperty(config.root, "extends")
	if parent == nil || !ast.IsStringLiteral(parent.Initializer()) {
		return false
	}
	target, ok := extendedConfigPath(context, configFile, parent.Initializer().Text())
	if !ok || !context.checkedConfigs[caseKey(context.fileSystem, target)] {
		return false
	}
	base := readConfig(context, target)
	if base == nil {
		return false
	}
	if selectsNoFiles(base) {
		return inheritsReportedSolutionOptOut(context, target, base, depth+1)
	}
	return depth > 0 && objectProperty(base.root, "extends") == nil &&
		base.options != nil && isFalse(objectProperty(base.options, "strict"))
}

func strictFamilyProblem(context *scanContext, configFile string, config *configSource) *strictnessProblem {
	if !strictIsOn(context, configFile) {
		return nil
	}
	for _, entry := range strictFamilyEffects {
		name := entry.name
		if resolvedOption(context, configFile, name, 0) != optionFalse {
			continue
		}
		var own *ast.Node
		if config.options != nil {
			own = objectProperty(config.options, name)
		}
		if isFalse(own) {
			return &strictnessProblem{
				node:    own,
				message: "This tsconfig enables strict mode but turns `" + name + "` back off, so " + entry.effect + ". Remove the override, or fix the errors it hides.",
			}
		}
		if parentReportsOptOut(context, configFile, config, name) {
			continue
		}
		anchor := objectProperty(config.root, "extends")
		if anchor == nil {
			anchor = config.root
		}
		return &strictnessProblem{
			node:    anchor,
			message: "This tsconfig enables strict mode but inherits `\"" + name + "\": false` through `extends`, so " + entry.effect + ". Set `\"" + name + "\": true`, or fix the errors it hides.",
		}
	}
	return nil
}

func disabledProblem(context *scanContext, configFile string, node *ast.Node) *strictnessProblem {
	effect := offChecksEffect(context, configFile)
	if effect == "" &&
		resolvedOption(context, configFile, "strict", 0) == optionFalse &&
		slices.ContainsFunc(loosenedChecks, func(name string) bool { return resolvedOption(context, configFile, name, 0) == optionUnknown }) {
		return &strictnessProblem{
			node:    node,
			message: "This tsconfig disables strict mode. The inherited checks could not be resolved. Review the base settings before enabling strict mode.",
		}
	}
	if effect == "" {
		return nil
	}
	var overrides []string
	for _, name := range loosenedChecks {
		if resolvedOption(context, configFile, name, 0) == optionFalse {
			overrides = append(overrides, name)
		}
	}
	advice := "Enable `\"strict\": true`, " + stepwiseAdvice
	if len(overrides) > 0 {
		if resolvedOption(context, configFile, "strict", 0) != optionUnknown && !strictIsOn(context, configFile) {
			overrides = append([]string{"strict"}, overrides...)
		}
		settings := make([]string, 0, len(overrides))
		for _, name := range overrides {
			settings = append(settings, "`\""+name+"\": true`")
		}
		advice = "Set " + strings.Join(settings, " and ") + " in `compilerOptions`."
	}
	return &strictnessProblem{
		node:    node,
		message: "This tsconfig turns off strict type checking, so " + effect + ". " + advice,
	}
}

// inheritsUnreportedOptOut reports whether a check is off through `extends` and no parent config reports it.
func inheritsUnreportedOptOut(context *scanContext, configFile string, config *configSource) bool {
	for _, name := range append([]string{"strict"}, loosenedChecks...) {
		if resolvedOption(context, configFile, name, 0) == optionFalse && !parentReportsOptOut(context, configFile, config, name) {
			return true
		}
	}
	return false
}

func strictnessProblemOf(context *scanContext, configFile string) *strictnessProblem {
	config := readConfig(context, configFile)
	if config == nil || selectsNoFiles(config) {
		return nil
	}
	options := config.options
	var strict *ast.Node
	if options != nil {
		strict = objectProperty(options, "strict")
	}
	if isFalse(strict) {
		return disabledProblem(context, configFile, strict)
	}
	// An explicit opt-out of the two checks that matter most is the same decision, with or without `strict: true`.
	if options != nil {
		for _, name := range loosenedChecks {
			if loosened := objectProperty(options, name); isFalse(loosened) {
				return disabledProblem(context, configFile, loosened)
			}
		}
	}
	inherited := objectProperty(config.root, "extends")
	if inherited != nil && inheritsUnreportedOptOut(context, configFile, config) {
		if inheritsReportedSolutionOptOut(context, configFile, config, 0) {
			return nil
		}
		return disabledProblem(context, configFile, inherited)
	}
	if problem := strictFamilyProblem(context, configFile, config); problem != nil {
		return problem
	}
	return missingStrictProblem(context, configFile, config)
}

func checkTsconfig(context *scanContext, file string) []*rule.Finding {
	configFile := resolvePath(context.root, file)
	problem := strictnessProblemOf(context, configFile)
	config := readConfig(context, configFile)
	if problem == nil || config == nil {
		return []*rule.Finding{}
	}
	sourceFile := config.sourceFile
	line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, problem.node))
	endLine, _ := tsx.ECMALineAndCharacter(sourceFile, problem.node.End())
	finding := rule.EmptyFinding()
	finding.Set("file", file).Set("line", line+1).Set("column", character+1)
	finding.SetIf(endLine > line, "rangeEndLine", endLine+1)
	finding.Set("ruleId", "tsconfig-strict-disabled").Set("message", problem.message)
	if namesOnlyMissingFiles(context, configFile, config) {
		finding.Set("contextualReason", missingFilesReason)
	}
	return []*rule.Finding{finding}
}

func isProductionTsconfig(fileSystem vfs.FS, root string, file string) bool {
	normalized := system.NormalizeSlashes(file)
	return tsconfigFile.Test(normalized) &&
		!maintanalysis.IsVendoredOrSamplePath(normalized) &&
		sharedmisc.TestPathKindOf(normalized) == sharedmisc.TestPathNone &&
		!nonProductionFolder.Test(normalized) &&
		!nonProductionConfig.Test(path.Base(normalized)) &&
		sharedmisc.TestPathKindInProject(fileSystem, resolvePath(root, file), nil) == sharedmisc.TestPathNone
}

// checkTsconfigGuarded runs checkTsconfig the way the TS wraps it: an unreadable config is not this rule's finding.
func checkTsconfigGuarded(context *scanContext, file string) (findings []*rule.Finding) {
	defer func() {
		switch failure := recover().(type) {
		case nil:
		case unreadableConfig:
			findings = []*rule.Finding{}
		default:
			panic(failure)
		}
	}()
	return checkTsconfig(context, file)
}

// CheckTsconfigStrictness reports production tsconfig files that disable strict checking.
func CheckTsconfigStrictness(fileSystem vfs.FS, root string, inventory []string) []*rule.Finding {
	return CheckTsconfigStrictnessOf(fileSystem, root, inventory, inventory)
}

// CheckTsconfigStrictnessOf reports only the given files. A config outside them can still extend one of them, so it
// needs the whole inventory too.
func CheckTsconfigStrictnessOf(fileSystem vfs.FS, root string, files []string, inventory []string) []*rule.Finding {
	entries := []string{}
	for _, file := range files {
		if isProductionTsconfig(fileSystem, root, file) {
			entries = append(entries, file)
		}
	}
	context := &scanContext{
		fileSystem:       fileSystem,
		root:             root,
		inventory:        inventory,
		checkedConfigs:   map[string]bool{},
		repositoryRoot:   repositoryRootOf(fileSystem, root),
		configs:          map[string]*configSource{},
		typescriptMajors: map[string]typescriptMajorResult{},
	}
	for _, file := range entries {
		context.checkedConfigs[caseKey(fileSystem, resolvePath(root, file))] = true
	}
	findings := []*rule.Finding{}
	for _, file := range entries {
		findings = append(findings, checkTsconfigGuarded(context, file)...)
	}
	return findings
}
