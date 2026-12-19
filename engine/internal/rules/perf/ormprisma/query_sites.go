// Port of lib/performance/schema/query-sites.ts.
package ormprisma

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schemadrizzle"
)

// A site is { orm, node, table (Prisma and TypeORM), conditions: [{ table, column, kind, node,
// operator?, expression? }], order, limited, uncertain }. Kinds: eq, in, range, null (IS NULL),
// other (cannot narrow by itself), pattern, expression.
// Uncertain means a conjunct could not be read, so it might be the covered one: rules stay silent.

// QuerySite is querySite: the query this call starts, or nil when it is not a recognized ORM read.
func QuerySite(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *model.QuerySite {
	if site := prismaSite(fileSystem, call, typeChecker); site != nil {
		return site
	}
	if site := schemadrizzle.DrizzleSite(call, typeChecker); site != nil {
		return site
	}
	if site := schemadrizzle.TypeormSite(call, typeChecker); site != nil {
		return site
	}
	if site := schemadrizzle.SequelizeSite(call, typeChecker); site != nil {
		return site
	}
	return schemadrizzle.MongooseSite(call, typeChecker)
}
