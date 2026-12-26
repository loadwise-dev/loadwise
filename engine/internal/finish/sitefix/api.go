// Package sitefix builds the concrete rewrites ("site fixes") a report shows under a finding. Builders read files the
// scan already parsed: a File carries the text and the *ast.SourceFile the session holds, so building fixes never reads
// or parses a source file again. Only a rewritten text is parsed, to check that the fix still parses.
//
// Offsets are byte offsets into File.Text (the typescript-go convention); findings' columns are UTF-16 based and are
// converted where a finding is located.
package sitefix

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// File is one loaded file: the JavaScript LoadedFile.
type File struct {
	// Name is the file as the finding names it; Absolute is its resolved path.
	Name     string
	Absolute string
	// Text has any byte order mark removed, so offsets match the scanner's.
	Text string
	// LineStarts are the byte offsets where each line starts.
	LineStarts []int
	// Source is the parsed file for .ts/.tsx/.js/.jsx/.mts/.cts/.mjs/.cjs; nil for other files.
	Source     *ast.SourceFile
	ScriptKind core.ScriptKind
	// statements is the table ValidFix reads the file's top-level statements from, built on first use.
	statementsOnce sync.Once
	statements     *statementTable
}

// Loader returns a file by the name a finding or fix target uses, or nil when it cannot be read. A session loader
// serves the scan's own texts and syntax trees; it must be safe for concurrent use.
type Loader interface {
	Load(name string) *File
}

// Edit replaces Text[Start:End] with NewText.
type Edit struct {
	Start, End int
	NewText    string
	// RemovesTrailingJump marks a guard edit that consumes one trailing jump statement (maintainability builders).
	RemovesTrailingJump bool
}

// Target is one file a fix edits, or creates when Create is set.
type Target struct {
	File   string
	Edits  []Edit
	Create bool
	Text   string
}

// CreatedModule is a new module a maintainability fix moves code into.
type CreatedModule struct {
	File string
	Text string
}

// Result is what a builder returns: Edits for the flagged file, or Targets for several files.
type Result struct {
	Edits                     []Edit
	Targets                   []Target
	Note                      string
	RequiresReview            bool
	RequiresExplicitSelection bool
	OmitWhyComment            bool
	// Comment is a site-specific comment the builder wrote into its edits, unindented.
	Comment       string
	SeparateEdits bool
	// SourceSnapshot is copied to the fix as recorded (files, hash, membership).
	SourceSnapshot *jsv.Object
	CreatedModule  *CreatedModule
}

// Input is what a builder sees: the finding, the innermost node at its position and the file holding it.
type Input struct {
	Finding *jsv.Object
	// Node, File and Offset are nil/zero for a finding without a file; Node and File.Source are nil for a file
	// that is not JavaScript or TypeScript.
	Node     *ast.Node
	File     *File
	Offset   int
	Load     Loader
	Comments bool
}

// Builder builds the fix of one finding, or returns nil when it has none.
type Builder func(Input) *Result

// Registry maps rule ids to their builders.
type Registry map[string]Builder
