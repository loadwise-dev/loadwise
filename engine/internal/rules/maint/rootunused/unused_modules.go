package rootunused

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// wantedKind says which of the three things a WantedName is: a name, the namedExports symbol or the everything symbol.
type wantedKind int

const (
	wantedNamed wantedKind = iota
	wantedNamedExports
	wantedEverything
)

// wantedName is a name wanted from a module: one export, or every export. The TS uses a string and two symbols.
type wantedName struct {
	kind wantedKind
	name string
}

var (
	namedExports = wantedName{kind: wantedNamedExports}
	everything   = wantedName{kind: wantedEverything}
)

func named(name string) wantedName {
	return wantedName{kind: wantedNamed, name: name}
}

type pendingMark struct {
	file   string
	wanted wantedName
}

// usageIndex is the interface UsageIndex.
type usageIndex struct {
	reexportsByFile map[string][]model.ModuleReexport
	reexportsByName map[string]namedReexports
	thenReadsModule map[string]bool
	used            map[string]map[wantedName]bool
}

// WorkspaceResolver is the interface WorkspaceResolver. ResolveSpecifier returns ok false where the TS returns
// undefined.
type WorkspaceResolver struct {
	ResolveSpecifier      func(specifier string) (string, bool)
	IncompleteDirectories *jskit.Set[string]
}

type OperatorScripts = model.OperatorScripts

// UnusedModulesInput is the interface UnusedModulesInput. Optional functions and maps are nil when absent.
type UnusedModulesInput struct {
	Files                []string
	Usages               []model.ModuleUsage
	Declarations         []model.DeclarationUsage
	IsEntryPoint         func(file string) bool
	IsToolingFile        func(file string) bool
	FrameworkExports     map[string][]string
	WorkspacePackages    *jskit.Map[string, string]
	WorkspaceEntries     *jskit.Map[string, string]
	IsPrivateApplication func(file string) bool
	OperatorScripts      *OperatorScripts
	SiblingUsages        []model.ModuleImport
	// ImporterFiles use modules like Files do, but are not reported on; ImporterUsages matches them by position.
	ImporterFiles  []string
	ImporterUsages []model.ModuleUsage
	// UnreadableImporter names a file whose imports are unknown; empty when every importer was read.
	UnreadableImporter string
	// PackageReach is called at most once, when a dynamic load could be of any file or an import looks like a path from
	// a source folder. Without it that load reaches the whole project and that import stays unresolved.
	PackageReach func() PackageReach
}

// PackageReach says which package owns a file, whether code of one package can load files of another, and whether a
// package of the project declares the dependency that a module specifier starts with.
type PackageReach struct {
	PackageOf func(file string) string
	Loads     func(importer string, target string) bool
	Declares  func(specifier string) bool
	// Uses is whether a package has another one among its dependencies, or among theirs. It may be nil.
	Uses func(name string, used string) bool
	// OfLocalPackage is the path below a package that a manifest names by its folder, such as file:../common/dist. It
	// may be nil.
	OfLocalPackage func(specifier string) (string, bool)
}

// importBatch is the interface ImportBatch.
type importBatch struct {
	imports    []model.ModuleImport
	unresolved []model.UnresolvedImport
}

// MakePrivateFix is the interface MakePrivateFix, the `fix` of an unused-export finding. It serialises as the object
// the TS builds (changes, requiresReview, safety, requiresExplicitSelection when set, note). RequiresExplicitSelection
// is false where the TS leaves the key out.
type MakePrivateFix struct {
	Changes                   []model.FixChange
	RequiresReview            bool
	Safety                    model.FixSafety
	RequiresExplicitSelection bool
	Note                      string

	// listEntry is the entry listEntryFixes (a WeakMap keyed by fix in the TS) holds for this fix: the export behind
	// a fix that removes one name from a one-line `export { a, b, c }`. nil when the fix is not in that map.
	listEntry *model.ExportedName
}

// MarshalJSON writes the fix with its keys in the order of the TS object literal.
func (fix *MakePrivateFix) MarshalJSON() ([]byte, error) {
	changes := make([]any, len(fix.Changes))
	for index, change := range fix.Changes {
		changeObject := rule.NewObject()
		changeObject.Set("file", change.File).Set("line", change.Line).Set("before", change.Before).Set("after", change.After)
		changeObject.SetIf(change.Create, "create", true)
		changes[index] = changeObject
	}
	object := rule.NewObject()
	object.Set("changes", changes).Set("requiresReview", fix.RequiresReview).Set("safety", string(fix.Safety))
	object.SetIf(fix.RequiresExplicitSelection, "requiresExplicitSelection", true)
	object.Set("note", fix.Note)
	return object.MarshalJSON()
}

// RestoreListEntry gives a fix read back from a report the list entry ShareListRemovals groups it by: the entry of
// an `export { a, b }` list in sourceFile whose removal is the fix's edit. False when the fix removes none.
func RestoreListEntry(fix *MakePrivateFix, sourceFile *ast.SourceFile) bool {
	if fix == nil || len(fix.Changes) == 0 {
		return false
	}
	change := fix.Changes[0]
	namedList, listed := listEntryRemovedBy(sourceFile, change)
	if listed {
		fix.listEntry = &model.ExportedName{MakePrivate: &change, NamedList: &namedList}
	}
	return listed
}

// ShareListRemovals is shareListRemovals (exported by the TS module); selectedIds may be nil.
//
// Selected unused entries of one `export { a, b, c }` line share one edit that removes them all. Separate edits would
// each rewrite the whole line, so after one is applied the others no longer match it. Only the selected ids share it,
// so choosing one id still removes only that name. Without named IDs the unified interactive
// prompt can still decline individual entries, so keep explicit approvals separate.
func ShareListRemovals(findings []*rule.Finding, selectedIds *jskit.Set[string]) {
	groups := jskit.NewMap[string, []*MakePrivateFix]()
	for _, finding := range findings {
		fixValue, _ := finding.Get("fix")
		fix, isFix := fixValue.(*MakePrivateFix)
		if !isFix || fix.listEntry == nil {
			continue
		}
		exported := fix.listEntry
		if exported.MakePrivate == nil || exported.NamedList == nil {
			continue
		}
		if selectedIds == nil && fix.RequiresExplicitSelection {
			continue
		}
		if selectedIds != nil {
			idValue, hasId := finding.Get("id")
			id, isString := idValue.(string)
			if !hasId || !isString || !selectedIds.Has(id) {
				continue
			}
		}
		key := exported.MakePrivate.File + ":" + strconv.Itoa(exported.MakePrivate.Line) + ":" + strconv.Itoa(exported.NamedList.Spans[0][0])
		existing, _ := groups.Get(key)
		groups.Set(key, append(append([]*MakePrivateFix{}, existing...), fix))
	}
	for _, group := range groups.Values() {
		first := group[0].listEntry
		if len(group) < 2 || first.MakePrivate == nil || first.NamedList == nil {
			continue
		}
		removed := jskit.NewSet[int]()
		for _, fix := range group {
			removed.Add(fix.listEntry.NamedList.Index)
		}
		after, shared := WithoutListEntries(first.MakePrivate.Before, first.NamedList.Spans, removed)
		if !shared {
			continue
		}
		change := *first.MakePrivate
		change.After = after
		for _, fix := range group {
			fix.Changes = []model.FixChange{change}
		}
	}
}

func createUsageIndex(files []string, usages []model.ModuleUsage) *usageIndex {
	index := &usageIndex{
		reexportsByFile: map[string][]model.ModuleReexport{},
		thenReadsModule: map[string]bool{},
		used:            map[string]map[wantedName]bool{},
	}
	for position, file := range files {
		if exports := usages[position].Reexports; len(exports) > 0 {
			index.reexportsByFile[file] = exports
		} else {
			// A later entry for the same file supersedes earlier exports.
			delete(index.reexportsByFile, file)
		}
		if usages[position].ThenReadsModule {
			index.thenReadsModule[file] = true
		}
	}
	return index
}

func (index *usageIndex) mark(file string, wanted wantedName) {
	pending := []pendingMark{{file: file, wanted: wanted}}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		names, found := index.used[next.file]
		if !found {
			names = map[wantedName]bool{}
			index.used[next.file] = names
		}
		if names[everything] || names[next.wanted] {
			continue
		}
		names[next.wanted] = true
		// Using that `then` reads whichever exports it reaches through `this`.
		if next.wanted == named("then") && index.thenReadsModule[next.file] {
			pending = append(pending, pendingMark{file: next.file, wanted: everything})
		}
		reexports := index.reexportsByFile[next.file]
		if len(reexports) == 0 {
			continue
		}
		if len(names) == minIndexedLookups && next.wanted.kind == wantedNamed {
			index.indexNames(next.file, reexports)
		}
		if lookup, ok := index.reexportsByName[next.file]; ok && next.wanted.kind == wantedNamed {
			pending = lookup.queueNamed(next.wanted.name, pending)
			reexports = lookup.others
		}
		for _, reexport := range reexports {
			pending = queueReexportDependencies(next.wanted, reexport, pending)
		}
	}
}

// Copying and sorting large named lists pays off only for repeated lookups.
const minIndexedLookups = 32
const minIndexedPairs = 128

type namedReexport struct {
	source *model.ModuleReexport
	pair   *model.ReexportPair
}

type namedReexports struct {
	pairs  []namedReexport
	others []model.ModuleReexport
}

func (index *usageIndex) indexNames(file string, exports []model.ModuleReexport) {
	count := 0
	for _, item := range exports {
		count += len(item.Pairs)
	}
	if count < minIndexedPairs {
		return
	}
	lookup := namedReexports{pairs: make([]namedReexport, 0, count)}
	for position := range exports {
		item := &exports[position]
		if item.Pairs == nil {
			lookup.others = append(lookup.others, *item)
		}
		for i := range item.Pairs {
			lookup.pairs = append(lookup.pairs, namedReexport{source: item, pair: &item.Pairs[i]})
		}
	}
	slices.SortFunc(lookup.pairs, func(left, right namedReexport) int {
		return strings.Compare(left.pair.Exported, right.pair.Exported)
	})
	if index.reexportsByName == nil {
		index.reexportsByName = make(map[string]namedReexports)
	}
	index.reexportsByName[file] = lookup
}

func (lookup namedReexports) queueNamed(name string, pending []pendingMark) []pendingMark {
	position, _ := slices.BinarySearchFunc(lookup.pairs, name, func(entry namedReexport, target string) int {
		return strings.Compare(entry.pair.Exported, target)
	})
	for _, entry := range lookup.pairs[position:] {
		if entry.pair.Exported != name {
			break
		}
		pending = append(pending, pendingMark{file: entry.source.To, wanted: named(entry.pair.Local)})
	}
	return pending
}

func (index *usageIndex) markImport(item model.ModuleImport) {
	if item.Names.All {
		index.mark(item.To, everything)
		return
	}
	for _, name := range item.Names.Names {
		index.mark(item.To, named(name))
	}
}

func (index *usageIndex) markEverything(file string) {
	index.mark(file, everything)
}

func (index *usageIndex) isUsed(file string, name string) bool {
	names, found := index.used[file]
	return found && (names[everything] || names[named(name)] || (name != "default" && names[namedExports]))
}

// Follow each signature once from its consumers. Walking up from each type separately repeats
// the same work for every level of a chain and can recurse through an entire generated schema.
func (index *usageIndex) usedSignatures(file string, exports []model.ExportedName) map[string]bool {
	dependents := map[string][]string{}
	var pending []string
	for position := range exports {
		exported := &exports[position]
		for _, owner := range exported.ExposedBy {
			if index.isUsed(file, owner) {
				pending = append(pending, exported.Name)
				break
			}
			dependents[owner] = append(dependents[owner], exported.Name)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	used := map[string]bool{}
	for len(pending) > 0 {
		name := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !used[name] {
			used[name] = true
			pending = append(pending, dependents[name]...)
		}
	}
	return used
}

func queueReexportDependencies(wanted wantedName, reexport model.ModuleReexport, pending []pendingMark) []pendingMark {
	all := wanted == everything || wanted == namedExports
	if reexport.Pairs != nil {
		for _, pair := range reexport.Pairs {
			var needed bool
			if all {
				needed = wanted == everything || pair.Exported != "default"
			} else {
				needed = wanted == named(pair.Exported)
			}
			if needed {
				pending = append(pending, pendingMark{file: reexport.To, wanted: named(pair.Local)})
			}
		}
		return pending
	}
	if all {
		if reexport.Star {
			pending = append(pending, pendingMark{file: reexport.To, wanted: namedExports})
		} else if wanted == everything || reexport.Namespace != "default" {
			pending = append(pending, pendingMark{file: reexport.To, wanted: everything})
		}
	} else if reexport.Namespace != "" && wanted == named(reexport.Namespace) {
		pending = append(pending, pendingMark{file: reexport.To, wanted: everything})
	} else if reexport.Star && wanted != named("default") {
		pending = append(pending, pendingMark{file: reexport.To, wanted: wanted})
	}
	return pending
}

// sourceSuffixes is the empty suffix, then ...sourceFileExtensions, /index plus each of indexExtensions, with
// sourceFileExtensions = .ts .tsx .mts .cts .js .jsx .mjs .cjs. Directory indexes keep the long-standing .ts, .tsx, .js
// precedence ahead of the later-added extensions.
var sourceSuffixes = []string{
	"",
	".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs",
	"/index.ts", "/index.tsx", "/index.js", "/index.mts", "/index.cts", "/index.jsx", "/index.mjs", "/index.cjs",
}

// workspaceSource returns ok false where the TS returns undefined.
func workspaceSource(fileSet map[string]bool, directory string, subpath string) (string, bool) {
	var bases []string
	if subpath != "" {
		bases = []string{directory + "/" + subpath, directory + "/src/" + subpath}
	} else {
		bases = []string{directory + "/src/index", directory + "/index"}
	}
	for _, base := range bases {
		for _, suffix := range sourceSuffixes {
			candidate := base + suffix
			if fileSet[candidate] {
				return candidate, true
			}
		}
	}
	return "", false
}

// withoutScriptSuffix removes one trailing .js, .cjs or .mjs, as a replace of /\.[cm]?js$/ by the empty string does.
func withoutScriptSuffix(subpath string) string {
	for _, suffix := range []string{".js", ".cjs", ".mjs"} {
		if strings.HasSuffix(subpath, suffix) {
			return strings.TrimSuffix(subpath, suffix)
		}
	}
	return subpath
}

// sourceExtension is /\.[cm]?[jt]sx?$/: the extension of a source file name or of a relative import specifier. Go's
// regexp suffices: the pattern has only ASCII classes and an end anchor.
var sourceExtension = regexp.MustCompile(`\.[cm]?[jt]sx?$`)

type resolution struct {
	source string
	found  bool
}

// CreateWorkspaceResolver is createWorkspaceResolver; workspaceEntries may be nil.
//
// Finds the project file a workspace package name points at when TypeScript could not (dependencies
// not installed). Packages that are named but not found are collected, because usage inside them is
// then incomplete.
func CreateWorkspaceResolver(fileSet map[string]bool, workspacePackages *jskit.Map[string, string], workspaceEntries *jskit.Map[string, string]) WorkspaceResolver {
	incompleteDirectories := jskit.NewSet[string]()
	// Every consumer uses the same inventory. Reuse misses too, including external packages.
	resolutions := map[string]resolution{}
	var packageNames []string
	if workspacePackages != nil {
		packageNames = workspacePackages.Keys()
		slices.SortFunc(packageNames, func(left, right string) int { return len(right) - len(left) })
	}
	lookup := func(specifier string) (string, bool) {
		for _, name := range packageNames {
			if specifier != name && !strings.HasPrefix(specifier, name+"/") {
				continue
			}
			directory, _ := workspacePackages.Get(name)
			subpath := ""
			if len(specifier) > len(name) {
				subpath = withoutScriptSuffix(specifier[len(name)+1:])
			}
			source, found := workspaceSource(fileSet, directory, subpath)
			if !found {
				incompleteDirectories.Add(directory)
			}
			return source, found
		}
		return "", false
	}
	resolveSpecifier := func(specifier string) (string, bool) {
		if workspacePackages == nil || workspacePackages.Len() == 0 {
			return "", false
		}
		if workspaceEntries != nil {
			if declared, _ := workspaceEntries.Get(specifier); declared != "" && fileSet[declared] {
				return declared, true
			}
		}
		if _, known := resolutions[specifier]; !known {
			source, found := lookup(specifier)
			resolutions[specifier] = resolution{source: source, found: found}
		}
		cached := resolutions[specifier]
		return cached.source, cached.found
	}
	return WorkspaceResolver{ResolveSpecifier: resolveSpecifier, IncompleteDirectories: incompleteDirectories}
}

// reexportedNames is what a re-export takes from its source module.
func reexportedNames(item model.ModuleReexport) model.ImportedNames {
	if item.Pairs == nil {
		return model.ImportedNames{All: true}
	}
	locals := make([]string, len(item.Pairs))
	for position, pair := range item.Pairs {
		locals[position] = pair.Local
	}
	return model.ImportedNames{Names: locals}
}

func makePrivateFix(exported *model.ExportedName) *MakePrivateFix {
	note := "This declaration has local callers. Check external TypeScript consumers, runtime module lookups and test mocks before removing its export."
	if exported.ForwardsImportedType {
		note = "Removes the re-export and the type-only import that only it used. Check external TypeScript consumers before removing it."
	}
	return &MakePrivateFix{
		Changes:                   []model.FixChange{*exported.MakePrivate},
		RequiresReview:            true,
		Safety:                    model.FixSafetyUnsafe,
		RequiresExplicitSelection: exported.Runtime,
		Note:                      note,
	}
}

// attachFix offers the edit directly, or the recipe that lets the compiler verify it first.
func attachFix(finding *rule.Finding, fix *MakePrivateFix, needsCompiler bool) {
	if needsCompiler {
		finding.Set("suggestedRecipe", "verified-private-types")
		return
	}
	finding.Set("fix", fix)
}

// CheckUnusedModules is checkUnusedModules.
//
// Cross-file rules: an export nothing imports, and a source file nothing imports that is not an
// entry point.
func CheckUnusedModules(input UnusedModulesInput) []*rule.Finding {
	files, usages, declarations := input.Files, input.Usages, input.Declarations
	isEntryPoint, isToolingFile := input.IsEntryPoint, input.IsToolingFile
	operatorScripts := input.OperatorScripts
	importers := slices.Concat(files, input.ImporterFiles)
	importerUsages := slices.Concat(usages, input.ImporterUsages)
	index := createUsageIndex(importers, importerUsages)
	fileSet := make(map[string]bool, len(files))
	for _, file := range files {
		fileSet[file] = true
	}
	workspace := CreateWorkspaceResolver(fileSet, input.WorkspacePackages, input.WorkspaceEntries)
	packageDirectories := []string{}
	if input.WorkspacePackages != nil {
		packageDirectories = input.WorkspacePackages.Values()
	}
	// The pattern matching reads only the inputs and is often the slowest step, so it runs beside the marking pass.
	fileMatches := inBackground(func() []model.ModuleImport {
		return architecture.FileMatchImports(importers, importerUsages, packageDirectories)
	})
	referenced := map[string]bool{}
	markImports := func(batch importBatch) {
		for _, item := range batch.imports {
			referenced[item.To] = true
			index.markImport(item)
		}
		for _, unresolved := range batch.unresolved {
			to, resolved := workspace.ResolveSpecifier(unresolved.Specifier)
			if !resolved || to == "" {
				continue
			}
			referenced[to] = true
			index.markImport(model.ModuleImport{To: to, Names: unresolved.Names})
		}
	}
	unresolvedImports := newUnresolvedReach()
	isWorkspacePackage := func(specifier string) bool {
		_, resolved := workspace.ResolveSpecifier(specifier)
		return resolved
	}
	for position, file := range importers {
		usage := importerUsages[position]
		if (operatorScripts != nil && operatorScripts.Commands.Has(file)) ||
			(usage.ReportsCliFailure && operatorScripts != nil && operatorScripts.Mentions.Has(file)) {
			referenced[file] = true
		}
		if names := input.FrameworkExports[file]; names != nil && !usage.Executable {
			referenced[file] = true
			index.markImport(model.ModuleImport{To: file, Names: model.ImportedNames{Names: names}})
		} else if isEntryPoint(file) || usage.Executable {
			index.markEverything(file)
		}
		markImports(importBatch{imports: usage.Imports, unresolved: usage.Unresolved})
		if !isToolingFile(file) {
			unresolvedImports.add(file, usage.Unresolved, isWorkspacePackage)
		}
		for _, reexport := range usage.Reexports {
			referenced[reexport.To] = true
		}
	}
	// A literal import.meta.glob or require.context loads every file its pattern matches.
	markImports(importBatch{imports: fileMatches(), unresolved: nil})
	// Other workspace members import these files by package name, so what they import is used.
	markImports(importBatch{imports: input.SiblingUsages, unresolved: nil})
	if operatorScripts != nil {
		markImports(importBatch{imports: operatorScripts.RuntimeImports})
	}
	packages := input.PackageReach
	if packages != nil {
		packages = sync.OnceValue(input.PackageReach)
		markImports(importBatch{imports: sourceRootImports(importers, importerUsages, files, packages)})
		unresolvedImports.addNamedFolders(importers, importerUsages, files, packages)
	}
	// A declaration file's re-exports are consumed by whoever reads the declarations, so they use the
	// whole module.
	for _, usage := range declarations {
		markImports(importBatch{imports: usage.Imports, unresolved: usage.Unresolved})
		for _, reexport := range usage.Reexports {
			markImports(importBatch{imports: []model.ModuleImport{{To: reexport.To, Names: model.ImportedNames{All: true}}}, unresolved: nil})
		}
	}
	// A barrel is a consumer even if no local file imports the name from that barrel.
	exposed := createUsageIndex(importers, importerUsages)
	uncertainNames := map[wantedName]bool{}
	missingRuntimeFiles := map[wantedName]bool{}
	allUsages := make([]model.DeclarationUsage, 0, len(importerUsages)+len(declarations))
	for _, usage := range importerUsages {
		allUsages = append(allUsages, usage.DeclarationUsage)
	}
	allUsages = append(allUsages, declarations...)
	for _, usage := range allUsages {
		for _, specifier := range usage.UncertainRuntimeImports {
			if to, resolved := workspace.ResolveSpecifier(specifier); resolved && to != "" {
				exposed.markEverything(to)
			} else if strings.HasPrefix(specifier, ".") {
				// A missing build output such as dist/main.js might be this project's src/main.ts.
				// A relative literal can also refer to a directory's index. Keep both names public.
				basename := posixBasename(sourceExtension.ReplaceAllString(specifier, ""))
				missingRuntimeFiles[named(basename)] = true
				missingRuntimeFiles[named(basename+"/index")] = true
			} else {
				missingRuntimeFiles[everything] = true
			}
		}
		for _, item := range usage.Reexports {
			exposed.markImport(model.ModuleImport{To: item.To, Names: reexportedNames(item)})
		}
		markPotentialTypeConsumers(usage, workspace, exposed, uncertainNames)
	}

	dynamicSites := []dynamicSite{}
	for position, file := range importers {
		usage := &importerUsages[position]
		if len(usage.DynamicUnresolved)+len(usage.NamedLoads) == 0 {
			continue
		}
		isTool := isToolingFile(file)
		for _, site := range slices.Concat(usage.DynamicUnresolved, usage.NamedLoads) {
			// The paths of a tool say something only when they were read.
			if site.FileMatch == nil && (!isTool || site.Paths != nil) {
				dynamicSites = append(dynamicSites, dynamicSite{file: file, site: site, tool: isTool})
			}
		}
	}
	dynamicLoads := newDynamicReach(dynamicSites, &loadPlaces{files: files, workspaces: input.WorkspacePackages, packages: packages}, packages)

	// Code that runs cannot take a type, so a dynamic load says nothing about one.
	contextFor := func(file string, isType bool) (string, bool) {
		if input.UnreadableImporter != "" {
			return "The imports of " + input.UnreadableImporter + " could not be read, so usage may be missing.", true
		}
		if operatorScripts != nil && operatorScripts.ConfiguredBy[file] != "" {
			return "The configuration in " + operatorScripts.ConfiguredBy[file] + " refers to this file. Check whether it runs without an import.", true
		}
		if !isType {
			if site := dynamicLoads.of(file); site != nil {
				return site.reason(), true
			}
		}
		if missing, found := unresolvedImports.of(file); found {
			return architecture.UnresolvedReason(missing), true
		}
		for _, directory := range workspace.IncompleteDirectories.Values() {
			if strings.HasPrefix(file, directory+"/") {
				return "Other packages import this package by a name or path that could not be resolved, so usage may be missing.", true
			}
		}
		return "", false
	}

	type context struct {
		reason       string
		found, known bool
	}
	patterns := patternUses(importers, importerUsages, isToolingFile)
	findings := []*rule.Finding{}
	var unusedValues []*rule.Finding
	for position, file := range files {
		usage := &usages[position]
		frameworkEntry := input.FrameworkExports[file] != nil
		if (!frameworkEntry && isEntryPoint(file)) || usage.Executable || usage.ExportEquals || usage.Unparsed {
			continue
		}
		runtimeName := sourceExtension.ReplaceAllString(file, "")
		unknownRuntimeConsumer := missingRuntimeFiles[everything] ||
			missingRuntimeFiles[named(posixBasename(runtimeName))] ||
			missingRuntimeFiles[named(lastTwoSegments(runtimeName))]
		if !referenced[file] {
			contextualReason, hasContext := contextFor(file, usage.OnlyTypes)
			if missing, found := unresolvedImports.ofUnusedFile(file, usage.Exports); found && !hasContext {
				contextualReason, hasContext = architecture.UnresolvedReason(missing), true
			}
			if !hasContext {
				contextualReason, hasContext = reasonOfPattern(file, runtimeName, patterns, packages)
			}
			finding := rule.NewFinding(file, 1, 1, "unreferenced-file",
				"No scanned file imports this module. Check deployment commands, framework discovery and manual scripts before removing it. For a tool entry point, check its package.json or nest-cli.json configuration.")
			finding.SetIf(hasContext, "contextualReason", contextualReason)
			findings = append(findings, finding)
			continue
		}
		// All exports of a file have one of these two.
		var ofValues, ofTypes context
		contextOf := func(isType bool) (string, bool) {
			shared := &ofValues
			if isType {
				shared = &ofTypes
			}
			if !shared.known {
				shared.reason, shared.found = contextFor(file, isType)
				shared.known = true
			}
			return shared.reason, shared.found
		}
		reported := map[string]bool{}
		signatureNames := index.usedSignatures(file, usage.Exports)
		valueNames := map[string]bool{}
		for exportPosition := range usage.Exports {
			if !usage.Exports[exportPosition].TypeOnly {
				valueNames[usage.Exports[exportPosition].Name] = true
			}
		}
		for exportPosition := range usage.Exports {
			exported := &usage.Exports[exportPosition]
			if reported[exported.Name] || index.isUsed(file, exported.Name) {
				continue
			}
			contextualReason, hasContext := contextOf(exported.TypeOnly && !valueNames[exported.Name])
			missing, isMissing := unresolvedImports.ofNamedFolder(file, exported.Name)
			var fix *MakePrivateFix
			if exported.MakePrivate != nil &&
				!frameworkEntry &&
				!exported.GeneratedType &&
				!hasContext &&
				!isMissing &&
				!(exported.Runtime && unknownRuntimeConsumer) &&
				input.IsPrivateApplication != nil && input.IsPrivateApplication(file) &&
				!exposed.isUsed(file, exported.Name) &&
				!uncertainNames[everything] &&
				!uncertainNames[named(exported.Name)] {
				fix = makePrivateFix(exported)
			}
			// A signature type stays reported only where the compiler can prove that making it private is
			// safe.
			if fix == nil && signatureNames[exported.Name] {
				continue
			}
			reported[exported.Name] = true
			// Only the keyword is dead when the module uses the declaration, so that case is quieter than
			// dead code.
			keywordOnly := exported.UsedInModule && fix == nil && !hasContext
			message := "No scanned file imports the export `" + exported.Name + "`. Check external callers and public types before making it private. Keep the declaration if the module uses it or its initialization has side effects."
			if exported.UsedInModule {
				message = "No scanned file imports the export `" + exported.Name + "`, but this module uses it. Remove only the `export` keyword, and keep it if external callers or public types need the name."
			}
			finding := rule.NewFinding(file, exported.Line, exported.Column, "unused-export", message)
			finding.Set("exportName", exported.Name)
			if fix != nil {
				attachFix(finding, fix, exported.NeedsCompiler)
			}
			finding.SetIf(hasContext, "contextualReason", contextualReason)
			finding.SetIf(keywordOnly, "contextualReason", "This module uses the declaration, so only its export keyword is unused.")
			finding.SetIf(isMissing && !hasContext && !keywordOnly, "contextualReason", architecture.UnresolvedReason(missing))
			finding.SetIf(exported.GeneratedType && !hasContext, "contextualReason", "GraphQL Code Generator emits this type. Review its configuration before removing the export.")
			findings = append(findings, finding)
			if valueNames[exported.Name] {
				unusedValues = append(unusedValues, finding)
			}
			if fix != nil && !exported.NeedsCompiler && exported.NamedList != nil {
				fix.listEntry = exported
			}
		}
	}
	explainRepeatedNames(unusedValues)
	return findings
}

// outsideProduct is a folder of code that shows, checks or measures the product and is no part of it. A package of that
// kind often says so in the last word of its name.
var outsideProduct = regexp.MustCompile(`(?i)(?:^|/)(?:[\w.-]+[-.])?_*(?:examples?|samples?|demos?|playgrounds?|fixtures?|tests?|e2e|bench|benchmarks?|docs?)_*/`)

// conventionFiles is how many files have to leave the same export unused before that is the way the project writes them.
const conventionFiles = 30

// explainRepeatedNames gives context to a name that many files export for nobody, such as the parts of a store that every
// store module exports, or tests that a runner collects. The findings are those of values: only an import takes a type.
func explainRepeatedNames(findings []*rule.Finding) {
	byName := map[string][]*rule.Finding{}
	for _, finding := range findings {
		name := finding.String("exportName")
		if name != "" && name != "default" && finding.String("contextualReason") == "" {
			byName[name] = append(byName[name], finding)
		}
	}
	for name, repeated := range byName {
		if len(repeated) < conventionFiles {
			continue
		}
		reason := strconv.Itoa(len(repeated)) + " files of this project export `" + name + "` without an import of it, so exporting that name is a convention here. Check what it is for before removing one."
		for _, finding := range repeated {
			finding.Set("contextualReason", reason)
			finding.Delete("fix")
			finding.Delete("suggestedRecipe")
		}
	}
}

// inBackground starts work on its own goroutine and returns the function that waits for its result. A panic of work
// reaches the caller of that function.
func inBackground[Result any](work func() Result) func() Result {
	var result Result
	var panicked any
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { panicked = recover() }()
		result = work()
	}()
	return func() Result {
		<-done
		if panicked != nil {
			panic(panicked)
		}
		return result
	}
}

// posixBasename is path.posix.basename(text): path.Base, except that the empty text stays empty.
func posixBasename(text string) string {
	if text == "" {
		return ""
	}
	return path.Base(text)
}

// lastTwoSegments is text.split('/').slice(-2).join('/').
func lastTwoSegments(text string) string {
	segments := strings.Split(text, "/")
	if len(segments) > 2 {
		segments = segments[len(segments)-2:]
	}
	return strings.Join(segments, "/")
}

func markPotentialTypeConsumers(usage model.DeclarationUsage, workspace WorkspaceResolver, exposed *usageIndex, uncertainNames map[wantedName]bool) {
	for _, item := range usage.UncertainTypeImports {
		if to, resolved := workspace.ResolveSpecifier(item.Specifier); resolved && to != "" {
			exposed.markImport(model.ModuleImport{To: to, Names: item.Names})
		} else if item.Names.All {
			uncertainNames[everything] = true
		} else {
			for _, name := range item.Names.Names {
				uncertainNames[named(name)] = true
			}
		}
	}
}
