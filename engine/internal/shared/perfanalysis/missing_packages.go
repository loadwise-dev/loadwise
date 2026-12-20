// Port of lib/performance/analysis/missing-packages.ts.
package perfanalysis

import (
	"path"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The dependency fields of a package.json that name packages.
var dependencyFields = []string{"dependencies", "devDependencies", "peerDependencies"}

// Packages whose rules identify clients through resolved types; unresolved, those rules cannot fire.
var typeResolvedPackages = map[string]bool{
	"@prisma/client":       true,
	"typeorm":              true,
	"@n8n/typeorm":         true,
	"drizzle-orm":          true,
	"pg":                   true,
	"mysql2":               true,
	"ioredis":              true,
	"redis":                true,
	"knex":                 true,
	"kysely":               true,
	"mongoose":             true,
	"sequelize":            true,
	"sequelize-typescript": true,
}

func isTypeResolvedPackage(packageName string) bool {
	return typeResolvedPackages[packageName] || strings.HasPrefix(packageName, "@mikro-orm/")
}

// CollectUnresolvedPackages adds the supported packages that `source` imports but the program could not resolve.
func CollectUnresolvedPackages(program *compiler.Program, source *ast.SourceFile, unresolved *jskit.Set[string]) {
	for _, importNode := range source.Imports() {
		packageName := system.PackageNameOf(importNode.Text())
		if !isTypeResolvedPackage(packageName) || unresolved.Has(packageName) {
			continue
		}
		mode := program.GetModeForUsageLocation(source, importNode)
		if !program.GetResolvedModule(source, importNode.Text(), mode).IsResolved() {
			unresolved.Add(packageName)
		}
	}
}

// dirname is path.dirname: a drive or filesystem root is its own parent.
func dirname(target string) string {
	parent := path.Dir(target)
	if len(target) >= 2 && target[1] == ':' && len(parent) == 2 {
		return parent + "/"
	}
	if len(target) == 3 && target[1] == ':' && target[2] == '/' {
		return target
	}
	return parent
}

// manifestDependencyNames is `DEPENDENCY_FIELDS.flatMap((field) => Object.keys(manifest?.[field] ?? {}))` for the
// package.json at `file`: the dependency names in the order Object.keys lists them. A missing or unparsable file names
// none (readManifest catches what it throws).
func manifestDependencyNames(fileSystem vfs.FS, file string) []string {
	content, ok := fileSystem.ReadFile(file)
	if !ok {
		return nil
	}
	manifest, err := jskit.JSONParse(strings.TrimPrefix(content, "\uFEFF"))
	if err != nil {
		return nil
	}
	// A manifest that is not an object has no such fields (`"text"?.dependencies` is undefined).
	object, isObject := manifest.(*jskit.Map[string, any])
	if !isObject {
		return nil
	}
	var names []string
	for _, field := range dependencyFields {
		value, _ := object.Get(field)
		names = append(names, objectKeys(value)...)
	}
	return names
}

// objectKeys is Object.keys(value ?? {}) for a parsed JSON value.
func objectKeys(value any) []string {
	switch typed := value.(type) {
	case *jskit.Map[string, any]:
		return typed.Keys()
	case []any:
		return indexKeys(len(typed))
	case string:
		return indexKeys(jskit.Length(typed))
	}
	return nil
}

func indexKeys(count int) []string {
	keys := make([]string, 0, count)
	for index := 0; index < count; index++ {
		keys = append(keys, strconv.Itoa(index))
	}
	return keys
}

func isInstalled(fileSystem vfs.FS, packageName string, directory string) bool {
	for current := directory; ; current = dirname(current) {
		if sharedcore.SafeExists(fileSystem, path.Join(current, "node_modules", packageName, "package.json")) {
			return true
		}
		parent := dirname(current)
		if parent == current || sharedcore.IsTempRoot(fileSystem, current) {
			return false
		}
	}
}

// collectUninstalledDependencies adds the supported packages that the package around `directory` depends on, directly
// or through a workspace package of the same repository (a wrapper such as `@org/prisma`), but that are not
// installed. Such a client often reaches the scanned code only through the wrapper, so no import of it is seen.
func collectUninstalledDependencies(
	fileSystem vfs.FS,
	directory string,
	workspacePackages map[string]string,
	uninstalled *jskit.Set[string],
	visited *jskit.Set[string],
) {
	packageDirectory := path.Clean(system.NormalizeSlashes(directory))
	for !sharedcore.SafeExists(fileSystem, path.Join(packageDirectory, "package.json")) {
		parent := dirname(packageDirectory)
		if parent == packageDirectory || sharedcore.IsTempRoot(fileSystem, packageDirectory) {
			return
		}
		packageDirectory = parent
	}
	pending := []string{packageDirectory}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited.Has(current) {
			continue
		}
		visited.Add(current)
		for _, name := range manifestDependencyNames(fileSystem, path.Join(current, "package.json")) {
			if workspaceDirectory := workspacePackages[name]; workspaceDirectory != "" {
				pending = append(pending, workspaceDirectory)
			} else if isTypeResolvedPackage(name) && !isInstalled(fileSystem, name, current) {
				uninstalled.Add(name)
			}
		}
	}
}

// Receivers of these ORMs are also recognised from the project's own model declarations (entities, Mongoose models,
// Sequelize models, Drizzle tables), at reduced precision.
var sourceModelPackages = map[string]bool{"mongoose": true, "sequelize": true, "sequelize-typescript": true, "drizzle-orm": true}

// TypeORM receivers are also recognised from their declarations (`Repository<T>`), so its checks still run.
var declarationRecognisedPackages = map[string]bool{"typeorm": true, "@n8n/typeorm": true}

// Driver clients are also recognised where the source builds or annotates them from a verified import (`new Pool()`,
// `createClient()`, `knex(config)`).
var constructionRecognisedPackages = map[string]bool{"pg": true, "ioredis": true, "redis": true, "knex": true, "kysely": true}

// Prisma delegates are still recognised from schema.prisma model names and the client's variable name.
const prismaOutcome = "its checks run with reduced precision from schema.prisma model names until `npm install` and `prisma generate`"

func missingOutcome(packageName string) string {
	if packageName == "@prisma/client" {
		return prismaOutcome
	}
	if packageName == "mysql2" {
		return "its type-based checks need `npm install` and were skipped; source checks still run where supported"
	}
	if declarationRecognisedPackages[packageName] {
		return "its checks run with reduced precision from declarations until `npm install`"
	}
	if constructionRecognisedPackages[packageName] {
		return "its checks run with reduced precision from client construction in the source until `npm install`"
	}
	if sourceModelPackages[packageName] {
		return "its checks run with reduced precision from model definitions in the source until `npm install`"
	}
	return "its checks need `npm install` and were skipped"
}

func formatMissingPackagesNote(packageName string) string {
	if packageName == "@prisma/client" {
		return "Note: " + packageName + " is imported but not installed or its client is not generated; " + prismaOutcome + "."
	}
	return "Note: " + packageName + " is imported but not installed; " + missingOutcome(packageName) + "."
}

func formatUninstalledDependencyNote(packageName string) string {
	return "Note: " + packageName + " is a dependency but not installed; " + missingOutcome(packageName) + "."
}

// MissingPackageNotes: workspaceFor maps a directory to its workspace packages (name to directory).
func MissingPackageNotes(
	fileSystem vfs.FS,
	entries []model.ScanEntry,
	workspaceFor func(directory string) map[string]string,
	unresolved *jskit.Set[string],
) []string {
	notes := []string{}
	for _, packageName := range unresolved.Values() {
		notes = append(notes, formatMissingPackagesNote(packageName))
	}
	uninstalled := jskit.NewSet[string]()
	// A shared workspace dependency has the same manifest and resolution base for every consumer.
	visited := jskit.NewSet[string]()
	scopes := jskit.NewSet[string]()
	for _, entry := range entries {
		scopes.Add(scanEntryScope(entry))
	}
	for _, scope := range scopes.Values() {
		collectUninstalledDependencies(fileSystem, scope, workspaceFor(scope), uninstalled, visited)
	}
	for _, name := range uninstalled.Values() {
		if !unresolved.Has(name) {
			notes = append(notes, formatUninstalledDependencyNote(name))
		}
	}
	return notes
}

// OptionsWithFallbackJsx: without the inherited JSX setting, TypeScript can parse JSX roots but drops their JSX
// imports. `fileNames` and `options` are the fields of the parsed command line the TS reads.
func OptionsWithFallbackJsx(fileNames []string, options *core.CompilerOptions, missingBase bool) *core.CompilerOptions {
	// A zero Jsx is the unset `jsx` (JSON has no spelling for JsxEmit.None).
	if !missingBase || options.Jsx != core.JsxEmitNone || !anyJsxFile(fileNames) {
		return options
	}
	withJsx := options.Clone()
	withJsx.Jsx = core.JsxEmitPreserve
	return withJsx
}

// anyJsxFile is `fileNames.some((file) => /\.[jt]sx$/i.test(file))`.
func anyJsxFile(fileNames []string) bool {
	for _, file := range fileNames {
		lower := strings.ToLower(file)
		if strings.HasSuffix(lower, ".jsx") || strings.HasSuffix(lower, ".tsx") {
			return true
		}
	}
	return false
}

// scanEntryScope is `scope ?? path.dirname(config)` of a scan entry.
func scanEntryScope(entry model.ScanEntry) string {
	if entry.Scope != "" {
		return entry.Scope
	}
	return dirname(system.NormalizeSlashes(entry.Config))
}
