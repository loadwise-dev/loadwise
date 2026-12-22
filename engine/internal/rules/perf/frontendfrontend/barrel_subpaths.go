package frontendfrontend

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var defaultSubpathPackages = jskit.NewSet("lodash", "lodash-es", "@mui/icons-material")

// realTarget is `realTarget(file)` of the TS read through the job file system, so the probe is recorded as an input of
// the outcome cache. The file system returns the path itself where it cannot resolve it.
func realTarget(fileSystem vfs.FS, file string) string {
	return fileSystem.Realpath(file)
}

// judgeManifest reads the directory's package.json. It decides the search when that manifest is unparsable or names a
// package, and matches when the package is name and declares itself free of side effects.
func judgeManifest(fileSystem vfs.FS, directory string, name string) (matches bool, decided bool) {
	text, readable := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !readable || text == "" {
		return false, false
	}
	var manifest any
	if err := json.Unmarshal([]byte(text), &manifest); err != nil {
		return false, true
	}
	record, isRecord := manifest.(map[string]any)
	if !isRecord {
		return false, false
	}
	manifestName, isString := record["name"].(string)
	if !isString {
		return false, false
	}
	sideEffects, isBoolean := record["sideEffects"].(bool)
	return manifestName == name && isBoolean && !sideEffects, true
}

// packageDirectory returns ok=false where the TS returns undefined.
func packageDirectory(fileSystem vfs.FS, filename string, name string) (string, bool) {
	for directory := tspath.GetDirectoryPath(filename); ; directory = tspath.GetDirectoryPath(directory) {
		if matches, decided := judgeManifest(fileSystem, directory, name); decided {
			if matches {
				return directory, true
			}
			return "", false
		}
		if tspath.GetDirectoryPath(directory) == directory {
			return "", false
		}
	}
}

func inPackage(fileSystem vfs.FS, root string, file string) bool {
	return system.IsPathInside(realTarget(fileSystem, root), realTarget(fileSystem, file))
}

// Every reported import proves its subpaths again, so an unchanged barrel is parsed once. The key is the text, not a
// timestamp, so a package rewritten within the clock's resolution between editor refreshes is still parsed again.
const maxParsedSources = 64

// parsedSource is the `{ text, source }` entry of parsedSources; source is nil when the parse failed.
type parsedSource struct {
	text   string
	source *ast.SourceFile
}

// parsedSources is the module-level Map of the TS, kept per program: one goroutine analyses a program.
var parsedSources = rule.NewKey[*jskit.Map[string, parsedSource]]("frontendfrontend.parsedSources")

// readSource returns nil where the TS returns undefined.
func readSource(context *rule.Context, filename string) *ast.SourceFile {
	text, readable := context.FS().ReadFile(filename)
	if !readable {
		return nil
	}
	cache := parsedSources.InProgram(context.Program, func() *jskit.Map[string, parsedSource] {
		return jskit.NewMap[string, parsedSource]()
	})
	cached, known := cache.Get(filename)
	if known && cached.text == text {
		return cached.source
	}
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: tspath.Path(filename)}, text, core.GetScriptKindFromFileName(filename))
	var source *ast.SourceFile
	if len(parsed.Diagnostics()) == 0 {
		source = parsed
	}
	cache.Set(filename, parsedSource{text: text, source: source})
	if cache.Len() > maxParsedSources {
		cache.Delete(cache.Keys()[0])
	}
	return source
}

func namedExportsInclude(clause *ast.Node, name string) bool {
	if clause == nil || !ast.IsNamedExports(clause) {
		return false
	}
	for _, element := range clause.Elements() {
		if element.Name().Text() == name {
			return true
		}
	}
	return false
}

func declaresIdentifier(statement *ast.Node, name string) bool {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name {
			return true
		}
	}
	return false
}

func hasExport(source *ast.SourceFile, name string) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) {
			if !statement.AsExportAssignment().IsExportEquals && name == "default" {
				return true
			}
			continue
		}
		if ast.IsExportDeclaration(statement) {
			if namedExportsInclude(statement.AsExportDeclaration().ExportClause, name) {
				return true
			}
			continue
		}
		modifiers := statement.Modifiers()
		if modifiers == nil || !hasModifierKind(modifiers.Nodes, ast.KindExportKeyword) {
			continue
		}
		if hasModifierKind(modifiers.Nodes, ast.KindDefaultKeyword) {
			if name == "default" {
				return true
			}
			continue
		}
		if ast.IsVariableStatement(statement) {
			if declaresIdentifier(statement, name) {
				return true
			}
			continue
		}
		if (ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement)) &&
			statement.Name() != nil && statement.Name().Text() == name {
			return true
		}
	}
	return false
}

func hasModifierKind(modifiers []*ast.Node, kind ast.Kind) bool {
	for _, modifier := range modifiers {
		if modifier.Kind == kind {
			return true
		}
	}
	return false
}

// barrelSubpathContext is the BarrelSubpathContext interface; resolve returns ok=false where the TS returns undefined.
type barrelSubpathContext struct {
	fileSystem      vfs.FS
	root            string
	name            string
	importSpecifier *ast.Node
	typeBarrel      *ast.SourceFile
	reexports       []*ast.Node
	resolve         func(specifier string, usage *ast.Node, runtime bool) (string, bool)
}

func explicitlyExportsName(entry *ast.Node, name string) bool {
	clause := entry.AsExportDeclaration().ExportClause
	if clause == nil || entry.AsExportDeclaration().IsTypeOnly {
		return false
	}
	if ast.IsNamespaceExport(clause) {
		return clause.Name().Text() == name
	}
	for _, element := range clause.Elements() {
		if !element.IsTypeOnly() && element.Name().Text() == name {
			return true
		}
	}
	return false
}

// exportsBinding is the `elements.some(...)` over `!isTypeOnly && name === imported && (propertyName ?? name) ===
// expectedExport` that effectiveRuntimeExport and verifiedSubpath share.
func exportsBinding(clause *ast.Node, imported string, expectedExport string) bool {
	for _, element := range clause.Elements() {
		if !element.IsTypeOnly() &&
			element.Name().Text() == imported &&
			element.PropertyNameOrName().Text() == expectedExport {
			return true
		}
	}
	return false
}

// effectiveRuntimeExport returns nil where the TS returns undefined.
func effectiveRuntimeExport(reexports []*ast.Node, imported string, expectedExport string) *ast.Node {
	var explicit []*ast.Node
	for _, entry := range reexports {
		if explicitlyExportsName(entry, imported) {
			explicit = append(explicit, entry)
		}
	}
	if len(explicit) > 0 {
		entry := explicit[0]
		clause := entry.AsExportDeclaration().ExportClause
		if len(explicit) != 1 || clause == nil || !ast.IsNamedExports(clause) {
			return nil
		}
		if exportsBinding(clause, imported, expectedExport) {
			return entry
		}
		return nil
	}
	if expectedExport != imported {
		return nil
	}
	// More than one star can supply an ambiguous binding. Direct named exports take precedence over all stars.
	var stars []*ast.Node
	for _, entry := range reexports {
		if !entry.AsExportDeclaration().IsTypeOnly && entry.AsExportDeclaration().ExportClause == nil {
			stars = append(stars, entry)
		}
	}
	if len(stars) == 1 {
		return stars[0]
	}
	return nil
}

// runtimeTargetForExport returns ok=false where the TS returns undefined.
func runtimeTargetForExport(context *barrelSubpathContext, imported string, expectedExport string) (string, bool) {
	entry := effectiveRuntimeExport(context.reexports, imported, expectedExport)
	if entry == nil {
		return "", false
	}
	exportDeclaration := entry.AsExportDeclaration()
	if exportDeclaration.ModuleSpecifier == nil || exportDeclaration.Attributes != nil || !ast.IsStringLiteral(exportDeclaration.ModuleSpecifier) {
		return "", false
	}
	target, resolved := context.resolve(exportDeclaration.ModuleSpecifier.Text(), exportDeclaration.ModuleSpecifier, true)
	if resolved {
		return realTarget(context.fileSystem, target), true
	}
	return "", false
}

// verifiedSubpath returns ok=false where the TS returns undefined.
func verifiedSubpath(programContext *rule.Context, context *barrelSubpathContext, imported string) (string, bool) {
	expectedExport := imported
	if defaultSubpathPackages.Has(context.name) {
		expectedExport = "default"
	}
	runtimeTarget, hasTarget := runtimeTargetForExport(context, imported, expectedExport)
	if !hasTarget || runtimeTarget == "" {
		return "", false
	}
	for _, candidate := range []string{context.name + "/" + imported, context.name + "/" + imported + ".js"} {
		typePath, hasTypePath := context.resolve(candidate, context.importSpecifier, false)
		runtimePath, hasRuntimePath := context.resolve(candidate, context.importSpecifier, true)
		if !hasTypePath || !hasRuntimePath || !inPackage(context.fileSystem, context.root, typePath) || !inPackage(context.fileSystem, context.root, runtimePath) {
			continue
		}
		if realTarget(context.fileSystem, runtimePath) != runtimeTarget {
			continue
		}
		runtimeSource := readSource(programContext, runtimePath)
		typeSource := runtimeSource
		if typePath != runtimePath {
			typeSource = readSource(programContext, typePath)
		}
		if runtimeSource == nil || typeSource == nil ||
			!hasExport(runtimeSource, expectedExport) || !hasExport(typeSource, expectedExport) {
			continue
		}
		// Only a direct named re-export proves that the public declarations share a binding.
		sameDeclaration := false
		for _, entry := range tsx.Statements(context.typeBarrel.AsNode()) {
			if !ast.IsExportDeclaration(entry) {
				continue
			}
			exportDeclaration := entry.AsExportDeclaration()
			if exportDeclaration.IsTypeOnly ||
				exportDeclaration.Attributes != nil ||
				exportDeclaration.ModuleSpecifier == nil ||
				!ast.IsStringLiteral(exportDeclaration.ModuleSpecifier) ||
				exportDeclaration.ExportClause == nil ||
				!ast.IsNamedExports(exportDeclaration.ExportClause) {
				continue
			}
			if !exportsBinding(exportDeclaration.ExportClause, imported, expectedExport) {
				continue
			}
			resolvedType, hasResolvedType := context.resolve(exportDeclaration.ModuleSpecifier.Text(), exportDeclaration.ModuleSpecifier, false)
			if hasResolvedType && resolvedType == typePath {
				sameDeclaration = true
				break
			}
		}
		if sameDeclaration {
			return candidate, true
		}
	}
	return "", false
}

// barrelResolutionHost is `bundled.sys` for the module resolver: the program's file system and working directory.
type barrelResolutionHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host barrelResolutionHost) FS() vfs.FS                  { return host.fileSystem }
func (host barrelResolutionHost) GetCurrentDirectory() string { return host.currentDirectory }

// importSyntaxAffectsModuleResolution of TypeScript's program.ts.
func importSyntaxAffectsModuleResolution(options *core.CompilerOptions) bool {
	moduleResolution := options.GetModuleResolutionKind()
	return (core.ModuleResolutionKindNode16 <= moduleResolution && moduleResolution <= core.ModuleResolutionKindNodeNext) ||
		options.GetResolvePackageJsonExports() || options.GetResolvePackageJsonImports()
}

// barrelFile is what getImpliedNodeFormatForFile and a program file's `packageJsonScope` say about one file.
type barrelFile struct {
	fileName          string
	impliedNodeFormat core.ResolutionMode
	// packageJsonScope is whether the file has a `packageJsonScope`; packageJsonType is that package's `type`.
	packageJsonScope bool
	packageJsonType  string
}

// impliedNodeFormatForFile is `getImpliedNodeFormatForFile(fileName, cache, sys, options)`: the package.json lookup
// only happens under node16 or nodenext resolution, or inside node_modules.
func impliedNodeFormatForFile(resolver *module.Resolver, fileName string, options *core.CompilerOptions) (format core.ResolutionMode, scopeFound bool, scopeType string) {
	moduleResolution := options.GetModuleResolutionKind()
	shouldLookupFromPackageJson := (core.ModuleResolutionKindNode16 <= moduleResolution && moduleResolution <= core.ModuleResolutionKindNodeNext) ||
		strings.Contains(fileName, "/node_modules/")
	if tspath.FileExtensionIsOneOf(fileName, []string{tspath.ExtensionDmts, tspath.ExtensionMts, tspath.ExtensionMjs}) {
		return core.ResolutionModeESM, false, ""
	}
	if tspath.FileExtensionIsOneOf(fileName, []string{tspath.ExtensionDcts, tspath.ExtensionCts, tspath.ExtensionCjs}) {
		return core.ResolutionModeCommonJS, false, ""
	}
	if !shouldLookupFromPackageJson ||
		!tspath.FileExtensionIsOneOf(fileName, []string{tspath.ExtensionDts, tspath.ExtensionTs, tspath.ExtensionTsx, tspath.ExtensionJs, tspath.ExtensionJsx}) {
		return core.ResolutionModeNone, false, ""
	}
	scope := resolver.GetPackageScopeForPath(tspath.GetDirectoryPath(fileName))
	if scope.Exists() {
		if value, hasType := scope.Contents.Type.GetValue(); hasType {
			scopeType = value
		}
	}
	if scopeType == "module" {
		return core.ResolutionModeESM, scope.Exists(), scopeType
	}
	return core.ResolutionModeCommonJS, scope.Exists(), scopeType
}

// getModeForUsageLocation of TypeScript 6.0.3 for a module specifier of an import or export declaration, the only
// usages proveBarrelSubpaths resolves. The import-type and `import()` branches cannot apply to those.
func getModeForUsageLocation(file barrelFile, usage *ast.Node, options *core.CompilerOptions) core.ResolutionMode {
	parent := usage.Parent
	if ast.IsImportDeclaration(parent) || ast.IsExportDeclaration(parent) {
		if ast.IsExclusivelyTypeOnlyImportOrExport(parent) {
			var attributes *ast.Node
			if ast.IsImportDeclaration(parent) {
				attributes = parent.AsImportDeclaration().Attributes
			} else {
				attributes = parent.AsExportDeclaration().Attributes
			}
			if override, hasOverride := attributes.GetResolutionModeOverride(); hasOverride {
				return override
			}
		}
	}
	if options != nil && importSyntaxAffectsModuleResolution(options) {
		return getEmitSyntaxForUsageLocationWorker(file, usage, options)
	}
	return core.ResolutionModeNone
}

func getEmitSyntaxForUsageLocationWorker(file barrelFile, usage *ast.Node, options *core.CompilerOptions) core.ResolutionMode {
	outermost := ast.WalkUpParenthesizedExpressions(usage.Parent)
	if (outermost != nil && outermost.Parent != nil && ast.IsImportEqualsDeclaration(outermost.Parent)) || ast.IsRequireCall(usage.Parent, false) {
		return core.ModuleKindCommonJS
	}
	metadata := ast.SourceFileMetaData{ImpliedNodeFormat: file.impliedNodeFormat}
	if file.packageJsonScope {
		metadata.PackageJsonType = file.packageJsonType
	}
	fileEmitMode := ast.GetEmitModuleFormatOfFileWorker(file.fileName, options, metadata)
	if ast.IsImportCall(outermost) {
		if ast.ShouldTransformImportCall(file.fileName, options, fileEmitMode) {
			return core.ModuleKindCommonJS
		}
		return core.ModuleKindESNext
	}
	if fileEmitMode == core.ModuleKindCommonJS {
		return core.ModuleKindCommonJS
	}
	if fileEmitMode.IsNonNodeESM() || fileEmitMode == core.ModuleKindPreserve {
		return core.ModuleKindESNext
	}
	return core.ResolutionModeNone
}

// proveBarrelSubpaths returns nil where the TS returns undefined; the result is the `Record<string, string>` of
// imported names to subpaths, in insertion order.
func proveBarrelSubpaths(programContext *rule.Context, declaration *ast.Node, options *core.CompilerOptions) *rule.Object {
	importDeclaration := declaration.AsImportDeclaration()
	if !ast.IsStringLiteral(importDeclaration.ModuleSpecifier) || importDeclaration.Attributes != nil {
		return nil
	}
	importSpecifier := importDeclaration.ModuleSpecifier
	name := importSpecifier.Text()
	if !defaultSubpathPackages.Has(name) && name != "date-fns" {
		return nil
	}
	clause := importDeclaration.ImportClause
	var bindings *ast.Node
	if clause != nil {
		bindings = clause.AsImportClause().NamedBindings
	}
	if bindings == nil || !ast.IsNamedImports(bindings) || clause.Name() != nil || clause.IsTypeOnly() {
		return nil
	}
	programFile := ast.GetSourceFileOfNode(declaration)
	runtimeOptions := options.Clone()
	runtimeOptions.AllowJs = core.TSTrue
	runtimeOptions.NoDtsResolution = core.TSTrue
	host := barrelResolutionHost{fileSystem: programContext.FS(), currentDirectory: programContext.Scan.CurrentDirectory}
	// A new proof reads the current package inventory, even when the editor reuses its program.
	runtimeResolver := module.NewResolver(host, runtimeOptions, "", "")
	typeResolver := module.NewResolver(host, options, "", "")
	resolve := func(specifier string, usage *ast.Node, runtime bool) (string, bool) {
		source := ast.GetSourceFileOfNode(usage)
		containing := source.FileName()
		settings := options
		resolver := typeResolver
		if runtime {
			settings = runtimeOptions
			resolver = runtimeResolver
		}
		impliedNodeFormat, scopeFound, scopeType := impliedNodeFormatForFile(resolver, containing, settings)
		// Only a file of the program carries a packageJsonScope; the barrels parsed here do not.
		usageFile := barrelFile{
			fileName:          containing,
			impliedNodeFormat: impliedNodeFormat,
			packageJsonScope:  source == programFile && scopeFound,
			packageJsonType:   scopeType,
		}
		mode := getModeForUsageLocation(usageFile, usage, settings)
		resolveMode := func(resolutionMode core.ResolutionMode) (string, bool) {
			resolved, _ := resolver.ResolveModuleName(specifier, containing, resolutionMode, nil)
			if resolved == nil || !resolved.IsResolved() {
				return "", false
			}
			return resolved.ResolvedFileName, true
		}
		resolved, isResolved := resolveMode(mode)
		// Standalone parses lack the compiler program's package scope. Do not rely on a differing
		// conditional target when that missing context could change the selected branch.
		if mode != core.ResolutionModeNone &&
			impliedNodeFormat != core.ResolutionModeNone &&
			mode != impliedNodeFormat &&
			!usageFile.packageJsonScope {
			alternative, isAlternativeResolved := resolveMode(impliedNodeFormat)
			if alternative != resolved || isAlternativeResolved != isResolved {
				return "", false
			}
		}
		return resolved, isResolved
	}
	runtime, hasRuntime := resolve(name, importSpecifier, true)
	if !hasRuntime {
		return nil
	}
	root, hasRoot := packageDirectory(programContext.FS(), runtime, name)
	if !hasRoot || root == "" || !inPackage(programContext.FS(), root, runtime) {
		return nil
	}
	barrel := readSource(programContext, runtime)
	if barrel == nil {
		return nil
	}
	typeBarrelPath, hasTypeBarrelPath := resolve(name, importSpecifier, false)
	if !hasTypeBarrelPath || !inPackage(programContext.FS(), root, typeBarrelPath) {
		return nil
	}
	typeBarrel := readSource(programContext, typeBarrelPath)
	if typeBarrel == nil {
		return nil
	}
	// An explicit package declaration of side-effect freedom is necessary. Still reject visible
	// initialization in the barrel itself and require that its re-export points at the same file.
	barrelStatements := tsx.Statements(barrel.AsNode())
	var reexports []*ast.Node
	for _, statement := range barrelStatements {
		if ast.IsExportDeclaration(statement) {
			reexports = append(reexports, statement)
		}
	}
	if len(reexports) != len(barrelStatements) {
		return nil
	}
	context := &barrelSubpathContext{fileSystem: programContext.FS(), root: root, name: name, importSpecifier: importSpecifier, typeBarrel: typeBarrel, reexports: reexports, resolve: resolve}
	destinations := rule.NewObject()
	for _, binding := range bindings.Elements() {
		if binding.IsTypeOnly() {
			continue
		}
		imported := binding.PropertyNameOrName()
		if !ast.IsIdentifier(imported) {
			return nil
		}
		subpath, hasSubpath := verifiedSubpath(programContext, context, imported.Text())
		if !hasSubpath || subpath == "" {
			return nil
		}
		destinations.Set(imported.Text(), subpath)
	}
	if len(destinations.Keys()) > 0 {
		return destinations
	}
	return nil
}
