---
id: orm-query-in-loop
title: orm-query-in-loop
description: "An ORM, query builder or driver call (TypeORM, Sequelize, Mongoose, Knex, mysql2, MongoDB and more) runs once per loop item."
checker: performance
group: "ORM and query integrity checks"
impact: high
fixable: inline
related: [drizzle-query-in-loop, typeorm-transaction-in-loop, orm-count-materialization, typeorm-existence-materialization, typeorm-wide-projection]
---

## What it flags

For a dependency typed as `Pick<ReturnType<typeof factory>, 'findOne'>`, Loadwise can follow a direct factory delegation to an awaited Knex read. Check which implementation the caller supplies at runtime. A different implementation can satisfy the same TypeScript interface.

`orm-query-in-loop`, `drizzle-query-in-loop` and `orm-count-materialization` preserve the distinction between building a lazy statement and executing it. Counts with pagination, grouping, joins, hooks or scopes need particular care. TypeORM checks also identify entity reads used only for existence (`typeorm-existence-materialization`), unused wide columns in a direct DTO projection (`typeorm-wide-projection`), and a loop calling a local private helper that starts a transaction (`typeorm-transaction-in-loop`). Before changing a projection or an existence check, verify entity-load side effects. For per-row transactions, check rollback, ordering and error reporting before batching. The adapters recognize specific typed APIs. Custom methods with the same name, raw queries and wrappers often have different semantics.

### Libraries covered

The checker looks for evidence of the client or builder behind each call. When driver types are missing, it can still recognize some clients from their imports, type annotations or construction in source.

- TypeORM `Repository` reads, `Repository` and `EntityManager` writes (`save`, `insert`, `update`, `delete`, `upsert`, `increment`, `decrement`, `softDelete`, `remove`, `softRemove`, `restore`, `recover`), and raw `query` text on a repository, `EntityManager`, `DataSource` or `QueryRunner` that starts with `UPDATE` or `DELETE`.
- Sequelize `Model` reads, plus `create`, `update`, `destroy`, `upsert`, `save`, `increment` and `decrement`. For reads and writes alike, an inline `where` that already holds an array of keys or `[Op.in]` is a batch.
- Mongoose `Model` and `Query` reads, `Model` writes (`create`, `updateOne`, `updateMany`, `replaceOne`, `deleteOne`, `deleteMany`, `findOneAndUpdate`, `findByIdAndUpdate`, `findOneAndDelete`, `findByIdAndDelete`, `findOneAndReplace`) and `Document.save()`. Query writes count only once awaited or executed. An inline `$in` filter on a `find`, `countDocuments` or `distinct` read, or on an `updateMany` or `deleteMany` write, is a batch. `create()` and `save()` findings are contextual, because they run save middleware that `insertMany()` and `bulkWrite()` skip.
- MikroORM `EntityManager` and `EntityRepository` reads, plus `insert`, `nativeInsert`, `nativeUpdate`, `nativeDelete`, `upsert`, `flush`, `persistAndFlush` and `removeAndFlush`. An inline `nativeUpdate` or `nativeDelete` filter (on an `EntityManager` or a repository) with an array value is a batch.
- Knex builders that are awaited or otherwise consumed, including `insert`, `update` and `del` chains on a typed connection. A read with `whereIn('id', chunk)` can already batch the keys in the current chunk. A loop over individual IDs that passes `whereIn('id', [id])` still makes a query per ID.
- Kysely `execute()`, `executeTakeFirst()` and `executeTakeFirstOrThrow()` on select, insert, update and delete builders. `values(rows)` with an array and `where(column, 'in', ids)` are batches.
- Objection `Model.query()` and `$query()` chains that are awaited, reported once per chain. `findByIds(ids)`, `whereIn(column, ids)` and `insert(rows)` with an array are batches.
- mysql2 `query()` and `execute()` on a `Connection`, `Pool` or `PoolConnection` (promise or callback API) in a loop over a collection. `query()` statements with `IN (?)` or `VALUES ?`, session and schema commands, and a statement that is the loop item itself are skipped.
- MongoDB driver `Collection` `findOne`, `countDocuments`, `distinct`, `insertOne`, `updateOne`, `updateMany`, `replaceOne`, `deleteOne`, `deleteMany` and `findOneAnd*`, and a cursor's `toArray()`, in a loop over a collection. An inline `$in` filter on `find` (through cursor modifiers such as `sort`), a leading aggregation `$match`, `countDocuments`, `distinct` or a `*Many` write is a batch.
- postgres.js (and `@vercel/postgres` and Neon) `` sql`...` `` tagged templates that are awaited in a loop over a collection. An array inside `any(...)` or `all(...)` (`= any(${ids})`) or passed to the `sql(rows)` helper is a batch, while an array bound to an array column (`values (${row.tags})`) still counts per item, and session and schema commands are skipped.

Drivers carry no schema, so for mysql2, MongoDB and postgres.js only loops that walk a collection are reported; a `while` loop that pages with a cursor stays quiet. Calls that already take a whole list, such as Sequelize `bulkCreate`, Mongoose and MongoDB `insertMany` and `bulkWrite`, and MikroORM `insertMany`, are never reported. Prisma, Drizzle and pg have their own rules (`prisma-query-in-loop`, `drizzle-query-in-loop`, `pg-query-in-loop`), and Redis commands are reported by `redis-command-in-loop`. better-sqlite3 is left out: it runs in process and synchronously, so a prepared statement per row costs no round trip. postgres.js `sql.unsafe()` and the `mysql` package are not recognized yet.

### Datastore reads

In JavaScript and TypeScript, `orm-query-in-loop` also reports these datastore reads repeated once per loop item, recognized from their package types and method names:

- Elasticsearch (`@elastic/elasticsearch`) and OpenSearch (`@opensearch-project/opensearch`) `Client` `get()` and `search()` calls. Use `mget` or `msearch` for independent reads.
- AWS SDK v3 DynamoDB point reads: `send(new GetItemCommand(...))` on a `DynamoDBClient`, or `send(new GetCommand(...))` on a `DynamoDBDocumentClient`. Deduplicate keys before issuing `BatchGetItem` or `BatchGetCommand` in supported batch sizes (duplicate keys cause a `ValidationException`), retry unprocessed keys, and map the returned items back to the original inputs.
- Supabase reads built from `from(...).select(...)` on a `SupabaseClient` that are awaited or otherwise consumed. Use one bounded PostgREST `.in(column, ids)` read; because Supabase caps responses at 1,000 rows by default, paginate with `range()` or otherwise confirm the response includes every matching row.

A Supabase read whose `.in()` filter already receives the loop's whole collection is skipped. A loop that passes the previous result back into the next call as a cursor (pagination continuation) is skipped too. Wrappers and custom clients with the same method names are not recognized.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "orm-query-in-loop": "off" }
}
```
