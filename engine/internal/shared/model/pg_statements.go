// Port of lib/performance/types/pg-statements.ts.
package model

// Statements the Postgres parser produces.

// UnionToIntersection is a TypeScript type-level helper with no Go counterpart.
type UnionToIntersection = any

// PgStatementNode is a parsed statement node: one optional member per statement kind (`{ SelectStmt: ... }`), as the
// parser's JSON object.
type PgStatementNode = map[string]any // TODO(H-perf-sql): replace with the parser's node type when the SQL parser is ported

type ParseErrorInfo struct {
	Message string
	Line    int
	Column  int
}

type PgStatement struct {
	// Node is nil for `null`.
	Node PgStatementNode
	// Kind is nil for `null`.
	Kind   *string
	Start  int
	End    int
	Line   int
	Column int
	Text   string
	// Locate converts a node `location` (UTF-8 byte offset inside this statement) to a file position.
	Locate func(nodeLocation int) SourcePosition
	Error  *ParseErrorInfo
}

// ExplainCandidate is `{ error } | { kind, hasInto, hasLockingClause, hasDataModifyingCte }`: Error is set for the
// first variant.
type ExplainCandidate struct {
	Error               *ParseErrorInfo
	Kind                *string
	HasInto             bool
	HasLockingClause    bool
	HasDataModifyingCte bool
}
