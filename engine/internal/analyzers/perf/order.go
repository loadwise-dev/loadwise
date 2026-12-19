package perf

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// The hooks of the performance analyzer. Each is one place where scanFile of lib/performance/analyze.ts calls rule
// functions.
const (
	// HookCall runs on every call expression.
	HookCall rule.Hook = "perf.call"
	// HookPrefixUnary runs on every prefix unary expression.
	HookPrefixUnary rule.Hook = "perf.prefix-unary"
	// HookTaggedTemplate runs on every tagged template expression.
	HookTaggedTemplate rule.Hook = "perf.tagged-template"
	// HookReturn runs on every return statement.
	HookReturn rule.Hook = "perf.return"
	// HookNew runs on every new expression.
	HookNew rule.Hook = "perf.new"
	// HookAssignment runs on every binary expression whose operator is `=`.
	HookAssignment rule.Hook = "perf.assignment"
	// HookBlock runs on every block and on the source file, before the node's own hook, when the policy sets
	// parallelReads.
	HookBlock rule.Hook = "perf.block"
	// HookNode runs on every node after the node's own hook, except in test sources.
	HookNode rule.Hook = "perf.node"
	// HookFileEnd runs once after the walk.
	HookFileEnd rule.Hook = "perf.file-end"
	// HookFileEndFull runs once after HookFileEnd, except in test sources.
	HookFileEndFull rule.Hook = "perf.file-end-full"
)

// order lists the entry names of each hook in the order analyze.ts calls them. A name is the module path below
// lib/performance, `#`, and the function analyze.ts imports from it. An entry that analyze.ts calls only under a
// per-file condition (`if (checkDrizzle)`) ports that condition as its Guard.
//
// A name with a `:part` suffix is one part of the function before the colon, for a function whose body belongs to
// more than one porting unit: the parts stand next to each other in the order the function runs them, and the unit
// that owns the rest of the function registers the plain name.
//
// This table is the port of the dispatch in analyze.ts. Change it only together with analyze.ts.
var order = map[rule.Hook][]string{
	HookCall: {
		"orm/last-insert-id#checkLastInsertId", // guard: hasLastInsertId
		"async/awaits#checkPromiseAwait",
		"collections/sort-extreme#checkSortExtreme",
		"datastores/postgres#checkPostgresCall",
		"datastores/redis#checkRedisCall",
		"request/password-hashing#checkPasswordHashing",
		"datastores/pg-integrity#checkPgIntegrity",
		"orm/prisma#checkPrismaCall",
		"orm/prisma-integrity#checkPrismaIntegrity",
		"query-loops/dependent-writes#checkDependentWrites",
		"orm/drizzle#checkDrizzleCall",                    // guard: checkDrizzle
		"orm/drizzle-write-preflight#checkWritePreflight", // guard: checkDrizzle
		"orm/orm-queries#checkOrmQuery",
		"orm/typeorm-transaction-loops#createTransactionLoopCheck", // guard: the factory returned a check
		"request/node-fs#checkNodeBlockingCall",
		// checkCollectionCall switches on the method name, so at most one of its parts acts on a call.
		"collections/collections#checkCollectionCall",
		"collections/collections#checkCollectionCall:filter", // checkFilterExistence
		"collections/collections#checkCollectionCall:shift",  // checkArrayDrain
		"datastores/pooling#checkPoolCreation",
		"index-rules/index-rules#checkIndexUsage",
		// callRules, in array order.
		"query-loops/service-loops#check",
		"request/http-timeouts#check",
		"request/http-client-timeouts#check",
		"async/literal-awaits#check",
		"orm/typeorm-updates#check",
		"query-loops/queue-loops#check",
		"request/upload-limits#check",
		"orm/prisma-aggregates#check",
		"query-loops/transaction-io#check",
		"request/pure-js-hashing#check",
		"orm/page-counts#check",
		"orm/typeorm-unused-count#check",
		"orm/orm-unused-count#check",
		"datastores/redis-keys#check",
		"query-loops/guard-queries#check",
		"async/await-before-early-exit#check",
		// checkUnhandledResult: discarded-error-result first, floating-promises only when it reported nothing.
		"analyze#checkUnhandledResult",
		"orm/find-then-create#check",
		"orm/unbounded-list-queries#check",
		"collections/memory-growth#check",
		"collections/list-overfetch#check",
		"orm/prisma-wide-projection#check",
		"orm/offset-pagination#check",
		"collections/list-counts#check",
		"query-loops/notification-loops#check",
		"request/llm-max-tokens#check",
		"datastores/session-store#check",
		"orm/cartesian-includes#check",
		"orm/cartesian-joined-graphs#check",
		"async/retry-backoff#check",
		"collections/json-clone#check",
		"async/async-errors#check",
		"async/stream-errors#check",
		"orm/mongoose-patterns#check",
		"orm/mongodb-uncast-id#check",
		"orm/pool-last-insert-id#check",
		"orm/instance-load-then-save#check",
		"request/request-heavy-work#check",
		"request/backend-mastery#check",
		"orm/row-materialization#checkRowReads:count-for-existence", // checkCountForExistence, which runs first
		"orm/row-materialization#checkRowReads",
		"query-loops/library-transaction-escape#checkLibraryTransactionEscape",
		"orm/unfiltered-writes#check",
	},
	HookPrefixUnary: {
		"async/stream-errors#check",
	},
	HookTaggedTemplate: {
		"index-rules/index-rules#checkIndexUsage",
		"orm/prisma#checkPrismaRawTemplate",
		"datastores/postgres-js#checkPostgresJsTemplate",
		"query-loops/library-transaction-escape#checkLibraryTransactionEscape",
		"orm/orm-queries#checkOrmTaggedQuery",
		"orm/postgres-js-paging#check",
		"orm/unfiltered-writes#checkTemplate",
	},
	HookReturn: {
		"async/promise-return-escapes-catch#checkPromiseReturnEscapesCatch",
		"async/return-in-finally#checkReturnInFinally",
		"async/return-newline#checkReturnNewline",
	},
	HookNew: {
		"datastores/pooling#checkPoolCreation",
		"request/http-timeouts#checkAwsClient",
		"request/llm-sdk-calls#checkLangChainModel",
		"collections/regex-allocation#checkRebuiltRegExp", // guard: checkRegExp
	},
	HookAssignment: {
		"collections/collections#checkCollectionAssignment",
		"collections/memory-growth#checkAssignment",
	},
	HookBlock: {
		"query-loops/parallel-reads#checkParallelReads",
	},
	HookNode: {
		"frontend/frontend-perf#checkFrontendNode",
		"request/phase5-rules#checkPhase5PerfNode",
	},
	HookFileEnd: {
		"collections/workbook-decodes#checkWorkbookDecodes",
	},
	HookFileEndFull: {
		"frontend/next-fetch-waterfall#checkNextPageFetches",
		"request/backend-mastery#checkFileRouteWebhooks",
		"frontend/seo/seo-rules#checkSeoFile",
	},
}
