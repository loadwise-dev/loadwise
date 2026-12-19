// Port of lib/performance/async/express-dependency.ts.
package perfmisc

import (
	"math"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// packageManifest is the parsed package.json; only objects have the fields the rules read. A JSON value of another
// shape reads as an empty manifest, as `manifest?.[field]?.express` does on TypeScript's side.
type packageManifest map[string]any

var dependencyFields = []string{"dependencies", "devDependencies", "peerDependencies"}

// readManifest returns nil where TypeScript returns undefined (a missing or unparsable file). A manifest that parses
// to a non-object stays non-nil but empty.
func readManifest(fileSystem vfs.FS, directory string) packageManifest {
	parsed, err := system.ParseJsonFile(fileSystem, joinPath(directory, "package.json"))
	if err != nil {
		return nil
	}
	if manifest, isObject := parsed.(map[string]any); isObject {
		return manifest
	}
	return packageManifest{}
}

func expressRange(manifest packageManifest) (string, bool) {
	for _, field := range dependencyFields {
		dependencies, isObject := manifest[field].(map[string]any)
		if !isObject {
			continue
		}
		if expressRange, isString := dependencies["express"].(string); isString {
			return expressRange, true
		}
	}
	return "", false
}

var majorPattern = jsre.MustCompile(`^[\^~=v]*\s*(\d+)(?:\.[\dxX*]+)*(?:-[\w-]+(?:\.[\w-]+)*)?$`, "")

// majorOf is the major version from a plain range such as `4.18.2`, `^4.18.2`, `~4` or `4.x`; anything else is
// unknown.
func majorOf(versionRange string) *int {
	match := majorPattern.Exec(jskit.Trim(versionRange))
	if match == nil {
		return nil
	}
	digits, _ := match.Group(1)
	major, err := strconv.Atoi(digits)
	if err != nil {
		major = math.MaxInt
	}
	return &major
}

// installedExpressMajor: a range such as `>=4 <6`, `workspace:*`, `catalog:` or `latest` names no major, but the
// installed package does.
func installedExpressMajor(fileSystem vfs.FS, fromDirectory string) *int {
	for directory := fromDirectory; ; directory = dirName(directory) {
		installed := readManifest(fileSystem, joinPath(joinPath(directory, "node_modules"), "express"))
		if version, isString := installed["version"].(string); isString {
			return majorOf(version)
		}
		if dirName(directory) == directory || sharedcore.IsTempRoot(fileSystem, directory) {
			return nil
		}
	}
}

var expressDependenciesByProgram = rule.NewKey[map[string]expressDependency]("perfmisc.expressDependenciesByProgram")

// expressDependency is the ExpressDependency interface of express-dependency.ts.
type expressDependency struct {
	Declared bool
	// Major is nil where TypeScript has undefined.
	Major *int
}

// ExpressDependency is expressDependency(program, fileName): whether the nearest package.json that lists express
// declares it, and the Express major that resolves to, cached per program and folder. The program is the rule.Program
// (its FS replaces the TypeScript file system reads).
func ExpressDependency(program *rule.Program, fileName string) expressDependency {
	dependencies := expressDependenciesByProgram.InProgram(program, func() map[string]expressDependency {
		return map[string]expressDependency{}
	})
	start := dirName(fileName)
	if known, ok := dependencies[start]; ok {
		return known
	}
	dependency := expressDependency{Declared: false}
	for directory := start; ; directory = dirName(directory) {
		if versionRange, found := expressRange(readManifest(program.FS, directory)); found {
			major := majorOf(versionRange)
			if major == nil {
				major = installedExpressMajor(program.FS, directory)
			}
			dependency = expressDependency{Declared: true, Major: major}
			break
		}
		if dirName(directory) == directory || sharedcore.IsTempRoot(program.FS, directory) {
			break
		}
	}
	dependencies[start] = dependency
	return dependency
}

const ASYNC_ERROR_PATCH = "express-async-errors"

// asyncPatchState is the per-program entry of asyncErrorPackagePrograms; Known tells an answered program from a new one.
type asyncPatchState struct {
	Known   bool
	Patched bool
}

var asyncErrorPackagePrograms = rule.NewKey[*asyncPatchState]("perfmisc.asyncErrorPackagePrograms")

func importsAsyncPatch(source *ast.SourceFile, program *rule.Program) bool {
	if !strings.Contains(source.Text(), ASYNC_ERROR_PATCH) {
		return false
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if importsAsyncPatchStatement(statement, program) {
			return true
		}
	}
	return false
}

// importsAsyncPatchStatement is the callback of `source.statements.some` in importsAsyncPatch.
func importsAsyncPatchStatement(statement *ast.Node, program *rule.Program) bool {
	if ast.IsImportDeclaration(statement) {
		declaration := statement.AsImportDeclaration()
		clause := declaration.ImportClause
		if clause != nil && clause.IsTypeOnly() {
			return false
		}
		if clause != nil && clause.Name() == nil && clause.AsImportClause().NamedBindings != nil && ast.IsNamedImports(clause.AsImportClause().NamedBindings) {
			names := clause.AsImportClause().NamedBindings.AsNamedImports().Elements.Nodes
			if len(names) > 0 && allTypeOnly(names) {
				return false
			}
		}
		return ast.IsStringLiteral(declaration.ModuleSpecifier) && declaration.ModuleSpecifier.Text() == ASYNC_ERROR_PATCH
	}
	if ast.IsExpressionStatement(statement) {
		return requiresAsyncPatch(tsx.Unreparse(statement.Expression()), program)
	}
	if !ast.IsVariableStatement(statement) {
		return false
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil && requiresAsyncPatch(initializer, program) {
			return true
		}
	}
	return false
}

func allTypeOnly(names []*ast.Node) bool {
	for _, name := range names {
		if !name.IsTypeOnly() {
			return false
		}
	}
	return true
}

// requiresAsyncPatch is `resolveRequiredModule(node, checker)?.module === ASYNC_ERROR_PATCH`.
func requiresAsyncPatch(node *ast.Node, program *rule.Program) bool {
	binding := coresyntaxast.ResolveRequiredModule(node, program.Checker)
	return binding != nil && binding.Module == ASYNC_ERROR_PATCH
}

// ProgramPatchesAsyncErrors: express-async-errors patches Express globally, so one import anywhere covers every
// handler.
func ProgramPatchesAsyncErrors(program *rule.Program, sourceFile *ast.SourceFile) bool {
	// The Go engine always has the program's source files, so the TypeScript branch for an adapter without them
	// (importsAsyncPatch on the one file) does not arise.
	state := asyncErrorPackagePrograms.InProgram(program, func() *asyncPatchState { return &asyncPatchState{} })
	if state.Known {
		return state.Patched
	}
	patched := false
	for _, source := range program.TS.GetSourceFiles() {
		if !source.IsDeclarationFile && !strings.Contains(strings.ReplaceAll(source.FileName(), "\\", "/"), "/node_modules/") &&
			importsAsyncPatch(source, program) {
			patched = true
			break
		}
	}
	state.Known, state.Patched = true, patched
	return patched
}

// dirName is path.dirname for slash-separated paths, with a Windows drive root.
func dirName(file string) string {
	trimmed := strings.TrimRight(file, "/")
	if trimmed == "" {
		if file == "" {
			return "."
		}
		return "/"
	}
	index := strings.LastIndexByte(trimmed, '/')
	switch {
	case index < 0:
		if len(trimmed) == 2 && trimmed[1] == ':' {
			return trimmed + "/"
		}
		return "."
	case index == 0:
		return "/"
	case strings.HasSuffix(trimmed[:index], ":") && index == 2:
		return trimmed[:index+1]
	}
	return trimmed[:index]
}

// joinPath is path.join(directory, name) for a plain entry name.
func joinPath(directory string, name string) string {
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}
