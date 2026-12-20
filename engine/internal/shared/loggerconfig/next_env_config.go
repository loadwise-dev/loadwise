// Port of lib/shared/analysis/next-env-config.ts.
package loggerconfig

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const configLimit = 256 * 1024

// nextConfigNames is the TS `nextConfigNames` array; a function so no package-level value can be changed.
func nextConfigNames() []string {
	return []string{"next.config.js", "next.config.mjs", "next.config.ts", "next.config.mts"}
}

var sensitiveName = jsre.MustCompile(`secret|password|passwd|token|credential|private.?key|api.?key|database.?url|service.?role`, "i")
var reservedName = jsre.MustCompile(`^(?:NODE_.+|__.+|NEXT_RUNTIME$)`, "i")

// inventory is the TS `Inventory`. owners maps a directory to its owning directory, "" being `undefined`.
type inventory struct {
	keys         map[string]*jskit.Set[string]
	owners       map[string]string
	dependencies *jskit.Set[string]
}

// WithNextEnvInventory runs scan with a shared inventory. The TS keeps the inventory in a module-level
// variable that is only a cache and a dependency recorder for Node's watcher, and only the performance scan
// opens it while only the reliability rule reads it, so no answer depends on it. Go has no package-level
// state, so scan runs without an inventory: every lookup recomputes the same answer, and the job file
// system records what each job read.
func WithNextEnvInventory[Result any](scan func() Result, dependencies *jskit.Set[string]) Result {
	return scan()
}

// lstatEntry is `fs.lstatSync(path, { throwIfNoEntry: false })` read as (exists, isFile). vfs only has Stat, which
// follows a symbolic link, so a link is told apart by the listing of its directory (a broken link is not listed
// and counts as missing).
func lstatEntry(fileSystem vfs.FS, path string) (exists bool, isFile bool) {
	info := fileSystem.Stat(path)
	if info == nil {
		return false, false
	}
	name := tspath.GetBaseFileName(path)
	for linked := range fileSystem.GetAccessibleEntries(tspath.GetDirectoryPath(path)).Symlinks {
		if linked == name || (!fileSystem.UseCaseSensitiveFileNames() && strings.EqualFold(linked, name)) {
			return true, false
		}
	}
	return true, info.Mode().IsRegular()
}

// owningDirectory is the nearest directory at or above `directory` with a regular package.json, stopping
// at a `.git` entry or the root. The second result is false where the TS returns undefined.
func owningDirectory(fileSystem vfs.FS, directory string, state *inventory) (string, bool) {
	if state != nil {
		if owner, has := state.owners[directory]; has {
			return owner, owner != ""
		}
	}
	manifest := tspath.CombinePaths(directory, "package.json")
	if state != nil && state.dependencies != nil {
		state.dependencies.Add(manifest)
	}
	boundary, boundaryIsFile := lstatEntry(fileSystem, manifest)
	parent := tspath.GetDirectoryPath(directory)
	owner := ""
	if boundary {
		if boundaryIsFile {
			owner = directory
		}
	} else if parent == directory || fileSystem.Stat(tspath.CombinePaths(directory, ".git")) != nil {
		owner = ""
	} else {
		owner, _ = owningDirectory(fileSystem, parent, state)
	}
	if state != nil {
		state.owners[directory] = owner
	}
	return owner, owner != ""
}

func unwrap(expression *ast.Node) *ast.Node {
	for ast.IsParenthesizedExpression(expression) ||
		ast.IsAsExpression(expression) ||
		ast.IsSatisfiesExpression(expression) ||
		ast.IsTypeAssertion(expression) {
		expression = expression.Expression()
	}
	return expression
}

// bindings is the result of the TS `configBindings`. constants holds a nil value for a name the TS maps
// to undefined; a name that is absent is not in the map.
type bindings struct {
	counts         map[string]int
	constants      map[string]*ast.Node
	onlyProcessEnv bool
}

func configBindings(source *ast.SourceFile) bindings {
	counts := map[string]int{}
	constants := map[string]*ast.Node{}
	onlyProcessEnv := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			counts[node.Text()]++
			if node.Text() == "process" {
				member := tsx.Parent(node)
				if !ast.IsPropertyAccessExpression(member) ||
					tsx.Unreparse(member.Expression()) != node ||
					member.Name().Text() != "env" {
					onlyProcessEnv = false
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		list := statement.AsVariableStatement().DeclarationList
		for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsIdentifier(declaration.Name()) {
				continue
			}
			name := declaration.Name().Text()
			var initializer *ast.Node
			if _, has := constants[name]; !has && list.Flags&ast.NodeFlagsConst != 0 {
				initializer = tsx.Unreparse(declaration.Initializer())
			}
			if initializer != nil {
				constants[name] = unwrap(initializer)
			} else {
				constants[name] = nil
			}
		}
	}
	return bindings{counts: counts, constants: constants, onlyProcessEnv: onlyProcessEnv}
}

func importedDefault(source *ast.SourceFile, identifier *ast.Node, module string) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		clause := declaration.ImportClause
		if clause == nil || clause.IsTypeOnly() || clause.Name() == nil || clause.Name().Text() != identifier.Text() {
			continue
		}
		if ast.IsStringLiteral(declaration.ModuleSpecifier) && declaration.ModuleSpecifier.Text() == module {
			return true
		}
	}
	return false
}

func exportsConfig(expression *ast.Node) bool {
	return ast.IsPropertyAccessExpression(expression) &&
		ast.IsIdentifier(tsx.Unreparse(expression.Expression())) &&
		tsx.Unreparse(expression.Expression()).Text() == "module" &&
		expression.Name().Text() == "exports"
}

func exportedObject(source *ast.SourceFile, found bindings) *ast.Node {
	exports := []*ast.Node{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) {
			if !statement.AsExportAssignment().IsExportEquals {
				exports = append(exports, statement.AsExportAssignment().Expression)
			}
		} else if ast.IsExpressionStatement(statement) && ast.IsBinaryExpression(tsx.Unreparse(statement.Expression())) {
			binary := tsx.Unreparse(statement.Expression()).AsBinaryExpression()
			if binary.OperatorToken.Kind == ast.KindEqualsToken && exportsConfig(binary.Left) && found.counts["module"] == 1 {
				exports = append(exports, binary.Right)
			}
		}
	}
	if len(exports) != 1 {
		return nil
	}
	value := unwrap(exports[0])
	if ast.IsCallExpression(value) &&
		ast.IsIdentifier(tsx.Unreparse(value.Expression())) &&
		len(tsx.Arguments(value)) == 1 {
		alias := tsx.Unreparse(value.Expression())
		factory := found.constants[alias.Text()]
		if factory == nil ||
			!ast.IsCallExpression(factory) ||
			!ast.IsIdentifier(tsx.Unreparse(factory.Expression())) ||
			found.counts[alias.Text()] != 2 ||
			found.counts[tsx.Unreparse(factory.Expression()).Text()] != 2 ||
			!importedDefault(source, tsx.Unreparse(factory.Expression()), "next-intl/plugin") {
			return nil
		}
		// The documented next-intl wrapper forwards the provided env object.
		value = unwrap(tsx.Arguments(value)[0])
	}
	if ast.IsIdentifier(value) {
		if found.counts[value.Text()] != 2 {
			return nil
		}
		initializer := found.constants[value.Text()]
		if initializer == nil {
			return nil
		}
		value = initializer
	}
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

// staticProperties returns nil where the TS returns undefined.
func staticProperties(object *ast.Node) *jskit.Map[string, *ast.Node] {
	result := jskit.NewMap[string, *ast.Node]()
	for _, property := range object.AsObjectLiteralExpression().Properties.Nodes {
		key := property.Name()
		if key == nil || (!ast.IsIdentifier(key) && !ast.IsStringLiteral(key)) || result.Has(key.Text()) {
			return nil
		}
		result.Set(key.Text(), property)
	}
	return result
}

// configReadName returns false where the TS returns undefined.
func configReadName(value *ast.Node) (string, bool) {
	if !ast.IsPropertyAccessExpression(value) || !ast.IsPropertyAccessExpression(tsx.Unreparse(value.Expression())) {
		return "", false
	}
	receiver := tsx.Unreparse(value.Expression())
	if receiver.Name().Text() == "env" &&
		ast.IsIdentifier(tsx.Unreparse(receiver.Expression())) &&
		tsx.Unreparse(receiver.Expression()).Text() == "process" {
		return value.Name().Text(), true
	}
	return "", false
}

func publicValue(value *ast.Node, onlyProcessEnv bool) bool {
	candidate := unwrap(value)
	if ast.IsStringLiteralLike(candidate) {
		return true
	}
	if !ast.IsBinaryExpression(candidate) || !ast.IsStringLiteralLike(unwrap(candidate.AsBinaryExpression().Right)) {
		return false
	}
	operator := candidate.AsBinaryExpression().OperatorToken.Kind
	if operator != ast.KindBarBarToken && operator != ast.KindQuestionQuestionToken {
		return false
	}
	name, ok := configReadName(unwrap(candidate.AsBinaryExpression().Left))
	return ok && name != "" && !sensitiveName.Test(name) && onlyProcessEnv
}

// readBoundedFixText is readBoundedFixText of lib/shared/fix/read-fix-text.ts (which stays in Node) over the
// job's file system: the text of a file of at most maximumBytes that is valid UTF-8, read as the bytes on disk.
// The caller has already checked that the file is a regular one.
func readBoundedFixText(fileSystem vfs.FS, filename string, maximumBytes int) (string, bool) {
	bytes, ok := rule.ReadFileBytes(fileSystem, filename)
	if !ok || len(bytes) > maximumBytes || !utf8.Valid(bytes) {
		return "", false
	}
	return string(bytes), true
}

func configuredKeys(fileSystem vfs.FS, directory string, state *inventory) *jskit.Set[string] {
	names := nextConfigNames()
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, tspath.CombinePaths(directory, name))
	}
	if state != nil && state.dependencies != nil {
		for _, filename := range paths {
			state.dependencies.Add(filename)
		}
	}
	var existing []string
	existingIsFile := false
	for _, filename := range paths {
		if exists, isFile := lstatEntry(fileSystem, filename); exists {
			existing = append(existing, filename)
			existingIsFile = isFile
		}
	}
	if len(existing) != 1 {
		return jskit.NewSet[string]()
	}
	filename := existing[0]
	// Native Node TypeScript support determines whether Next will load .mts.
	if strings.HasSuffix(filename, ".mts") || !existingIsFile {
		return jskit.NewSet[string]()
	}
	text, ok := readBoundedFixText(fileSystem, filename, configLimit)
	if !ok || text == "" {
		return jskit.NewSet[string]()
	}
	source := parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: filename, Path: tspath.ToPath(filename, "", false)},
		text,
		core.GetScriptKindFromFileName(filename),
	)
	if len(source.Diagnostics()) > 0 {
		return jskit.NewSet[string]()
	}
	found := configBindings(source)
	config := exportedObject(source, found)
	var properties *jskit.Map[string, *ast.Node]
	if config != nil {
		properties = staticProperties(config)
	}
	if properties == nil || properties.Has("webpack") || properties.Has("turbopack") || properties.Has("__proto__") {
		return jskit.NewSet[string]()
	}
	envProperty, _ := properties.Get("env")
	if envProperty == nil || !ast.IsPropertyAssignment(envProperty) {
		return jskit.NewSet[string]()
	}
	env := unwrap(tsx.Unreparse(envProperty.Initializer()))
	var entries *jskit.Map[string, *ast.Node]
	if ast.IsObjectLiteralExpression(env) {
		entries = staticProperties(env)
	}
	result := jskit.NewSet[string]()
	if entries == nil {
		return result
	}
	for _, key := range entries.Keys() {
		entry, _ := entries.Get(key)
		if reservedName.Test(key) || sensitiveName.Test(key) {
			continue
		}
		var value *ast.Node
		if ast.IsPropertyAssignment(entry) {
			value = tsx.Unreparse(entry.Initializer())
		} else if ast.IsShorthandPropertyAssignment(entry) {
			value = found.constants[entry.Name().Text()]
		}
		if value != nil && publicValue(value, found.onlyProcessEnv) {
			result.Add(key)
		}
	}
	return result
}

// nextPublishedEnvKeys is the TS `nextPublishedEnvKeys` over an explicit inventory (nil: none is active).
func nextPublishedEnvKeys(fileSystem vfs.FS, filename string, state *inventory) *jskit.Set[string] {
	if !tspath.IsRootedDiskPath(filename) {
		return jskit.NewSet[string]()
	}
	// The TS catch around this body answers an unreadable, unsupported, or concurrently replaced config
	// with no keys: the file system calls here report those as missing results, not panics.
	owner, found := owningDirectory(fileSystem, tspath.GetDirectoryPath(filename), state)
	if !found {
		return jskit.NewSet[string]()
	}
	if state != nil {
		if cached, has := state.keys[owner]; has {
			return cached
		}
	}
	keys := configuredKeys(fileSystem, owner, state)
	if state != nil {
		state.keys[owner] = keys
	}
	return keys
}

// NextPublishedEnvKeys reads next.config files through fileSystem. The returned set is never nil.
func NextPublishedEnvKeys(fileSystem vfs.FS, filename string) *jskit.Set[string] {
	return nextPublishedEnvKeys(fileSystem, filename, nil)
}

// nextEnvAncestorDependencies is nextEnvAncestorDependencies of the TS, which Node's watcher uses. The
// directory is taken as already absolute (path.resolve has no working directory here).
func nextEnvAncestorDependencies(fileSystem vfs.FS, directory string) []string {
	dependencies := jskit.NewSet[string]()
	owner, found := owningDirectory(fileSystem, directory, &inventory{
		owners:       map[string]string{},
		keys:         map[string]*jskit.Set[string]{},
		dependencies: dependencies,
	})
	if found {
		for _, name := range nextConfigNames() {
			dependencies.Add(tspath.CombinePaths(owner, name))
		}
	}
	return dependencies.Values()
}
