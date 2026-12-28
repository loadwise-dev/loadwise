// Port of lib/performance/types/source-position.ts.
package model

// SourcePosition is a 1-based line and 1-based UTF-16 column in a source text.
type SourcePosition struct {
	Line   int
	Column int
}

// FileLocation is a position in a named file.
type FileLocation struct {
	SourcePosition
	File string
}
