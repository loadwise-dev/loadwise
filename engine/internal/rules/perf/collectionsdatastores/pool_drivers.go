// The clients and pools `pool-created-per-request-or-item` looks for: the module that exports each, how it is created
// and the packages whose typings must declare it, so a local class or function with the same name is not reported.
package collectionsdatastores

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// driverSpec is the DriverSpec interface.
type driverSpec struct {
	// The classes or factories that create a client or pool.
	members      []string
	declarations []string
	// True when the package also exports the creator as its default (`import OpenAI from 'openai'`).
	defaultExport bool
	// Created by calling the member (`createPool()`) rather than with `new`.
	factory bool
	// Created through a static method of the member (`MikroORM.init()`); "" when there is none.
	staticMethod string
	// False when this call wraps a client the caller already owns instead of opening a connection; nil when the driver
	// has no such check. creation is a CallExpression or NewExpression.
	opensConnection func(creation *ast.Node, typeChecker *checker.Checker) bool
}

// createdDriver is the DriverCreation interface, renamed because the function driverCreation takes the name.
type createdDriver struct {
	module string
	name   string
	driver *driverSpec
	// The expression whose type must be declared by one of the driver's packages.
	creator *ast.Node
}

var pgDriver = &driverSpec{members: []string{"Pool"}, declarations: requestnode.PG_PACKAGES}
var redisClient = &driverSpec{members: []string{"createClient"}, declarations: []string{"redis", "@redis/client"}, factory: true}
var mysqlDriver = &driverSpec{
	members:      []string{"createPool", "createConnection", "createPoolCluster"},
	declarations: []string{"mysql2"},
	factory:      true,
}
var sequelizeDriver = &driverSpec{
	members:      []string{"Sequelize"},
	declarations: []string{"sequelize", "@sequelize/core", "sequelize-typescript"},
}
var mikroOrmPackages = []string{
	"@mikro-orm/core",
	"@mikro-orm/postgresql",
	"@mikro-orm/mysql",
	"@mikro-orm/mariadb",
	"@mikro-orm/sqlite",
	"@mikro-orm/better-sqlite",
	"@mikro-orm/libsql",
	"@mikro-orm/mssql",
	"@mikro-orm/mongodb",
}
var mikroOrmDriver = &driverSpec{
	members:      []string{"MikroORM"},
	declarations: mikroOrmPackages,
	factory:      true,
	staticMethod: "init",
}

// drizzle() opens a pool of its own only when given a connection string or `connection` options; given an existing
// client (`drizzle(pool)`, `drizzle({ client })`) it only wraps that client.
func drizzleOpensConnection(creation *ast.Node, typeChecker *checker.Checker) bool {
	config := astkit.Argument(creation, 0)
	if config == nil {
		return false
	}
	value := sharedmisc.UnwrapExpression(config)
	if ast.IsObjectLiteralExpression(value) {
		return slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
			return (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) &&
				ast.IsIdentifier(property.Name()) &&
				property.Name().Text() == "connection"
		})
	}
	return typeChecker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsStringLike != 0
}

var drizzleDriver = &driverSpec{
	members:         []string{"drizzle"},
	declarations:    []string{"drizzle-orm"},
	factory:         true,
	opensConnection: drizzleOpensConnection,
}

// drivers is read by membership and by `some`/`every` only, so its order cannot reach a finding.
var drivers = buildDrivers()

func buildDrivers() map[string]*driverSpec {
	table := map[string]*driverSpec{
		"pg":             pgDriver,
		"mongodb":        {members: []string{"MongoClient"}, declarations: []string{"mongodb"}},
		"@prisma/client": {members: []string{"PrismaClient"}, declarations: []string{"@prisma/client", ".prisma/client"}},
		"redis":          redisClient,
		"@redis/client": {
			members: redisClient.members, declarations: []string{"@redis/client"}, factory: redisClient.factory,
		},
		"@aws-sdk/client-s3":         {members: []string{"S3Client"}, declarations: []string{"@aws-sdk/client-s3"}},
		"openai":                     {members: []string{"OpenAI"}, declarations: []string{"openai"}, defaultExport: true},
		"@anthropic-ai/sdk":          {members: []string{"Anthropic"}, declarations: []string{"@anthropic-ai/sdk"}, defaultExport: true},
		"stripe":                     {members: []string{"Stripe"}, declarations: []string{"stripe"}, defaultExport: true},
		"ioredis":                    {members: []string{"Redis", "Cluster"}, declarations: []string{"ioredis"}, defaultExport: true},
		"mysql2":                     mysqlDriver,
		"mysql2/promise":             mysqlDriver,
		"postgres":                   {members: []string{"postgres"}, declarations: []string{"postgres"}, defaultExport: true, factory: true},
		"knex":                       {members: []string{"knex"}, declarations: []string{"knex"}, defaultExport: true, factory: true},
		"sequelize":                  sequelizeDriver,
		"@sequelize/core":            sequelizeDriver,
		"sequelize-typescript":       sequelizeDriver,
		"typeorm":                    {members: []string{"DataSource"}, declarations: []string{"typeorm"}},
		"drizzle-orm/node-postgres":  drizzleDriver,
		"drizzle-orm/postgres-js":    drizzleDriver,
		"drizzle-orm/mysql2":         drizzleDriver,
		"drizzle-orm/better-sqlite3": drizzleDriver,
		"mongoose":                   {members: []string{"createConnection"}, declarations: []string{"mongoose"}, factory: true},
		"better-sqlite3": {
			members: []string{"Database"}, declarations: []string{"better-sqlite3", "@types/better-sqlite3"}, defaultExport: true,
		},
	}
	for _, dialect := range []string{"postgres", "sqlite", "mysql", "mariadb"} {
		module := "@prisma/orm-" + dialect
		declarations := []string{module}
		if dialect == "mariadb" {
			// MariaDB's exported factory uses the MySQL client factory type.
			declarations = append(declarations, "@prisma/orm-mysql")
		}
		table[module+"/runtime"] = &driverSpec{members: []string{dialect}, declarations: declarations, defaultExport: true, factory: true}
	}
	for _, name := range mikroOrmPackages {
		table[name] = mikroOrmDriver
	}
	return table
}

// Method names a `module.member()` creation can end in; other property calls are skipped before any type lookup.
var creationMethods = buildCreationMethods()

func buildCreationMethods() map[string]bool {
	methods := map[string]bool{}
	for _, driver := range drivers {
		if driver.factory {
			for _, member := range driver.members {
				methods[member] = true
			}
		}
		if driver.staticMethod != "" {
			methods[driver.staticMethod] = true
		}
	}
	return methods
}

// A package that also exports the creator as its default is created through a default import
// (`import OpenAI from 'openai'`) or a whole required module (`const Stripe = require('stripe')`).
func exportedName(exported *string, driver *driverSpec) (string, bool) {
	if exported != nil && slices.Contains(driver.members, *exported) {
		return *exported, true
	}
	if driver.defaultExport && exported != nil && (*exported == "default" || *exported == "*") {
		return driver.members[0], true
	}
	return "", false
}

func staticCreation(target *ast.Node, typeChecker *checker.Checker) *createdDriver {
	if !ast.IsPropertyAccessExpression(target) {
		return nil
	}
	owner := coresyntaxast.ImportedMember(expressionOf(target), typeChecker)
	if owner == nil {
		return nil
	}
	driver := drivers[owner.Module]
	if driver == nil || driver.staticMethod == "" || driver.staticMethod != target.Name().Text() {
		return nil
	}
	if name, ok := exportedName(owner.Exported, driver); ok {
		return &createdDriver{module: owner.Module, name: name + "." + driver.staticMethod, driver: driver, creator: target}
	}
	return nil
}

// The driver a `new X()` or `x()` creates, resolved through imports, or nil for anything else.
func driverCreation(creation *ast.Node, typeChecker *checker.Checker) *createdDriver {
	target := sharedmisc.UnwrapExpression(expressionOf(creation))
	constructing := ast.IsNewExpression(creation)
	var created *createdDriver
	if !constructing {
		created = staticCreation(target, typeChecker)
	}
	if created == nil {
		created = directCreation(target, typeChecker)
	}
	if created == nil || constructing == created.driver.factory {
		return nil
	}
	if created.driver.opensConnection != nil && !created.driver.opensConnection(creation, typeChecker) {
		return nil
	}
	return created
}

func directCreation(target *ast.Node, typeChecker *checker.Checker) *createdDriver {
	imported := coresyntaxast.ImportedMember(target, typeChecker)
	if imported == nil {
		return nil
	}
	driver := drivers[imported.Module]
	if driver == nil && imported.Exported != nil && *imported.Exported == "PrismaClient" {
		// Prisma 7 emits a project-local client. verifiedDriver checks the generator's declaration.
		driver = drivers["@prisma/client"]
	}
	if driver == nil || driver.staticMethod != "" {
		return nil
	}
	if name, ok := exportedName(imported.Exported, driver); ok {
		return &createdDriver{module: imported.Module, name: name, driver: driver, creator: target}
	}
	return nil
}
