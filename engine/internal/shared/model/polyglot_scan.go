// Port of lib/maintainability/types/polyglot-scan.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

type SourceLocation struct {
	File   string
	Line   int
	Column int
}

// UnparsableFile is a file the parser rejected or could not verify; it is skipped and listed.
type UnparsableFile struct {
	File       string
	ParseError string
}

type PolyglotAnalysis struct {
	Findings       []LocatedFinding
	LanguageCounts *jskit.Map[string, int]
	Unparsable     []UnparsableFile
}
