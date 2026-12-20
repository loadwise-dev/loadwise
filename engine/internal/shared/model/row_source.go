// Port of lib/performance/types/row-source.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// RowLibrary is a library whose list reads the row-materialization rules recognise.
type RowLibrary string

const (
	RowLibraryTypeORM       RowLibrary = "TypeORM"
	RowLibrarySequelize     RowLibrary = "Sequelize"
	RowLibraryMongoose      RowLibrary = "Mongoose"
	RowLibraryMikroORM      RowLibrary = "MikroORM"
	RowLibraryKnex          RowLibrary = "Knex"
	RowLibraryKysely        RowLibrary = "Kysely"
	RowLibraryDrizzle       RowLibrary = "Drizzle"
	RowLibraryObjection     RowLibrary = "Objection"
	RowLibraryMongoDB       RowLibrary = "MongoDB"
	RowLibraryBetterSqlite3 RowLibrary = "better-sqlite3"
)

// FilterTermKind is the `kind` discriminant of a FilterTerm.
type FilterTermKind string

const (
	FilterTermKindObject        FilterTermKind = "object"
	FilterTermKindColumn        FilterTermKind = "column"
	FilterTermKindOr            FilterTermKind = "or"
	FilterTermKindOpaque        FilterTermKind = "opaque"
	FilterTermKindNullPredicate FilterTermKind = "null-predicate"
)

// FilterTerm is one condition of a list read's filter, as far as the source shows it. Kind selects the members:
// object: Node (an ObjectLiteralExpression); column: Name, Equality, Value; or: none; opaque: ReadableAlternatives
// (ObjectLiteralExpression nodes); null-predicate: Column, NotNull.
type FilterTerm struct {
	Kind                 FilterTermKind
	Node                 *ast.Node
	Name                 string
	Equality             bool
	Value                *ast.Node
	ReadableAlternatives []*ast.Node
	// Column is nil when undefined; NotNull is nil when undefined.
	Column  *string
	NotNull *bool
}

// RowSource is a list read with no limit, offset, grouping or distinct, and what the rules need to know about it.
type RowSource struct {
	Library RowLibrary
	// Method is the MemberName node reported for first-row and count findings.
	Method  *ast.Node
	Filters []FilterTerm
	// Projected: the query selects explicit columns, so a field read later may not be loaded.
	Projected bool
	// Aggregated: the query projection may include an aggregate expression that collapses rows.
	Aggregated bool
	// Joined: the query joins or populates relations, so its row count can differ from a plain count.
	Joined bool
}
