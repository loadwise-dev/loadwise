// Port of lib/maintainability/types/module-usage.ts.
package model

// What the unused-module rules know about one source file's imports and exports.

// ImportedNames is `'all'` for a namespace or side-effect use of a module, otherwise the names taken from it.
type ImportedNames struct {
	All   bool
	Names []string
}

type ModuleImport struct {
	To    string
	Names ImportedNames
}

// UnresolvedImport is a specifier that did not resolve, which may still name a workspace package.
type UnresolvedImport struct {
	Specifier string
	Names     ImportedNames
	// AliasTargets are project-relative paths a tsconfig `paths` alias maps the specifier to.
	AliasTargets []string
}

type ReexportPair struct {
	Exported string
	Local    string
}

// ModuleReexport is `export * from`, `export * as name from`, or `export { a as b } from`.
type ModuleReexport struct {
	To        string
	Star      bool
	Namespace string
	Pairs     []ReexportPair
}

// DynamicLoadSite is a non-literal import or require. `Directory` limits a relative load to part of the project. An
// absolute prefix is recorded separately from a load with no known prefix.
type DynamicLoadSite struct {
	Line   int
	Column int
	// Directory is nil when undefined; the empty string is the project root.
	Directory *string
	Absolute  bool
	// FileMatch is set for a bundler pattern call, which loads every project file matching a literal pattern.
	FileMatch *FileMatch
	// UnresolvedPattern is set when a literal pattern call could not be followed; `Directory` then bounds the files it
	// may load.
	UnresolvedPattern *string
}

type UncertainTypeImport struct {
	Specifier string
	Names     ImportedNames
}

// NamedExportListEntry says where an entry sits in a one-line `export { a, b, c }` list, so removals of several
// entries can share one edit.
type NamedExportListEntry struct {
	// Spans are the offsets of every entry of the list within `makePrivate.before`.
	Spans [][2]int
	Index int
}

type ExportedName struct {
	Name                 string
	Line                 int
	Column               int
	ExposedBy            []string
	MakePrivate          *FixChange
	NamedList            *NamedExportListEntry
	ForwardsImportedType bool
	Runtime              bool
	NeedsCompiler        bool
	UsedInModule         bool
}

// DeclarationUsage is a declaration file's usage; it carries only the import side, so the export-side members of
// ModuleUsage are absent.
type DeclarationUsage struct {
	Imports                 []ModuleImport
	Unresolved              []UnresolvedImport
	Reexports               []ModuleReexport
	UncertainTypeImports    []UncertainTypeImport
	UncertainRuntimeImports []string
}

type ModuleUsage struct {
	DeclarationUsage
	Executable        bool
	ReportsCliFailure bool
	Exports           []ExportedName
	DynamicUnresolved []DynamicLoadSite
	ExportEquals      bool
	// ThenReadsModule: an exported `then` reads `this`, which an awaited `import()` binds to the whole module
	// namespace.
	ThenReadsModule bool
}
