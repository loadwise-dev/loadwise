// Port of lib/performance/types/mysql-statements.ts.
package model

// Tokens and statements the MySQL tokenizer produces.

type MysqlTokenType string

const (
	MysqlTokenTypeIdent  MysqlTokenType = "ident"
	MysqlTokenTypeString MysqlTokenType = "string"
	MysqlTokenTypeWord   MysqlTokenType = "word"
	MysqlTokenTypePunct  MysqlTokenType = "punct"
)

type MysqlToken struct {
	Type  MysqlTokenType
	Value string
	Upper string
	Start int
	End   int
}

// TableName is a table with its optional schema; Schema is nil for `null`.
type TableName struct {
	Table  string
	Schema *string
}

// AlterActionType is the `type` discriminant of an AlterAction.
type AlterActionType string

const (
	AlterActionAddColumn      AlterActionType = "add-column"
	AlterActionAddIndex       AlterActionType = "add-index"
	AlterActionAddConstraint  AlterActionType = "add-constraint"
	AlterActionDropPrimaryKey AlterActionType = "drop-primary-key"
	AlterActionDropIndex      AlterActionType = "drop-index"
	AlterActionDropConstraint AlterActionType = "drop-constraint"
	AlterActionDropColumn     AlterActionType = "drop-column"
	AlterActionRenameColumn   AlterActionType = "rename-column"
	AlterActionRenameIndex    AlterActionType = "rename-index"
	AlterActionRenameTable    AlterActionType = "rename-table"
	AlterActionModifyColumn   AlterActionType = "modify-column"
	AlterActionChangeColumn   AlterActionType = "change-column"
	AlterActionConvertCharset AlterActionType = "convert-charset"
	AlterActionOther          AlterActionType = "other"
)

// AlterAction is the union of the alter actions: Type selects which of the other members are meaningful. String
// members that are `string | null` in TypeScript are pointers (nil for null).
type AlterAction struct {
	Start *int
	Type  AlterActionType
	// Column: add-column, drop-column, rename-column, modify-column, change-column.
	Column *string
	// NotNull, HasDefault and AutoIncrement: add-column.
	NotNull       bool
	HasDefault    bool
	AutoIncrement bool
	// Unique: add-index.
	Unique bool
	// PrimaryKey: add-constraint.
	PrimaryKey bool
	// Index: drop-index.
	Index *string
	// NewName: rename-column, rename-table, change-column.
	NewName *string
}

type AlterTableStatement struct {
	Table     string
	Schema    *string
	Actions   []AlterAction
	Algorithm *string
	Lock      *string
}

type CreateIndexStatement struct {
	Index     *string
	Table     string
	Schema    *string
	Unique    bool
	Algorithm *string
	Lock      *string
}

type DropTableStatement struct {
	Tables []TableName
}

type DropIndexStatement struct {
	Index     *string
	Table     string
	Schema    *string
	Algorithm *string
	Lock      *string
}

// TableRename is one `from` to `to` pair of a RENAME TABLE statement.
type TableRename struct {
	From TableName
	To   TableName
}

type RenameTableStatement struct {
	Renames []TableRename
}

type OtherStatement struct{}

// StatementKind is the `kind` discriminant of a RecognizedStatement.
type StatementKind string

const (
	StatementKindAlterTable  StatementKind = "alter-table"
	StatementKindCreateIndex StatementKind = "create-index"
	StatementKindDropTable   StatementKind = "drop-table"
	StatementKindDropIndex   StatementKind = "drop-index"
	StatementKindRenameTable StatementKind = "rename-table"
	StatementKindOther       StatementKind = "other"
)

// RecognizedStatement is the union of the statement variants: Kind selects which members are meaningful (alter-table:
// Table, Schema, Actions, Algorithm, Lock; create-index: Index, Table, Schema, Unique, Algorithm, Lock; drop-table:
// Tables; drop-index: Index, Table, Schema, Algorithm, Lock; rename-table: Renames).
type RecognizedStatement struct {
	Kind      StatementKind
	Table     string
	Schema    *string
	Actions   []AlterAction
	Algorithm *string
	Lock      *string
	Index     *string
	Unique    bool
	Tables    []TableName
	Renames   []TableRename
}

// MysqlStatement is a recognized statement with its position in the file text.
type MysqlStatement struct {
	RecognizedStatement
	Start  int
	End    int
	Line   int
	Column int
	Text   string
}
