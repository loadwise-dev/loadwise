// Port of lib/performance/types/page-count-pair.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// PageCountKind is how the page and its total are read: a TypeORM query builder, a TypeORM repository, a Prisma
// delegate, a Sequelize model, a Mongoose model or MongoDB collection, or a MikroORM entity manager or repository.
type PageCountKind string

const (
	PageCountKindQueryBuilder PageCountKind = "query-builder"
	PageCountKindRepository   PageCountKind = "repository"
	PageCountKindPrisma       PageCountKind = "prisma"
	PageCountKindSequelize    PageCountKind = "sequelize"
	PageCountKindMongo        PageCountKind = "mongo"
	PageCountKindMikroOrm     PageCountKind = "mikro-orm"
)

// CountedCall is an awaited `const name = receiver.method(...)` statement.
type CountedCall struct {
	Name string
	// Call is a CallExpression.
	Call *ast.Node
	// Method is a MemberName node.
	Method   *ast.Node
	Receiver *ast.Node
}

// PageCountMatch is the total count and the page of rows of two calls, before the statements around them are known.
type PageCountMatch struct {
	Kind     PageCountKind
	Count    CountedCall
	Rows     CountedCall
	Receiver *ast.Node
}

// PageCountPair is a total count and the page of rows for one filter, awaited one after another.
type PageCountPair struct {
	PageCountMatch
	First  CountedCall
	Second CountedCall
	// Statements run from the first awaited statement to the second, with the harmless statements between them.
	Statements []*ast.Node
}
