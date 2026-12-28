package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// The indexes a project's migration files create, read from their text.

// ParsedKey is one index key as written: a plain column, or an expression with the columns it mentions.
type ParsedKey struct {
	Column string
	// Spelling is the column as the database stores it, which messages show.
	Spelling   string
	Opclass    string
	Ordering   string
	Expression string
	Columns    []string
}

// IndexCreation is an index a migration creates.
type IndexCreation struct {
	Table string
	// Name is the lower-case name, which a later drop matches.
	Name     string
	Spelling string
	Keys     []ParsedKey
	Unique   bool
	Method   string
	Partial  bool
	// Constraint is set when the index is created by a constraint, so only DROP CONSTRAINT removes it.
	Constraint bool
	Primary    bool
	PlainKeys  bool
}

// LiveIndex is an index still live after replaying the migrations, with where it was created.
type LiveIndex struct {
	IndexCreation
	// Dynamic renames and repeated conditional builds leave the deployed catalog uncertain.
	PossibleRename     bool
	ConditionalRebuild bool
	File               string
	// At is the character offset of the creating statement in its file.
	At int
	// Inline indexes belong to the specific CREATE TABLE at this offset.
	FromCreateTable bool `json:"-"`
	// Directory is nil when undefined.
	Directory *string
}

// OtherIndexKey is one key of an OtherIndex.
type OtherIndexKey struct {
	Column  string
	Columns []string
}

// OtherIndex is a partial or non-btree index: it silences rules through its keys but does not count as coverage.
type OtherIndex struct {
	Unique  bool
	Keys    []OtherIndexKey
	Method  string
	Partial bool
}

// MigrationTableEntry is what the migrations say about one table's indexes.
type MigrationTableEntry struct {
	// Opaque: the index set is not fully read, so rules stay silent on this table.
	Opaque            bool
	Indexes           []SchemaIndex
	Others            []OtherIndex
	Mentioned         *jskit.Set[string]
	ExpressionColumns *jskit.Set[string]
	PatternColumns    *jskit.Set[string]
}

type MigrationDeclarations struct {
	Indexes      []LiveIndex
	OpaqueTables *jskit.Set[string]
}
