// Port of lib/performance/orm/mikro-orm-packages.ts.
package ormresolverslibrary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// MIKRO_ORM_PACKAGES are the MikroORM packages whose declarations count as MikroORM: the core, the SQL layer, the
// drivers and, from v7, the decorators. Treat as read-only.
var MIKRO_ORM_PACKAGES = []string{
	"@mikro-orm/core",
	"@mikro-orm/knex",
	"@mikro-orm/sql",
	"@mikro-orm/postgresql",
	"@mikro-orm/mysql",
	"@mikro-orm/mariadb",
	"@mikro-orm/sqlite",
	"@mikro-orm/better-sqlite",
	"@mikro-orm/libsql",
	"@mikro-orm/mssql",
	"@mikro-orm/mongodb",
	"@mikro-orm/decorators",
}

var mikroOrmQueryBuilderOwners = map[string]bool{"QueryBuilder": true}

// The classes whose methods talk to the database. `Collection.count()` and friends read the loaded
// items in memory, so they are not queries.
var mikroOrmQueryOwners = map[string]bool{
	"EntityManager":         true,
	"SqlEntityManager":      true,
	"MongoEntityManager":    true,
	"EntityRepository":      true,
	"SqlEntityRepository":   true,
	"MongoEntityRepository": true,
	"QueryBuilder":          true,
}

func isOwnedByMikroOrm(callee *ast.Node, checker *checker.Checker, owners map[string]bool) bool {
	// DeclaredInPackage reads the project's model files; the checker's program owns the recording file system.
	if !perfanalysis.DeclaredInPackage(rule.ProgramOfChecker(checker).FS, callee, checker, MIKRO_ORM_PACKAGES) {
		return false
	}
	symbol := perfanalysis.ResolvedSymbol(callee, checker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		owner := declaration.Parent
		isOwner := owner != nil && (ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner))
		if !isOwner || owner.Name() == nil || !owners[owner.Name().Text()] {
			return false
		}
	}
	return true
}

// IsMikroOrmQueryMethod is isMikroOrmQueryMethod of mikro-orm-packages.ts: true when the called method is declared by a
// MikroORM entity manager, repository or query builder.
func IsMikroOrmQueryMethod(callee *ast.Node, checker *checker.Checker) bool {
	return isOwnedByMikroOrm(callee, checker, mikroOrmQueryOwners)
}

// IsMikroOrmQueryBuilderMethod is isMikroOrmQueryBuilderMethod of mikro-orm-packages.ts: true when the called method is
// declared on a MikroORM QueryBuilder.
func IsMikroOrmQueryBuilderMethod(callee *ast.Node, checker *checker.Checker) bool {
	return isOwnedByMikroOrm(callee, checker, mikroOrmQueryBuilderOwners)
}
