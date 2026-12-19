// Port of lib/maintainability/types/source-facts.ts.
package model

// SourceFacts is what the scan gathers from a source file's text while it already holds it (the result type of
// lib/maintainability/analysis/source-facts.ts sourceFacts).
type SourceFacts struct {
	Placeholder    bool
	RuntimeFolders []string
	// IdentifierIndex is nil when undefined.
	IdentifierIndex *string
}
