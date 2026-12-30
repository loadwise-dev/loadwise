package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// The table model the schema readers (Prisma, Drizzle, TypeORM, Sequelize, Mongoose, snapshots) build for the index
// rules.

// SchemaOrm is where a table model came from; `sql` is a raw statement or a catalog snapshot.
type SchemaOrm string

const (
	SchemaOrmPrisma    SchemaOrm = "prisma"
	SchemaOrmDrizzle   SchemaOrm = "drizzle"
	SchemaOrmTypeorm   SchemaOrm = "typeorm"
	SchemaOrmSequelize SchemaOrm = "sequelize"
	SchemaOrmMongoose  SchemaOrm = "mongoose"
	SchemaOrmSQL       SchemaOrm = "sql"
)

type SchemaIndexKey struct {
	Column     string
	Expression string
	Opclass    string
	Direction  string
}

type SchemaIndex struct {
	Name      string
	Keys      []SchemaIndexKey
	Unique    bool
	Primary   bool
	Method    string
	Predicate string
	File      string
	Line      *int
	// Source is the decorator or option that declares the index, since one column can carry several.
	Source string
	// Constraint: declared as a constraint (unique), not only as an index.
	Constraint bool
	// Unenforced: declared but kept out of schema synchronisation, so the database may not enforce it.
	Unenforced bool
	// Table is set for migration-built indexes: the table they belong to.
	Table string
}

type ColumnForeignKey struct {
	Table    string
	Column   string
	Position *int
	// CompositeColumns lists the referencing fields on the first column of a composite key.
	CompositeColumns []string `json:"-"`
	// Property is the TypeORM relation property.
	Property string
	// ExplicitName: whether `@JoinColumn` named the column.
	ExplicitName bool
}

type SchemaColumn struct {
	Name       string
	DbName     string
	Type       string
	File       string
	Line       *int
	Column     *int
	ForeignKey *ColumnForeignKey
	Array      bool
	NativeType string
	Getter     bool
}

type SchemaTable struct {
	Name        string
	DbName      string
	Dialect     string
	File        string
	Line        *int
	Column      *int
	Columns     *jskit.Map[string, *SchemaColumn]
	Indexes     []SchemaIndex
	RowEstimate *int
	// Orm is "" when undefined.
	Orm SchemaOrm
	// Complete is nil when undefined; false means some declaration could not be read, so the index list may be
	// incomplete.
	Complete   *bool
	SchemaName string
	Plugins    bool
	// ImplicitColumns are the Sequelize columns the options add (timestamps) until the table is finished.
	ImplicitColumns []string
	Underscored     bool
	// Modelless is set for raw SQL without a Prisma schema or snapshot behind it.
	Modelless bool
	// Root is the project root of a raw-SQL table.
	Root string
}
