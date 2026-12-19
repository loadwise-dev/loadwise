// Port of lib/performance/query-loops/service-loop-operations.ts.
package reportcontextunit

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// The client packages Loadwise knows as database, cache and queue clients, and the methods of each
// that cost a round trip. Pure data: the loop analysis in service-loops.ts decides what a call to
// one of them means.

// PackageOperations is a client package family and the methods of it that cost a round trip.
type PackageOperations struct {
	Family     string
	Packages   []string
	Operations *jskit.Set[string]
	// Owners: only methods declared on these types count. Nil when the TS leaves it undefined.
	Owners *jskit.Set[string]
}

var PrismaOperations = jskit.NewSet(
	"findUnique",
	"findUniqueOrThrow",
	"findFirst",
	"findFirstOrThrow",
	"findMany",
	"count",
	"aggregate",
	"groupBy",
	"create",
	"createMany",
	"createManyAndReturn",
	"update",
	"updateMany",
	"updateManyAndReturn",
	"upsert",
	"delete",
	"deleteMany",
	"$queryRaw",
	"$queryRawUnsafe",
	"$executeRaw",
	"$executeRawUnsafe",
)

// Repository.create and merge build entities in memory and are deliberately absent.
var TypeormOperations = jskit.NewSet(
	"find",
	"findBy",
	"findByIds",
	"findOne",
	"findOneBy",
	"findOneById",
	"findOneOrFail",
	"findOneByOrFail",
	"findAndCount",
	"findAndCountBy",
	"count",
	"countBy",
	"exist",
	"exists",
	"existsBy",
	"sum",
	"average",
	"minimum",
	"maximum",
	"save",
	"insert",
	"update",
	"upsert",
	"delete",
	"softDelete",
	"restore",
	"remove",
	"softRemove",
	"increment",
	"decrement",
	"query",
	"getOne",
	"getOneOrFail",
	"getMany",
	"getManyAndCount",
	"getRawOne",
	"getRawMany",
	"getCount",
	"getExists",
	"execute",
)

var sequelizeOperations = jskit.NewSet(
	"findAll",
	"findOne",
	"findByPk",
	"findAndCountAll",
	"findOrCreate",
	"count",
	"min",
	"max",
	"sum",
	"create",
	"bulkCreate",
	"update",
	"destroy",
	"upsert",
	"increment",
	"decrement",
	"save",
	"reload",
	"query",
)

var mongooseOperations = jskit.NewSet(
	"find",
	"findOne",
	"findById",
	"exists",
	"countDocuments",
	"estimatedDocumentCount",
	"distinct",
	"create",
	"insertMany",
	"updateOne",
	"updateMany",
	"replaceOne",
	"deleteOne",
	"deleteMany",
	"findOneAndUpdate",
	"findByIdAndUpdate",
	"findOneAndDelete",
	"findByIdAndDelete",
	"aggregate",
	"bulkWrite",
	"save",
)

// Only the call that starts a Drizzle statement is counted, so one chained statement is one
// operation.
var drizzleOperations = jskit.NewSet(
	"select",
	"selectDistinct",
	"selectDistinctOn",
	"insert",
	"update",
	"delete",
	"execute",
	"findFirst",
	"findMany",
)

var redisOperations = jskit.NewSet(
	"get",
	"set",
	"setex",
	"getdel",
	"getex",
	"mget",
	"mset",
	"hget",
	"hset",
	"hmget",
	"hgetall",
	"hdel",
	"hincrby",
	"del",
	"unlink",
	"exists",
	"incr",
	"incrby",
	"decr",
	"expire",
	"pexpire",
	"ttl",
	"sadd",
	"srem",
	"smembers",
	"sismember",
	"zadd",
	"zrem",
	"zrange",
	"zscore",
	"lpush",
	"rpush",
	"lpop",
	"rpop",
	"lrange",
	"eval",
	"evalsha",
)

// EntityManager and EntityRepository calls; persist() only queues a change for the next flush.
var MikroOrmOperations = jskit.NewSet(
	"find",
	"findOne",
	"findOneOrFail",
	"findAll",
	"findAndCount",
	"findByCursor",
	"count",
	"insert",
	"insertMany",
	"nativeInsert",
	"nativeUpdate",
	"nativeDelete",
	"upsert",
	"upsertMany",
	"flush",
	"persistAndFlush",
	"removeAndFlush",
	"refresh",
	"populate",
)

// Payload's Local API, each call one or more database round trips.
var PayloadOperations = jskit.NewSet(
	"find",
	"findByID",
	"findGlobal",
	"findVersions",
	"findVersionByID",
	"create",
	"update",
	"updateGlobal",
	"delete",
	"count",
	"duplicate",
)

// Knex and Objection builders run when awaited; the outermost recognized step of a chain is counted
// once.
var knexOperations = jskit.NewSet(
	"select",
	"first",
	"where",
	"andWhere",
	"whereIn",
	"pluck",
	"count",
	"insert",
	"update",
	"del",
	"delete",
	"increment",
	"decrement",
	"raw",
)

// Only the call that runs a Kysely statement is counted.
var kyselyOperations = jskit.NewSet("execute", "executeTakeFirst", "executeTakeFirstOrThrow")

var objectionOperations = jskit.NewSet(
	"query",
	"$query",
	"relatedQuery",
	"$relatedQuery",
	"findById",
	"findByIds",
	"findOne",
	"first",
	"where",
	"whereIn",
	"insert",
	"insertGraph",
	"upsertGraph",
	"patch",
	"patchAndFetchById",
	"update",
	"delete",
	"deleteById",
	"relate",
	"unrelate",
)

// A cursor costs its round trip when read; `find()` and `aggregate()` only build it.
var MongodbOperations = jskit.NewSet(
	"findOne",
	"toArray",
	"countDocuments",
	"distinct",
	"insertOne",
	"insertMany",
	"updateOne",
	"updateMany",
	"replaceOne",
	"deleteOne",
	"deleteMany",
	"findOneAndUpdate",
	"findOneAndDelete",
	"findOneAndReplace",
	"bulkWrite",
)

var queueOperations = jskit.NewSet("add", "remove", "getJob")

var TransactionMethods = jskit.NewSet("transaction", "$transaction")

// ServiceLoopOperationsPackageOperations is packageOperations of service-loop-operations.ts.
var ServiceLoopOperationsPackageOperations = []PackageOperations{
	{Family: "typeorm", Packages: []string{"typeorm"}, Operations: TypeormOperations},
	{Family: "pg", Packages: []string{"pg", "@types/pg", "pg-pool", "@types/pg-pool"}, Operations: jskit.NewSet("query")},
	{Family: "drizzle", Packages: []string{"drizzle-orm"}, Operations: drizzleOperations},
	{Family: "sequelize", Packages: []string{"sequelize", "@sequelize/core"}, Operations: sequelizeOperations},
	{Family: "mongoose", Packages: []string{"mongoose"}, Operations: mongooseOperations},
	{Family: "knex", Packages: []string{"knex"}, Operations: knexOperations},
	{Family: "kysely", Packages: []string{"kysely"}, Operations: kyselyOperations},
	{Family: "objection", Packages: []string{"objection"}, Operations: objectionOperations},
	{Family: "mysql2", Packages: []string{"mysql2"}, Operations: jskit.NewSet("query", "execute")},
	{
		Family:     "mongodb",
		Packages:   []string{"mongodb"},
		Operations: MongodbOperations,
		Owners:     jskit.NewSet("Collection", "AbstractCursor", "FindCursor", "AggregationCursor"),
	},
	{
		Family: "mikro-orm",
		Packages: []string{
			"@mikro-orm/core",
			"@mikro-orm/knex",
			"@mikro-orm/sql",
			"@mikro-orm/postgresql",
			"@mikro-orm/mysql",
			"@mikro-orm/mariadb",
			"@mikro-orm/sqlite",
			"@mikro-orm/libsql",
			"@mikro-orm/mssql",
			"@mikro-orm/mongodb",
		},
		Operations: MikroOrmOperations,
	},
	// The payload package exports much more than the Local API, so only BasePayload's methods count.
	{Family: "payload", Packages: []string{"payload"}, Operations: PayloadOperations, Owners: jskit.NewSet("BasePayload")},
	{Family: "redis", Packages: []string{"ioredis", "redis", "@redis/client"}, Operations: redisOperations},
	{Family: "queue", Packages: []string{"bullmq", "bull", "@types/bull"}, Operations: queueOperations},
}

// Tagged templates of these clients send the statement when awaited; builder tags such as Drizzle's
// `sql` do not.
var ExecutingTagPackages = jskit.NewSet("postgres", "@vercel/postgres", "@neondatabase/serverless")

var PrismaRawTags = jskit.NewSet("$queryRaw", "$executeRaw")
