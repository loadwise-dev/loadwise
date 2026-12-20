// Port of lib/performance/types/query-site.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// A read query recognised in source, with the filters and ordering the index rules compare against a table model.
// Kinds: eq, in, range, null (IS NULL), other (cannot narrow by itself), pattern, expression.

type ConditionKind string

const (
	ConditionKindEq         ConditionKind = "eq"
	ConditionKindIn         ConditionKind = "in"
	ConditionKindRange      ConditionKind = "range"
	ConditionKindNull       ConditionKind = "null"
	ConditionKindOther      ConditionKind = "other"
	ConditionKindPattern    ConditionKind = "pattern"
	ConditionKindExpression ConditionKind = "expression"
)

// ColumnReference is a column of a table model, as a filter or ordering names it.
type ColumnReference struct {
	Table  *SchemaTable
	Column string
}

type QueryCondition struct {
	ColumnReference
	Kind        ConditionKind
	Node        *ast.Node
	Operator    string
	Expression  string
	Insensitive bool
}

type QueryOrderEntry struct {
	ColumnReference
	Node *ast.Node
}

// QueryOrder is the ordering of a site, which TypeScript types `QueryOrderEntry[] | null | undefined`: the zero value
// is undefined (no ordering was seen), Unreadable is null (one was seen but could not be read), otherwise Seen holds the
// entries.
type QueryOrder struct {
	Seen       bool
	Unreadable bool
	Entries    []QueryOrderEntry
}

type QuerySite struct {
	// Orm is "" when undefined.
	Orm  SchemaOrm
	Node *ast.Node
	// Table is the one table Prisma and TypeORM sites name; Drizzle sites list the table and its joins in `Tables`.
	Table      *SchemaTable
	Tables     []*SchemaTable
	Conditions []QueryCondition
	Order      QueryOrder
	Limited    bool
	// Uncertain: a conjunct could not be read, so it might be the covered one: rules stay silent.
	Uncertain bool
	Joins     *int
}
