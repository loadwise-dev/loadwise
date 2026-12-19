// Port of lib/reliability/rule-ids.ts.
package coreresource2

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// Namespace is the module's export list (`import * as ruleIds`): the rule id lists, the known set and the impact and
// description records. Go has no mutable module constants, so RuleIDs builds it.
type Namespace struct {
	SourceRules    []string
	MigrationRules []string
	ContractRules  []string
	PolyglotRules  []string
	KnownRules     *jskit.Set[string]
	// ImpactByRule and DescriptionByRule keep the insertion order of the TypeScript records.
	ImpactByRule      *jskit.Map[string, model.ImpactLevel]
	DescriptionByRule *jskit.Map[string, string]
}

// Rules about code that crashes, loses data or silently misbehaves at runtime: unhandled async failures, error
// handling, races and integrity, external-call resilience, migration lock and outage risks, and breaking API changes.
// The source rules are reported by the shared TypeScript pass; migrations and contracts by their own subcommands.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func sourceRules() []string {
	return []string{
		"angular-async-effect-callback",
		"angular-signal-mutated-in-place",
		"assignment-in-condition",
		"async-array-predicate",
		"async-callback-unhandled-rejection",
		"async-promise-executor",
		"async-route-unhandled-rejection",
		"browser-not-closed",
		"check-then-update-race",
		"child-process-without-error-listener",
		"crlf-unsafe-line-split",
		"db-pool-client-not-released",
		"discarded-error-result",
		"discarded-file-write-count",
		"drizzle-unfiltered-write",
		"drizzle-write-preflight",
		"error-logged-without-stack",
		"error-rethrown-without-cause",
		"expo-env-missing-prefix",
		"file-handle-not-closed",
		"find-then-create-race",
		"floating-promise",
		"http-call-without-timeout",
		"interval-not-cleared",
		"invalid-typeof-comparison",
		"json-parse-unguarded",
		"lit-state-mutated-in-place",
		"loop-index-past-length",
		"lossy-same-file-text-rewrite",
		"mongodb-uncast-id",
		"mongoose-aggregate-uncast-id",
		"mysql-last-insert-id-on-pool",
		"mysql-session-on-pool",
		"nan-comparison",
		"next-server-env-in-client",
		"numeric-array-default-sort",
		"orm-transaction-client-escape",
		"orm-unfiltered-write",
		"parse-failure-resets-file",
		"payment-missing-idempotency-key",
		"pg-advisory-lock-session",
		"pg-listen-session",
		"pg-transaction-on-pool",
		"pool-without-connection-timeout",
		"prisma-dependent-writes",
		"prisma-read-modify-write",
		"prisma-transaction-client-escape",
		"promise-return-escapes-catch",
		"query-runner-not-released",
		"react-async-effect-callback",
		"react-effect-sets-state-every-render",
		"react-list-missing-key",
		"react-state-mutated-in-place",
		"redis-incr-then-expire",
		"request-number-unvalidated",
		"retry-without-backoff",
		"return-in-finally",
		"return-newline",
		"same-file-stream-truncation",
		"solid-async-effect-callback",
		"solid-effect-writes-read-signal",
		"solid-signal-mutated-in-place",
		"sql-insert-truncated-at-semicolon",
		"stream-pipe-unhandled-error",
		"svelte-async-effect-callback",
		"swallowed-error",
		"switch-not-exhaustive",
		"test-cleanup-after-await",
		"throw-non-error",
		"typeorm-transaction-client-escape",
		"unbounded-promise-all",
		"uncaught-exception-continues",
		"unchecked-json-cast",
		"unguarded-boundary-access",
		"unreachable-code",
		"upload-without-size-limit",
		"vite-env-missing-prefix",
		"vue-async-effect-callback",
		"webhook-missing-idempotency-check",
	}
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func migrationRules() []string {
	return []string{
		"migration-breaking-drop",
		"migration-breaking-rename",
		"migration-column-type-rewrite",
		"migration-concurrent-in-transaction",
		"migration-constraint-not-valid",
		"migration-constraint-without-index",
		"migration-index-not-concurrent",
		"migration-missing-lock-timeout",
		"migration-mysql-lock-unspecified",
		"migration-mysql-table-copy",
		"migration-not-null-without-default",
		"migration-set-not-null-scan",
		"migration-sqlserver-offline-index",
		"migration-table-access-exclusive-lock",
		"migration-table-rewrite-command",
		"migration-unparsed",
		"migration-volatile-default",
	}
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func contractRules() []string {
	return []string{
		"api-enum-value-removed",
		"api-removed-field",
		"api-removed-operation",
		"api-required-input",
		"api-type-changed",
	}
}

// Rules the ast-grep polyglot scan reports from polyglot/reliability.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func polyglotRules() []string {
	return []string{
		"csharp-async-void",
		"csharp-disposable-without-using",
		"csharp-sync-task-wait-in-async",
		"go-defer-before-error-check",
		"go-error-discarded",
		"go-http-call-without-deadline",
		"go-http-response-body-not-closed",
		"go-sql-rows-leaked",
		"go-sql-rows-unchecked-err",
		"java-resource-without-try",
		"java-shared-date-format",
		"kotlin-run-blocking-in-suspend",
		"python-bare-except",
		"python-file-not-closed",
		"python-mutated-mutable-default",
		"python-requests-without-timeout",
		"python-swallowed-exception",
		"rust-blocking-std-in-async",
		"rust-mutex-guard-across-await",
		"rust-unwrap-in-production",
	}
}

// Impact levels (see lib/shared/reporting/impact-levels.ts) for every rule id a reliability finding can carry. README criteria:
// critical is data loss, an outage or a lock risk in production; high a crash, lost failure or race that a normal
// request can hit; medium a failure that needs an unusual input or condition; low a hygiene issue.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func impactByRule() *jskit.Map[string, model.ImpactLevel] {
	impacts := jskit.NewMap[string, model.ImpactLevel]()
	impacts.Set("angular-async-effect-callback", model.ImpactLevelMedium)
	impacts.Set("angular-signal-mutated-in-place", model.ImpactLevelHigh)
	impacts.Set("api-enum-value-removed", model.ImpactLevelHigh)
	impacts.Set("api-removed-field", model.ImpactLevelHigh)
	impacts.Set("api-removed-operation", model.ImpactLevelCritical)
	impacts.Set("api-required-input", model.ImpactLevelHigh)
	impacts.Set("api-type-changed", model.ImpactLevelHigh)
	impacts.Set("assignment-in-condition", model.ImpactLevelHigh)
	impacts.Set("async-array-predicate", model.ImpactLevelHigh)
	impacts.Set("async-callback-unhandled-rejection", model.ImpactLevelHigh)
	impacts.Set("async-promise-executor", model.ImpactLevelHigh)
	impacts.Set("async-route-unhandled-rejection", model.ImpactLevelHigh)
	impacts.Set("browser-not-closed", model.ImpactLevelHigh)
	impacts.Set("check-then-update-race", model.ImpactLevelHigh)
	impacts.Set("child-process-without-error-listener", model.ImpactLevelHigh)
	impacts.Set("crlf-unsafe-line-split", model.ImpactLevelMedium)
	impacts.Set("csharp-async-void", model.ImpactLevelHigh)
	impacts.Set("csharp-disposable-without-using", model.ImpactLevelMedium)
	impacts.Set("csharp-sync-task-wait-in-async", model.ImpactLevelMedium)
	impacts.Set("db-pool-client-not-released", model.ImpactLevelHigh)
	impacts.Set("discarded-error-result", model.ImpactLevelHigh)
	impacts.Set("discarded-file-write-count", model.ImpactLevelHigh)
	impacts.Set("drizzle-unfiltered-write", model.ImpactLevelCritical)
	impacts.Set("drizzle-write-preflight", model.ImpactLevelMedium)
	impacts.Set("error-logged-without-stack", model.ImpactLevelLow)
	impacts.Set("error-rethrown-without-cause", model.ImpactLevelLow)
	impacts.Set("expo-env-missing-prefix", model.ImpactLevelHigh)
	impacts.Set("file-handle-not-closed", model.ImpactLevelHigh)
	impacts.Set("find-then-create-race", model.ImpactLevelHigh)
	impacts.Set("floating-promise", model.ImpactLevelHigh)
	impacts.Set("go-defer-before-error-check", model.ImpactLevelHigh)
	impacts.Set("go-error-discarded", model.ImpactLevelHigh)
	impacts.Set("go-http-call-without-deadline", model.ImpactLevelLow)
	impacts.Set("go-http-response-body-not-closed", model.ImpactLevelMedium)
	impacts.Set("go-sql-rows-leaked", model.ImpactLevelHigh)
	impacts.Set("go-sql-rows-unchecked-err", model.ImpactLevelHigh)
	impacts.Set("http-call-without-timeout", model.ImpactLevelHigh)
	impacts.Set("interval-not-cleared", model.ImpactLevelMedium)
	impacts.Set("invalid-typeof-comparison", model.ImpactLevelHigh)
	impacts.Set("java-resource-without-try", model.ImpactLevelHigh)
	impacts.Set("java-shared-date-format", model.ImpactLevelMedium)
	impacts.Set("json-parse-unguarded", model.ImpactLevelMedium)
	impacts.Set("kotlin-run-blocking-in-suspend", model.ImpactLevelLow)
	impacts.Set("lit-state-mutated-in-place", model.ImpactLevelHigh)
	impacts.Set("loop-index-past-length", model.ImpactLevelHigh)
	impacts.Set("lossy-same-file-text-rewrite", model.ImpactLevelHigh)
	impacts.Set("migration-breaking-drop", model.ImpactLevelCritical)
	impacts.Set("migration-breaking-rename", model.ImpactLevelHigh)
	impacts.Set("migration-column-type-rewrite", model.ImpactLevelCritical)
	impacts.Set("migration-concurrent-in-transaction", model.ImpactLevelHigh)
	impacts.Set("migration-constraint-not-valid", model.ImpactLevelHigh)
	impacts.Set("migration-constraint-without-index", model.ImpactLevelHigh)
	impacts.Set("migration-index-not-concurrent", model.ImpactLevelCritical)
	impacts.Set("migration-missing-lock-timeout", model.ImpactLevelHigh)
	impacts.Set("migration-mysql-lock-unspecified", model.ImpactLevelHigh)
	impacts.Set("migration-mysql-table-copy", model.ImpactLevelCritical)
	impacts.Set("migration-not-null-without-default", model.ImpactLevelHigh)
	impacts.Set("migration-set-not-null-scan", model.ImpactLevelHigh)
	impacts.Set("migration-sqlserver-offline-index", model.ImpactLevelHigh)
	impacts.Set("migration-table-access-exclusive-lock", model.ImpactLevelHigh)
	impacts.Set("migration-table-rewrite-command", model.ImpactLevelCritical)
	impacts.Set("migration-unparsed", model.ImpactLevelLow)
	impacts.Set("migration-volatile-default", model.ImpactLevelHigh)
	impacts.Set("mongodb-uncast-id", model.ImpactLevelHigh)
	impacts.Set("mongoose-aggregate-uncast-id", model.ImpactLevelHigh)
	impacts.Set("mysql-last-insert-id-on-pool", model.ImpactLevelHigh)
	impacts.Set("mysql-session-on-pool", model.ImpactLevelCritical)
	impacts.Set("nan-comparison", model.ImpactLevelHigh)
	impacts.Set("next-server-env-in-client", model.ImpactLevelHigh)
	impacts.Set("numeric-array-default-sort", model.ImpactLevelMedium)
	impacts.Set("orm-transaction-client-escape", model.ImpactLevelCritical)
	impacts.Set("orm-unfiltered-write", model.ImpactLevelCritical)
	impacts.Set("parse-failure-resets-file", model.ImpactLevelHigh)
	impacts.Set("payment-missing-idempotency-key", model.ImpactLevelHigh)
	impacts.Set("pg-advisory-lock-session", model.ImpactLevelHigh)
	impacts.Set("pg-listen-session", model.ImpactLevelHigh)
	impacts.Set("pg-transaction-on-pool", model.ImpactLevelCritical)
	impacts.Set("pool-without-connection-timeout", model.ImpactLevelMedium)
	impacts.Set("prisma-dependent-writes", model.ImpactLevelHigh)
	impacts.Set("prisma-read-modify-write", model.ImpactLevelCritical)
	impacts.Set("prisma-transaction-client-escape", model.ImpactLevelCritical)
	impacts.Set("promise-return-escapes-catch", model.ImpactLevelHigh)
	impacts.Set("python-bare-except", model.ImpactLevelMedium)
	impacts.Set("python-file-not-closed", model.ImpactLevelMedium)
	impacts.Set("python-mutated-mutable-default", model.ImpactLevelMedium)
	impacts.Set("python-requests-without-timeout", model.ImpactLevelLow)
	impacts.Set("python-swallowed-exception", model.ImpactLevelMedium)
	impacts.Set("query-runner-not-released", model.ImpactLevelCritical)
	impacts.Set("react-async-effect-callback", model.ImpactLevelMedium)
	impacts.Set("react-effect-sets-state-every-render", model.ImpactLevelHigh)
	impacts.Set("react-list-missing-key", model.ImpactLevelMedium)
	impacts.Set("react-state-mutated-in-place", model.ImpactLevelHigh)
	impacts.Set("redis-incr-then-expire", model.ImpactLevelMedium)
	impacts.Set("request-number-unvalidated", model.ImpactLevelMedium)
	impacts.Set("retry-without-backoff", model.ImpactLevelMedium)
	impacts.Set("return-in-finally", model.ImpactLevelHigh)
	impacts.Set("return-newline", model.ImpactLevelHigh)
	impacts.Set("rust-blocking-std-in-async", model.ImpactLevelMedium)
	impacts.Set("rust-mutex-guard-across-await", model.ImpactLevelMedium)
	impacts.Set("rust-unwrap-in-production", model.ImpactLevelMedium)
	impacts.Set("same-file-stream-truncation", model.ImpactLevelHigh)
	impacts.Set("solid-async-effect-callback", model.ImpactLevelMedium)
	impacts.Set("solid-effect-writes-read-signal", model.ImpactLevelHigh)
	impacts.Set("solid-signal-mutated-in-place", model.ImpactLevelHigh)
	impacts.Set("sql-insert-truncated-at-semicolon", model.ImpactLevelHigh)
	impacts.Set("stream-pipe-unhandled-error", model.ImpactLevelHigh)
	impacts.Set("svelte-async-effect-callback", model.ImpactLevelMedium)
	impacts.Set("swallowed-error", model.ImpactLevelMedium)
	impacts.Set("switch-not-exhaustive", model.ImpactLevelMedium)
	impacts.Set("test-cleanup-after-await", model.ImpactLevelMedium)
	impacts.Set("throw-non-error", model.ImpactLevelMedium)
	impacts.Set("typeorm-transaction-client-escape", model.ImpactLevelCritical)
	impacts.Set("unbounded-promise-all", model.ImpactLevelHigh)
	impacts.Set("uncaught-exception-continues", model.ImpactLevelHigh)
	impacts.Set("unchecked-json-cast", model.ImpactLevelMedium)
	impacts.Set("unguarded-boundary-access", model.ImpactLevelMedium)
	impacts.Set("unreachable-code", model.ImpactLevelMedium)
	impacts.Set("upload-without-size-limit", model.ImpactLevelHigh)
	impacts.Set("vite-env-missing-prefix", model.ImpactLevelHigh)
	impacts.Set("vue-async-effect-callback", model.ImpactLevelMedium)
	impacts.Set("webhook-missing-idempotency-check", model.ImpactLevelMedium)
	return impacts
}

// One-line summaries of every rule above, used where a rule needs a fixed name (SARIF shortDescription) rather than
// the per-site finding message. The README row for each rule has the full evidence.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
func descriptionByRule() *jskit.Map[string, string] {
	descriptions := jskit.NewMap[string, string]()
	descriptions.Set("angular-async-effect-callback", "An async Angular effect() reads a signal after its first await, so the effect never re-runs when it changes.")
	descriptions.Set("angular-signal-mutated-in-place", "The value of an Angular signal is mutated in place, so the signal sees the same reference and notifies no reader.")
	descriptions.Set("api-enum-value-removed", "An enum value or string-literal option that clients could send was removed.")
	descriptions.Set("api-removed-field", "A response field, GraphQL type, field, argument or union member, or returned DTO property was removed.")
	descriptions.Set("api-removed-operation", "An OpenAPI operation or a GraphQL Query, Mutation or Subscription field was removed.")
	descriptions.Set("api-required-input", "A request field, parameter or GraphQL argument is new and required, or became required.")
	descriptions.Set("api-type-changed", "A field or parameter changed type, or a GraphQL type changed nullability in a breaking direction.")
	descriptions.Set("assignment-in-condition", "A condition assigns with = where a comparison was probably meant.")
	descriptions.Set("async-array-predicate", "A native synchronous array predicate definitely returns a promise.")
	descriptions.Set("async-callback-unhandled-rejection", "An async callback given to an event emitter, timer or scheduler may leave a rejection unhandled.")
	descriptions.Set("async-promise-executor", "The built-in Promise constructor is given an async executor.")
	descriptions.Set("async-route-unhandled-rejection", "An Express 4 async route handler has no error handling, so a rejection never reaches the error middleware.")
	descriptions.Set("browser-not-closed", "A Playwright or Puppeteer browser is not closed in a finally block, so an error leaves the process running.")
	descriptions.Set("check-then-update-race", "A numeric field or Redis value is read, changed in JavaScript and written back without a lock, losing concurrent updates.")
	descriptions.Set("child-process-without-error-listener", "A child process can fail to start before emitting exit. Handle its failure through an error listener or an exec callback.")
	descriptions.Set("crlf-unsafe-line-split", "Splitting file text on a bare newline leaves carriage returns on CRLF lines and can change exact comparisons.")
	descriptions.Set("csharp-async-void", "An async void method cannot be awaited and can crash the process on unhandled exceptions.")
	descriptions.Set("csharp-disposable-without-using", "A C# stream, connection or other IDisposable is created without using, so an exception leaks it.")
	descriptions.Set("csharp-sync-task-wait-in-async", "A C# async method waits synchronously on a recognized Task parameter.")
	descriptions.Set("db-pool-client-not-released", "A locally held database connection, transaction or session can leave its scope without being released.")
	descriptions.Set("discarded-error-result", "A call discards a typed Either or Result that can carry a failure as a value.")
	descriptions.Set("discarded-file-write-count", "A chunk-writing loop discards the byte count returned by a low-level Node write.")
	descriptions.Set("drizzle-unfiltered-write", "A Drizzle update or delete executes without an effective where clause.")
	descriptions.Set("drizzle-write-preflight", "A separate existence check before a Drizzle write can race with another request.")
	descriptions.Set("error-logged-without-stack", "A catch block logs only error.message, or passes the error after a pino message, so the stack trace is lost.")
	descriptions.Set("error-rethrown-without-cause", "A catch block throws a new error without the caught one, so the original message and stack are lost.")
	descriptions.Set("expo-env-missing-prefix", "Expo app code reads an env variable Expo does not inline, such as a custom EXPO_ variable or a destructured EXPO_PUBLIC_ variable.")
	descriptions.Set("file-handle-not-closed", "A FileHandle from fs/promises open() is not closed on every path, leaking a file descriptor.")
	descriptions.Set("find-then-create-race", "A lookup by key is followed by an insert with that key, with no unique constraint to stop duplicates.")
	descriptions.Set("floating-promise", "A caller may ignore an asynchronous failure or continue before the work finishes.")
	descriptions.Set("go-defer-before-error-check", "A Go defer closes a resource before its error is checked, so a failed open dereferences nil.")
	descriptions.Set("go-error-discarded", "A Go error result is assigned to the blank identifier and never checked.")
	descriptions.Set("go-http-call-without-deadline", "A Go HTTP handler calls net/http without a local request timeout or deadline.")
	descriptions.Set("go-http-response-body-not-closed", "A Go function reads the contents of a locally owned HTTP response without closing its body.")
	descriptions.Set("go-sql-rows-leaked", "A Go database/sql Rows iterator exits successfully before exhaustion without closing.")
	descriptions.Set("go-sql-rows-unchecked-err", "A Go database/sql Rows loop returns success without checking an iteration error.")
	descriptions.Set("http-call-without-timeout", "An outgoing HTTP call has no timeout or abort signal.")
	descriptions.Set("interval-not-cleared", "A setInterval handle is discarded or never cleared, so the timer outlives its owner.")
	descriptions.Set("invalid-typeof-comparison", "A typeof result is compared to a string typeof never returns, so the check never matches.")
	descriptions.Set("java-resource-without-try", "A Java stream, reader or connection is opened outside try-with-resources, so an exception leaks it.")
	descriptions.Set("java-shared-date-format", "A shared Java SimpleDateFormat is used without visible synchronization.")
	descriptions.Set("json-parse-unguarded", "JSON.parse reads outside input without a local catch. Malformed input throws unless a caller handles the error.")
	descriptions.Set("kotlin-run-blocking-in-suspend", "A direct coroutine runBlocking call blocks the thread of a suspend function.")
	descriptions.Set("lit-state-mutated-in-place", "A Lit reactive property is mutated in place with no reassignment or requestUpdate(), so the element does not re-render.")
	descriptions.Set("loop-index-past-length", "A loop runs its index up to and including length, so the last pass reads past the end.")
	descriptions.Set("lossy-same-file-text-rewrite", "A caller-selected file is decoded permissively as UTF-8 and overwritten after a text edit.")
	descriptions.Set("migration-breaking-drop", "A migration drops a column or table that running code may still use.")
	descriptions.Set("migration-breaking-rename", "A migration renames a column or table that running code may still use.")
	descriptions.Set("migration-column-type-rewrite", "A migration changes a column type in a way that rewrites the table.")
	descriptions.Set("migration-concurrent-in-transaction", "A CONCURRENTLY index statement runs inside a transaction, where PostgreSQL rejects it.")
	descriptions.Set("migration-constraint-not-valid", "A constraint is added and validated in one step instead of NOT VALID first.")
	descriptions.Set("migration-constraint-without-index", "A unique or primary key constraint builds its index while blocking writes.")
	descriptions.Set("migration-index-not-concurrent", "A PostgreSQL index is built without CONCURRENTLY, blocking writes to the table.")
	descriptions.Set("migration-missing-lock-timeout", "A migration statement takes a lock with no lock_timeout set.")
	descriptions.Set("migration-mysql-lock-unspecified", "A MySQL ALTER does not state its LOCK level.")
	descriptions.Set("migration-mysql-table-copy", "A MySQL ALTER copies the whole table.")
	descriptions.Set("migration-not-null-without-default", "A NOT NULL column is added without a default, which fails once rows exist.")
	descriptions.Set("migration-set-not-null-scan", "SET NOT NULL scans the whole table while holding a lock.")
	descriptions.Set("migration-sqlserver-offline-index", "A SQL Server rowstore index may be built offline on an existing table.")
	descriptions.Set("migration-table-access-exclusive-lock", "LOCK TABLE takes an ACCESS EXCLUSIVE lock on an existing PostgreSQL table.")
	descriptions.Set("migration-table-rewrite-command", "A migration runs VACUUM FULL, CLUSTER or REINDEX, which rewrites or locks the table.")
	descriptions.Set("migration-unparsed", "A migration statement could not be parsed and needs a manual review.")
	descriptions.Set("migration-volatile-default", "A column is added with a volatile default, which rewrites the table.")
	descriptions.Set("mongodb-uncast-id", "A MongoDB driver filter compares an ObjectId _id to an uncast string.")
	descriptions.Set("mongoose-aggregate-uncast-id", "A Mongoose aggregate $match compares _id to an uncast string instead of an ObjectId.")
	descriptions.Set("mysql-last-insert-id-on-pool", "SELECT LAST_INSERT_ID() runs on a pool, so it can read the ID from another connection than the INSERT.")
	descriptions.Set("mysql-session-on-pool", "A MySQL transaction statement or session lock is sent through a pool, so it lands on a connection other callers reuse.")
	descriptions.Set("nan-comparison", "A value is compared to NaN with an equality operator, which is never true.")
	descriptions.Set("next-server-env-in-client", "A 'use client' file reads a process.env variable without the NEXT_PUBLIC_ prefix, so it is unavailable in the browser by default.")
	descriptions.Set("numeric-array-default-sort", "An array of numbers is sorted without a comparator.")
	descriptions.Set("orm-transaction-client-escape", "A write inside a database transaction runs on the outer handle instead of the transaction.")
	descriptions.Set("orm-unfiltered-write", "An ORM, query builder or SQL driver update or delete runs without any filter, so it changes every row.")
	descriptions.Set("parse-failure-resets-file", "A write after a read or parse failure can replace unreadable contents at the same path.")
	descriptions.Set("payment-missing-idempotency-key", "A Stripe, Adyen or PayPal call that moves money has no idempotency key, so a retry can charge, refund or pay out twice.")
	descriptions.Set("pg-advisory-lock-session", "A PostgreSQL session can return to the pool while it holds an advisory lock.")
	descriptions.Set("pg-listen-session", "A PostgreSQL listener connection can return to the pool while it is still subscribed.")
	descriptions.Set("pg-transaction-on-pool", "A transaction statement is sent to a pool, so its statements can run on different connections.")
	descriptions.Set("pool-without-connection-timeout", "A pg pool or client, built directly or by TypeORM or Drizzle, sets no connection timeout, so it waits forever.")
	descriptions.Set("prisma-dependent-writes", "Adjacent Prisma creates pass a value from the first record into the next write.")
	descriptions.Set("prisma-read-modify-write", "A Prisma read feeds a numeric update of the same row, losing concurrent updates.")
	descriptions.Set("prisma-transaction-client-escape", "A Prisma call inside an interactive transaction uses the outer client instead of the transaction client.")
	descriptions.Set("promise-return-escapes-catch", "Returning a promise directly from a protected try block can bypass its catch on rejection.")
	descriptions.Set("python-bare-except", "A bare except also catches SystemExit and KeyboardInterrupt, hiding shutdowns and bugs.")
	descriptions.Set("python-file-not-closed", "A Python function returns the contents of a locally opened file without closing its handle.")
	descriptions.Set("python-mutated-mutable-default", "A function directly mutates an object shared as a default argument between calls.")
	descriptions.Set("python-requests-without-timeout", "A direct Python requests call has no visible timeout or streaming policy.")
	descriptions.Set("python-swallowed-exception", "A Python except block only passes, so the failure is dropped silently.")
	descriptions.Set("query-runner-not-released", "A TypeORM QueryRunner is not released in a finally block, so an error leaks its pooled connection.")
	descriptions.Set("react-async-effect-callback", "An async function is passed to useEffect, so its promise is treated as the cleanup function and its errors go unhandled.")
	descriptions.Set("react-effect-sets-state-every-render", "An effect with no dependency array sets state to a new value on every run, so the component re-renders forever.")
	descriptions.Set("react-list-missing-key", "An element or fragment returned from .map() has no key prop, so React cannot track items when the list changes.")
	descriptions.Set("react-state-mutated-in-place", "A useState value is mutated in place and passed to its own setter, so React sees the same reference and skips the re-render.")
	descriptions.Set("redis-incr-then-expire", "A Redis counter increment and its expire on the same key are two round trips and not atomic.")
	descriptions.Set("request-number-unvalidated", "A number parsed from request input reaches a query or calculation with no NaN or range check.")
	descriptions.Set("retry-without-backoff", "A retry loop calls the network again with no delay between attempts.")
	descriptions.Set("return-in-finally", "Returning from finally can replace a pending return value or suppress a thrown error.")
	descriptions.Set("return-newline", "A line break after return ends the statement before the apparent return value.")
	descriptions.Set("rust-blocking-std-in-async", "An async Rust function directly executes a synchronous standard-library call.")
	descriptions.Set("rust-mutex-guard-across-await", "A standard Rust MutexGuard remains live across an await.")
	descriptions.Set("rust-unwrap-in-production", "Rust code outside tests calls unwrap(), turning an Err or None into a panic.")
	descriptions.Set("same-file-stream-truncation", "Connected Node read and write streams use the same file with truncating flags.")
	descriptions.Set("solid-async-effect-callback", "An async Solid createEffect reads a signal after its first await, so the effect never re-runs when it changes.")
	descriptions.Set("solid-effect-writes-read-signal", "A Solid effect sets a signal it also reads to a new value on every run, so it schedules itself forever.")
	descriptions.Set("solid-signal-mutated-in-place", "The value of a Solid signal is mutated in place, so the signal sees the same reference and nothing updates.")
	descriptions.Set("sql-insert-truncated-at-semicolon", "A SQL dump parser ends INSERT values at a semicolon inside quoted text.")
	descriptions.Set("stream-pipe-unhandled-error", "A stream is piped with .pipe() and no error handling, so a stream error can crash the process or leak the file.")
	descriptions.Set("svelte-async-effect-callback", "An async Svelte $effect reads state after its first await, so the effect never re-runs when that state changes.")
	descriptions.Set("swallowed-error", "A catch block drops the error and the code after the try carries on as if it succeeded.")
	descriptions.Set("switch-not-exhaustive", "A switch over a union or enum has no default and misses members, so the missing value leaves the result undefined.")
	descriptions.Set("test-cleanup-after-await", "A test waits before cleaning up a local resource, so a rejection can leave it running.")
	descriptions.Set("throw-non-error", "A string, number or object literal is thrown instead of an Error, so there is no stack trace.")
	descriptions.Set("typeorm-transaction-client-escape", "A write inside a TypeORM transaction goes through a repository not bound to it.")
	descriptions.Set("unbounded-promise-all", "An unbounded Promise.all batch can overload downstream services or retain too many promises even when a queue limits active work.")
	descriptions.Set("uncaught-exception-continues", "An uncaughtException handler neither exits nor rethrows, so the process keeps running in an undefined state.")
	descriptions.Set("unchecked-json-cast", "Parsed JSON, a response body or a request body is cast to a type without a schema check or type guard.")
	descriptions.Set("unguarded-boundary-access", "A nested property is read from outside input or a lookup that can be missing, so absent data throws a TypeError.")
	descriptions.Set("unreachable-code", "Statements follow a return, throw, break or continue in the same block and never run.")
	descriptions.Set("upload-without-size-limit", "A multer, Nest, busboy or h3 upload parser has no file size limit.")
	descriptions.Set("vite-env-missing-prefix", "Code reads an import.meta.env variable without the VITE_ prefix, so Vite leaves it undefined.")
	descriptions.Set("vue-async-effect-callback", "An async Vue watchEffect reads a ref after its first await, so the watcher never re-runs when it changes.")
	descriptions.Set("webhook-missing-idempotency-check", "A webhook route inserts rows without visible atomic deduplication by event ID.")
	return descriptions
}

func RuleIDs() Namespace {
	source, migration, contract, polyglot := sourceRules(), migrationRules(), contractRules(), polyglotRules()
	// One --ignore list is shared by every command, so a CI script can pass the same flags to each of them.
	known := jskit.NewSet[string]()
	for _, list := range [][]string{source, migration, contract, polyglot} {
		for _, id := range list {
			known.Add(id)
		}
	}
	return Namespace{
		SourceRules:       source,
		MigrationRules:    migration,
		ContractRules:     contract,
		PolyglotRules:     polyglot,
		KnownRules:        known,
		ImpactByRule:      impactByRule(),
		DescriptionByRule: descriptionByRule(),
	}
}
