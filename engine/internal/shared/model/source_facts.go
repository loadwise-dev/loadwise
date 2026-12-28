package model

// SourceFacts is what the scan gathers from a source file's text while it already holds it.
type SourceFacts struct {
	Placeholder    bool
	RuntimeFolders []string
	// IdentifierIndex is nil when undefined.
	IdentifierIndex *string
}
