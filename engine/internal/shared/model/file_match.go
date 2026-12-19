package model

// FileMatchKind says which member of the FileMatch union is set.
type FileMatchKind string

const (
	FileMatchKindGlob    FileMatchKind = "glob"
	FileMatchKindContext FileMatchKind = "context"
)

// FileMatch is FileMatch of lib/maintainability/unused/module-usage-file-match.ts, hoisted here because
// DynamicLoadSite names it: a bundler call that loads every file matching a literal pattern (Vite's
// `import.meta.glob(...)`, webpack's `require.context(...)`). Plain data; paths are relative to the scanned project.
type FileMatch struct {
	Kind FileMatchKind
	// Include and Exclude are set for the 'glob' kind.
	Include []string
	Exclude []string
	// Directory, Recursive, Source, Flags and AnyDepth are set for the 'context' kind. Source and Flags are nil
	// when undefined.
	Directory string
	Recursive bool
	Source    *string
	Flags     *string
	AnyDepth  bool
}
