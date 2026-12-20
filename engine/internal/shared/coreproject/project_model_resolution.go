// Port of lib/security/project-model-resolution.ts.
//
// Ties the functions `security.models` declares to the code that uses them. A use matches through
// the type checker: the import it came from, the file that import resolves to, or the declaration
// its symbol leads to, so aliases, namespace imports and re-exports all reach the same declaration.
// A name alone never matches.
package coreproject

import (
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// DeclaredTarget is the TS interface DeclaredTarget: a declaration of any group; `kinds`, `argument` and `safeWhen`
// exist only where the group has them. Argument and SafeWhen are nil when undefined.
type DeclaredTarget struct {
	model.SinkModelTarget
	Kinds    []model.SinkKind
	Argument *int
	SafeWhen *model.ValidatorResult
}

// DeclaredModel is the TS interface DeclaredModel.
type DeclaredModel struct {
	Group  authcryptoplaintext.ModelGroup
	Target DeclaredTarget
	// Name is `module#export` or `module#export.method`, as the config names it.
	Name string
	// ConfigPath is where the config declares it, such as `security.models.sanitizers[0]`.
	ConfigPath string
}

// ProjectModels is the TS interface ProjectModels.
type ProjectModels interface {
	Has(group authcryptoplaintext.ModelGroup) bool
	// DeclaredAt lists the declarations of `group` that `reference`, a callee or a passed value, stands for.
	DeclaredAt(reference *ast.Node, group authcryptoplaintext.ModelGroup) []DeclaredModel
	// Needles is text one of which a file must contain to use a declaration of `group`.
	Needles(group authcryptoplaintext.ModelGroup) []string
}

// Barrels re-exporting barrels deeper than this are not followed; the declaration can name the
// defining file instead.
const maxReExportDepth = 4

var sourceExtension = jsre.MustCompile(`(?:\.d)?\.[cm]?[jt]sx?$`, "")
var installedPackage = jsre.MustCompile(`[/\\]node_modules[/\\]((?:@[^/\\]+[/\\])?[^/\\]+)`, "g")
var trailingIndex = jsre.MustCompile(`/index$`, "")

// A project file by its path without extension or `/index`, so `./src/urls`, `./src/urls.ts` and
// `./src/urls/index.ts` name the same module.
func projectModuleKey(fileName string) string {
	modulePath := system.NormalizeSlashes(tspath.GetNormalizedAbsolutePath(fileName, ""))
	modulePath = sourceExtension.Replace(modulePath, func(*jsre.Match) string { return "" })
	modulePath = trailingIndex.Replace(modulePath, func(*jsre.Match) string { return "" })
	if runtime.GOOS == "windows" {
		return "file:" + jskit.ToLowerCase(modulePath)
	}
	return "file:" + modulePath
}

// Where a declaration lives: its package when installed, otherwise its project file.
func homeOf(sourceFile *ast.SourceFile) string {
	packages := installedPackage.All(sourceFile.FileName())
	if len(packages) == 0 {
		return projectModuleKey(sourceFile.FileName())
	}
	innermost := packages[len(packages)-1].Groups[1]
	return securitybindings.ModuleName(system.NormalizeSlashes(innermost))
}

// identityKey: member is "" for undefined.
func identityKey(home string, name string, member string) string {
	var memberValue any
	if member != "" {
		memberValue = member
	}
	return jskit.JSONStringify([]any{home, name, memberValue})
}

func hasModifier(node *ast.Node, kind ast.Kind) bool {
	return ast.CanHaveModifiers(node) && slices.ContainsFunc(node.ModifierNodes(), func(modifier *ast.Node) bool {
		return modifier.Kind == kind
	})
}

// staticName is the text of an identifier or string literal name; ok is false for undefined.
func staticName(name *ast.Node) (text string, ok bool) {
	if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
		return name.Text(), true
	}
	return "", false
}

// The class, interface, type alias or `const` object a member belongs to; ok is false for undefined.
func ownerName(owner *ast.Node) (name string, ok bool) {
	if ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner) {
		if owner.Name() == nil {
			return "", false
		}
		return owner.Name().Text(), true
	}
	if ast.IsTypeLiteralNode(owner) {
		if ast.IsTypeAliasDeclaration(owner.Parent) {
			return owner.Parent.Name().Text(), true
		}
		return "", false
	}
	if !ast.IsObjectLiteralExpression(owner) && !ast.IsClassExpression(owner) {
		return "", false
	}
	value := owner
	for ast.IsOuterExpression(value.Parent, ast.OEKAll) {
		value = value.Parent
	}
	variable := value.Parent
	if ast.IsVariableDeclaration(variable) && variable.Initializer() == value {
		return staticName(variable.Name())
	}
	return "", false
}

func memberNameOf(declaration *ast.Node) (name string, ok bool) {
	if ast.IsMethodDeclaration(declaration) ||
		ast.IsMethodSignatureDeclaration(declaration) ||
		ast.IsPropertyDeclaration(declaration) ||
		ast.IsPropertySignatureDeclaration(declaration) ||
		ast.IsPropertyAssignment(declaration) ||
		ast.IsShorthandPropertyAssignment(declaration) {
		return staticName(declaration.Name())
	}
	return "", false
}

// Whether `statement` is one its module exports under `name`. A same-named function, class or
// variable inside another function, or one the module keeps to itself, is not the declared export.
// A top-level declaration in a declaration file counts as exported: an `export =` file and an ambient
// module export what they declare, and such a file has no function bodies to shadow a name in.
func exportedAs(statement *ast.Node, name string) bool {
	container := statement.Parent
	if !ast.IsSourceFile(container) && !ast.IsModuleBlock(container) {
		return false
	}
	if ast.GetSourceFileOfNode(statement).IsDeclarationFile {
		return true
	}
	isDefault := hasModifier(statement, ast.KindDefaultKeyword)
	if hasModifier(statement, ast.KindExportKeyword) && isDefault == (name == "default") {
		return true
	}
	return ast.IsSourceFile(container) && name != "default" && listedExport(container.AsSourceFile(), name)
}

// `export { check }` in the declaring file, under the same name.
func listedExport(file *ast.SourceFile, name string) bool {
	return slices.ContainsFunc(tsx.Statements(file.AsNode()), func(statement *ast.Node) bool {
		if !ast.IsExportDeclaration(statement) ||
			statement.ModuleSpecifier() != nil ||
			statement.IsTypeOnly() {
			return false
		}
		exportClause := statement.AsExportDeclaration().ExportClause
		if exportClause == nil || !ast.IsNamedExports(exportClause) {
			return false
		}
		return slices.ContainsFunc(exportClause.Elements(), func(element *ast.Node) bool {
			return element.Name().Text() == name && element.PropertyNameOrName().Text() == name
		})
	})
}

// The statement that declares an owner `ownerName` names: the class or interface, the type alias, or
// the variable statement of a `const` object.
func ownerStatement(owner *ast.Node) *ast.Node {
	if ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner) {
		return owner
	}
	if ast.IsTypeLiteralNode(owner) {
		return owner.Parent
	}
	variable := tsx.FindAncestor(owner, ast.IsVariableDeclaration)
	if variable != nil && ast.IsVariableDeclarationList(variable.Parent) {
		return variable.Parent.Parent
	}
	return nil
}

// declaredName is one `[name: string, member?: string]` of declaredNames; Member is "" for undefined.
type declaredName struct {
	Name   string
	Member string
}

// The names a declaration can be declared under: `[export]` or `[owner, method]`.
func declaredNames(declaration *ast.Node) []declaredName {
	if ast.IsExportAssignment(declaration) {
		if ast.IsSourceFile(declaration.Parent) || ast.IsModuleBlock(declaration.Parent) {
			return []declaredName{{Name: "default"}}
		}
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) || ast.IsClassDeclaration(declaration) {
		var names []declaredName
		if declaration.Name() != nil && exportedAs(declaration, declaration.Name().Text()) {
			names = append(names, declaredName{Name: declaration.Name().Text()})
		}
		if hasModifier(declaration, ast.KindDefaultKeyword) && exportedAs(declaration, "default") {
			names = append(names, declaredName{Name: "default"})
		}
		return names
	}
	if ast.IsVariableDeclaration(declaration) {
		name, hasName := staticName(declaration.Name())
		var statement *ast.Node
		if ast.IsVariableDeclarationList(declaration.Parent) {
			statement = declaration.Parent.Parent
		}
		if hasName && name != "" && statement != nil && exportedAs(statement, name) {
			return []declaredName{{Name: name}}
		}
		return nil
	}
	member, hasMember := memberNameOf(declaration)
	if !hasMember || member == "" {
		return nil
	}
	owner, hasOwner := ownerName(declaration.Parent)
	if !hasOwner || owner == "" {
		return nil
	}
	statement := ownerStatement(declaration.Parent)
	if statement != nil && exportedAs(statement, owner) {
		return []declaredName{{Name: owner, Member: member}}
	}
	return nil
}

// importSite is the TS interface ImportSite.
type importSite struct {
	specifier *ast.Node
	exported  string
}

// `check` in `import { check } from './urls'`, `urls.check` after `import * as urls`, or a default
// import: the module specifier node and the export the reference stands for. Nil stands for undefined.
func importSiteOf(reference *ast.Node, typeChecker *checker.Checker) *importSite {
	root := reference
	if ast.IsPropertyAccessExpression(reference) {
		root = securitybindings.StripExpression(reference.Expression())
	}
	if !ast.IsIdentifier(root) {
		return nil
	}
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(root))
	if declaration == nil {
		return nil
	}
	if ast.IsNamespaceImport(declaration) {
		clause := declaration.Parent
		if !ast.IsPropertyAccessExpression(reference) || clause.IsTypeOnly() {
			return nil
		}
		return &importSite{specifier: clause.Parent.ModuleSpecifier(), exported: reference.Name().Text()}
	}
	if ast.IsPropertyAccessExpression(reference) {
		return nil
	}
	if ast.IsImportSpecifier(declaration) {
		clause := declaration.Parent.Parent
		if declaration.IsTypeOnly() || clause.IsTypeOnly() {
			return nil
		}
		return &importSite{
			specifier: clause.Parent.ModuleSpecifier(),
			exported:  declaration.PropertyNameOrName().Text(),
		}
	}
	if ast.IsImportClause(declaration) && !declaration.IsTypeOnly() {
		return &importSite{specifier: declaration.Parent.ModuleSpecifier(), exported: "default"}
	}
	return nil
}

// The file a module specifier resolves to: the checker gives the module's symbol, whose declaration
// is the source file. Nil for a package that is not installed.
func resolvedModule(specifier *ast.Node, typeChecker *checker.Checker) *ast.SourceFile {
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(specifier))
	if declaration != nil && ast.IsSourceFile(declaration) {
		return declaration.AsSourceFile()
	}
	return nil
}

func exportsLocally(file *ast.SourceFile, exported string) bool {
	return slices.ContainsFunc(tsx.Statements(file.AsNode()), func(statement *ast.Node) bool {
		if ast.IsExportDeclaration(statement) {
			exportClause := statement.AsExportDeclaration().ExportClause
			return statement.ModuleSpecifier() == nil &&
				exportClause != nil &&
				ast.IsNamedExports(exportClause) &&
				slices.ContainsFunc(exportClause.Elements(), func(element *ast.Node) bool {
					return element.Name().Text() == exported
				})
		}
		if !hasModifier(statement, ast.KindExportKeyword) {
			return false
		}
		if ast.IsVariableStatement(statement) {
			return slices.ContainsFunc(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, func(declaration *ast.Node) bool {
				name, ok := staticName(declaration.Name())
				return ok && name == exported
			})
		}
		return (ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement)) &&
			statement.Name() != nil && statement.Name().Text() == exported
	})
}

// origin is one `[home: string, name: string]` of reExportedFrom.
type origin struct {
	home string
	name string
}

// A declaration may name a barrel: `export { check } from './urls'` and `export * from './urls'`
// lead to the file that defines the export, which is where a use's symbol resolves to. depth is 0 for the first call.
func reExportedFrom(file *ast.SourceFile, exported string, typeChecker *checker.Checker, depth int) []origin {
	if depth >= maxReExportDepth {
		return nil
	}
	var named []origin
	var starred [][]origin
	for _, statement := range tsx.Statements(file.AsNode()) {
		if !ast.IsExportDeclaration(statement) || statement.ModuleSpecifier() == nil || statement.IsTypeOnly() {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		var element *ast.Node
		if clause != nil && ast.IsNamedExports(clause) {
			for _, candidate := range clause.Elements() {
				if candidate.Name().Text() == exported && !candidate.IsTypeOnly() {
					element = candidate
					break
				}
			}
		}
		// `export * as group from` exports a namespace, not the names inside it.
		if clause != nil && element == nil {
			continue
		}
		original := exported
		if element != nil {
			original = element.PropertyNameOrName().Text()
		}
		if element == nil && exported == "default" {
			continue
		}
		target := resolvedModule(statement.ModuleSpecifier(), typeChecker)
		if target == nil {
			continue
		}
		var origins []origin
		if element != nil || exportsLocally(target, original) {
			origins = append(origins, origin{home: homeOf(target), name: original})
		}
		origins = append(origins, reExportedFrom(target, original, typeChecker, depth+1)...)
		if element != nil {
			named = append(named, origins...)
		} else if len(origins) > 0 {
			starred = append(starred, origins)
		}
	}
	// An export the file names itself, declared there or re-exported by name, hides `export *`; a name
	// two `export *` statements both provide is ambiguous, and the module exports neither.
	if len(named) > 0 || exportsLocally(file, exported) {
		return named
	}
	if len(starred) == 1 {
		return starred[0]
	}
	return nil
}

// ProjectSources is projectSources.
func ProjectSources(program *compiler.Program) []*ast.SourceFile {
	var sources []*ast.SourceFile
	for _, source := range program.GetSourceFiles() {
		if queryloopsguard.IsProjectSource(source) {
			sources = append(sources, source)
		}
	}
	return sources
}

// `./src/urls/index.ts` -> `urls`: the part of a module path an import of it always spells.
func moduleBaseName(module string) string {
	segments := strings.Split(sourceExtension.Replace(module, func(*jsre.Match) string { return "" }), "/")
	if segments[len(segments)-1] == "index" {
		segments = segments[:len(segments)-1]
	}
	if len(segments) == 0 {
		return module
	}
	return segments[len(segments)-1]
}

func describe(target DeclaredTarget) string {
	method := ""
	if target.Method != "" {
		method = "." + target.Method
	}
	return target.Module + "#" + target.Export + method
}

// declaredTargets is `declared[group] ?? []` as DeclaredTargets.
func declaredTargets(declared model.SecurityModels, group authcryptoplaintext.ModelGroup) []DeclaredTarget {
	var targets []DeclaredTarget
	switch group {
	case authcryptoplaintext.ModelGroupSanitizers:
		for _, sanitizer := range declared.Sanitizers {
			targets = append(targets, DeclaredTarget{SinkModelTarget: sanitizer.SinkModelTarget, Kinds: sanitizer.Kinds})
		}
	case authcryptoplaintext.ModelGroupValidators:
		for _, validator := range declared.Validators {
			targets = append(targets, DeclaredTarget{
				SinkModelTarget: validator.SinkModelTarget,
				Kinds:           validator.Kinds,
				Argument:        validator.Argument,
				SafeWhen:        validator.SafeWhen,
			})
		}
	case authcryptoplaintext.ModelGroupRateLimiters:
		targets = targetsOf(declared.RateLimiters)
	case authcryptoplaintext.ModelGroupCsrfProtections:
		targets = targetsOf(declared.CsrfProtections)
	case authcryptoplaintext.ModelGroupAuthChecks:
		targets = targetsOf(declared.AuthChecks)
	}
	return targets
}

func targetsOf(declared []model.SinkModelTarget) []DeclaredTarget {
	targets := make([]DeclaredTarget, len(declared))
	for index, target := range declared {
		targets[index] = DeclaredTarget{SinkModelTarget: target}
	}
	return targets
}

// projectModels implements ProjectModels over the closures of CreateProjectModels, like the object literal it returns
// in the TypeScript.
type projectModels struct {
	has        func(group authcryptoplaintext.ModelGroup) bool
	declaredAt func(reference *ast.Node, group authcryptoplaintext.ModelGroup) []DeclaredModel
	needles    func(group authcryptoplaintext.ModelGroup) []string
}

func (models projectModels) Has(group authcryptoplaintext.ModelGroup) bool {
	return models.has(group)
}

func (models projectModels) DeclaredAt(reference *ast.Node, group authcryptoplaintext.ModelGroup) []DeclaredModel {
	return models.declaredAt(reference, group)
}

func (models projectModels) Needles(group authcryptoplaintext.ModelGroup) []string {
	return models.needles(group)
}

// CreateProjectModels is createProjectModels. The checker is the one the engine runs the program's job with.
func CreateProjectModels(program *compiler.Program, declared model.SecurityModels, root string) ProjectModels {
	typeChecker := rule.ProgramOf(program).Checker
	entries := map[authcryptoplaintext.ModelGroup][]*DeclaredModel{}
	for _, group := range authcryptoplaintext.ModelGroups() {
		targets := declaredTargets(declared, group)
		models := make([]*DeclaredModel, len(targets))
		for index, target := range targets {
			models[index] = &DeclaredModel{
				Group:      group,
				Target:     target,
				Name:       describe(target),
				ConfigPath: "security.models." + string(group) + "[" + jskit.NumberToString(float64(index)) + "]",
			}
		}
		if len(models) > 0 {
			entries[group] = models
		}
	}

	var sourcesByModule map[string]*ast.SourceFile
	projectFile := func(moduleKey string) *ast.SourceFile {
		if sourcesByModule == nil {
			sourcesByModule = map[string]*ast.SourceFile{}
			for _, source := range ProjectSources(program) {
				sourcesByModule[projectModuleKey(source.FileName())] = source
			}
		}
		return sourcesByModule[moduleKey]
	}

	// Built on first use: following a barrel's re-exports needs the program's files.
	indexes := map[authcryptoplaintext.ModelGroup]map[string][]*DeclaredModel{}
	indexOf := func(group authcryptoplaintext.ModelGroup) map[string][]*DeclaredModel {
		models, ok := entries[group]
		if !ok {
			return nil
		}
		if index, built := indexes[group]; built {
			return index
		}
		index := map[string][]*DeclaredModel{}
		for _, declaredModel := range models {
			module, exported, method := declaredModel.Target.Module, declaredModel.Target.Export, declaredModel.Target.Method
			var home string
			var barrel *ast.SourceFile
			if authcryptoplaintext.IsProjectPath(module) {
				home = projectModuleKey(tspath.GetNormalizedAbsolutePath(module, root))
				barrel = projectFile(home)
			} else {
				home = securitybindings.ModuleName(module)
			}
			homes := []origin{{home: home, name: exported}}
			if barrel != nil {
				homes = append(homes, reExportedFrom(barrel, exported, typeChecker, 0)...)
			}
			for _, candidate := range homes {
				key := identityKey(candidate.home, candidate.name, method)
				index[key] = append(index[key], declaredModel)
			}
		}
		indexes[group] = index
		return index
	}

	// The identities of the declaration a symbol leads to, through import aliases and re-exports.
	declarationKeys := func(name *ast.Node) []string {
		symbol := typeChecker.GetSymbolAtLocation(name)
		target := symbol
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			target = typeChecker.GetAliasedSymbol(symbol)
		}
		var keys []string
		if target == nil {
			return keys
		}
		for _, declaration := range target.Declarations {
			home := homeOf(ast.GetSourceFileOfNode(declaration))
			for _, declared := range declaredNames(declaration) {
				keys = append(keys, identityKey(home, declared.Name, declared.Member))
			}
		}
		return keys
	}

	// The identities of an imported value: the specifier as written, and the file it resolves to. member is "" for
	// undefined.
	importKeys := func(reference *ast.Node, member string) []string {
		var keys []string
		written := coresyntaxast.ImportedMember(reference, typeChecker)
		if written != nil && written.Exported != nil && *written.Exported != "" {
			keys = append(keys, identityKey(written.Module, *written.Exported, member))
		}
		site := importSiteOf(reference, typeChecker)
		if site == nil {
			return keys
		}
		if file := resolvedModule(site.specifier, typeChecker); file != nil {
			keys = append(keys, identityKey(homeOf(file), site.exported, member))
		}
		return keys
	}

	keysByReference := map[*ast.Node][]string{}
	keysOf := func(reference *ast.Node) []string {
		if cached, ok := keysByReference[reference]; ok {
			return cached
		}
		keys := []string{}
		if ast.IsIdentifier(reference) {
			keys = append(keys, importKeys(reference, "")...)
			keys = append(keys, declarationKeys(reference)...)
		}
		if ast.IsPropertyAccessExpression(reference) {
			owner := securitybindings.StripExpression(reference.Expression())
			method := reference.Name().Text()
			keys = append(keys, importKeys(reference, "")...)
			keys = append(keys, declarationKeys(reference.Name())...)
			// `Policy.allows(...)` on an imported class or object, and `this.policy.allows(...)` on a value
			// whose declared type is imported.
			if ast.IsIdentifier(owner) {
				keys = append(keys, importKeys(owner, method)...)
			}
			ownerType := securitybindings.DeclaredTypeImport(owner, typeChecker)
			if ownerType != nil && ownerType.Exported != nil && *ownerType.Exported != "" {
				keys = append(keys, identityKey(ownerType.Module, *ownerType.Exported, method))
			}
		}
		keysByReference[reference] = keys
		return keys
	}

	return projectModels{
		has: func(group authcryptoplaintext.ModelGroup) bool {
			_, ok := entries[group]
			return ok
		},
		declaredAt: func(reference *ast.Node, group authcryptoplaintext.ModelGroup) []DeclaredModel {
			index := indexOf(group)
			if index == nil {
				return nil
			}
			value := securitybindings.StripExpression(reference)
			if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
				return nil
			}
			var matched []*DeclaredModel
			for _, key := range keysOf(value) {
				for _, declaredModel := range index[key] {
					if !slices.Contains(matched, declaredModel) {
						matched = append(matched, declaredModel)
					}
				}
			}
			if len(matched) == 0 {
				return nil
			}
			declaredModels := make([]DeclaredModel, len(matched))
			for position, declaredModel := range matched {
				declaredModels[position] = *declaredModel
			}
			return declaredModels
		},
		needles: func(group authcryptoplaintext.ModelGroup) []string {
			needles := []string{}
			for _, declaredModel := range entries[group] {
				target := declaredModel.Target
				switch {
				case target.Method != "":
					needles = append(needles, target.Method)
				case target.Export == "default":
					// A default import is named by the importer, so only the module's own name is sure to appear.
					needles = append(needles, moduleBaseName(target.Module))
				default:
					needles = append(needles, target.Export)
				}
			}
			return needles
		},
	}
}
