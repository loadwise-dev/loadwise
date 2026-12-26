package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// DiskFacts is a file's size on disk and whether it was UTF-16, which later steps need to treat it as the disk does.
type DiskFacts struct {
	Size  int
	UTF16 bool
}

// SourceRead is one file as read from disk; Text is nil when it could not be read (then Size is nil too).
type SourceRead struct {
	Text  *string
	Size  *int
	UTF16 bool
}

// FileFacts is what one file contributes that depends only on its text, its disk facts and the policy, never on how
// imports resolve. This is what the per-file facts cache stores.
type FileFacts struct {
	Generated        bool
	Bundled          bool
	Duplicates       *ExtractedImplementations
	FunctionFindings []*rule.Finding
	SizeFindings     []*rule.Finding
	HygieneFindings  []*rule.Finding
	ConstEnums       []string
	SourceFacts      SourceFacts
}

// CachedFileFacts are the facts of one file with the key they were computed under.
type CachedFileFacts struct {
	Key   string
	Facts FileFacts
}

// AnalysisOptions is what `analyzeSource` needs besides the file itself.
type AnalysisOptions struct {
	DataAccess       *DataAccessPolicy
	DeclarativeRules []DeclarativeImportRule
	Limits           *AnalysisLimits
	IndexIdentifiers bool
	Disk             *SourceRead
	// CacheEnvironment is set when the per-file facts cache is on; it identifies everything outside a file that its
	// facts depend on.
	CacheEnvironment *string
	// CachedFacts are the stored facts of this file, if any.
	CachedFacts *CachedFileFacts
	// ParseFile, when set, returns a shared syntax tree for standard UTF-8 files.
	ParseFile func(fileName string, text string) *ast.SourceFile
	// NeedsReactInScope, when set, reports that Babel builds the file with the classic JSX runtime.
	NeedsReactInScope func(fileSystem vfs.FS, fileName string) bool
	// ConfiguredJsxFactory, when set, is the name the build compiles the file's JSX to when that is not React.
	ConfiguredJsxFactory func(fileSystem vfs.FS, fileName string) string
	// LoggerFiles, when set, answers from the inventory of the scan where the project may keep a logger.
	LoggerFiles *LoggerFiles
}

// LoggerFiles are the full paths of the files in the inventory of Root that are named as a logger.
type LoggerFiles struct {
	Root  string
	Files []string
}

// UnparsedError is one syntax error: `ParseError` reads "file:line:column message" and `Line` is zero-based.
type UnparsedError struct {
	ParseError string
	Code       *int
	Line       *int
}

// UnparsableSource is a file that does not parse: its imports are still read from the recovered tree.
type UnparsableSource struct {
	ParseErrors []UnparsedError
	Usage       ModuleUsage
	Facts       SourceFacts
}

// AnalyzedSource is everything computed from one parsed source file, as plain data so it can cross a thread boundary.
type AnalyzedSource struct {
	GenerationNotice bool
	Generated        bool
	Bundled          bool
	Duplicates       *ExtractedImplementations
	Findings         []*rule.Finding
	Edges            []ModuleEdge
	ConstEnums       []string
	Usage            ModuleUsage
	Facts            SourceFacts
	// FreshFacts is present when the cache was on and had no valid entry; the caller stores it.
	FreshFacts *CachedFileFacts
}

// FailedSource records a read failure or an internal fault that prevented analysis.
type FailedSource struct {
	Failure    string
	Stack      string
	Unreadable bool
}

// SourceAnalysis is the union UnparsableSource | AnalyzedSource | FailedSource: exactly one member is non-nil.
type SourceAnalysis struct {
	Unparsable *UnparsableSource
	Analyzed   *AnalyzedSource
	Failed     *FailedSource
}
