import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { paginationHeader, paginationStubs } from '../fixtures/schema/pagination-stubs.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'unbounded-list-query';

function findings(body: string) {
  return lint(paginationHeader + body, paginationStubs).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

function reportedHandlers(body: string): string[] {
  const lines = (paginationHeader + body).split('\n');
  return findings(body).map((finding) => /function (\w+)/.exec(lines[(finding.line ?? 0) - 1])?.[1] ?? '?');
}

test('reports unlimited Knex, Objection and Kysely lists as contextual and stays quiet when bounded', () => {
  const body = `
export async function knexHit(req: Request, res: typeof response) { res.json(await db('users').where('active', true).orderBy('name')); }
export async function knexFromHit(req: Request, res: typeof response) { res.json(await db.select('id').from('users')); }
export async function knexLimit(req: Request, res: typeof response) { res.json(await db('users').where('active', true).limit(20)); }
export async function knexPinned(req: Request, res: typeof response) { res.json(await db('users').where('id', req.query.id)); }
export async function knexColumnCount(req: Request, res: typeof response) { res.json(await db('users').column(db.raw('count(*) as total'))); }
export async function knexHeld(req: Request, res: typeof response) { const q = db('users').where('active', true); q.limit(20); res.json(await q); }
export async function knexCount(req: Request, res: typeof response) { res.json(await db('users').count('id')); }
export async function objectionHit(req: Request, res: typeof response) { res.json(await Person.query().where('active', true).withGraphFetched('pets')); }
export async function objectionPage(req: Request, res: typeof response) { res.json(await Person.query().where('active', true).page(0, 20)); }
export async function objectionById(req: Request, res: typeof response) { res.json(await Person.query().findById(req.query.id)); }
export async function kyselyHit(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().orderBy('name').execute()); }
export async function kyselyLimit(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().limit(20).execute()); }
export async function kyselyCount(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').select((eb: any) => eb.fn.count('id')).execute()); }
export async function kyselyPinned(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().where('id', '=', req.query.id).execute()); }
export async function kyselyFirst(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().executeTakeFirst()); }
`;
  assert.deepEqual(reportedHandlers(body), ['knexHit', 'knexFromHit', 'objectionHit', 'kyselyHit']);
  assert.ok(findings(body).every((finding) => finding.contextualReason));
});

test('reports an unlimited MongoDB find().toArray() and stays quiet with a limit or an _id filter', () => {
  const body = `
export async function mongoHit(req: Request, res: typeof response) { res.json(await users.find({ name: 'a' }).sort({ name: 1 }).toArray()); }
export async function mongoLimit(req: Request, res: typeof response) { res.json(await users.find({}).limit(20).toArray()); }
export async function mongoOption(req: Request, res: typeof response) { res.json(await users.find({}, { limit: 20 }).toArray()); }
export async function mongoShorthand(req: Request, res: typeof response) { const limit = 20; res.json(await users.find({}, { limit }).toArray()); }
export async function mongoById(req: Request, res: typeof response) { res.json(await users.find({ _id: req.query.id }).toArray()); }
export async function mongoNegativeId(req: Request, res: typeof response) { res.json(await users.find({ _id: { $ne: req.query.id } }).toArray()); }
export async function mongoEqualId(req: Request, res: typeof response) { res.json(await users.find({ _id: { $eq: req.query.id } }).toArray()); }
`;
  assert.deepEqual(reportedHandlers(body), ['mongoHit', 'mongoNegativeId']);
});

test('reports a mysql2 and a better-sqlite3 SELECT without LIMIT, and stays quiet on LIMIT, counts and id lookups', () => {
  const body = `
const listAll = sqlite.prepare('SELECT * FROM users');
export async function mysqlHit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users')); }
export async function mysqlRows(req: Request, res: typeof response) { const [rows] = await mysql.query('SELECT * FROM users'); res.json(rows); }
export async function mysqlRowCount(req: Request, res: typeof response) { const [rows] = await mysql.query('SELECT * FROM users'); res.json(rows.length); }
export async function mysqlScalar(req: Request, res: typeof response) { res.json(await mysql.query('SELECT 1')); }
export async function mysqlRowsKey(req: Request, res: typeof response) { const [rows] = await mysql.query('SELECT * FROM users'); res.json({ rows: [] }); }
export async function mysqlLimit(req: Request, res: typeof response) { res.json(await mysql.execute('SELECT * FROM users LIMIT 20')); }
export async function mysqlPinned(req: Request, res: typeof response) { res.json(await mysql.execute('SELECT * FROM users WHERE id = ?', [req.query.id])); }
export function sqliteHit(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT name FROM users').all()); }
export function sqliteConst(req: Request, res: typeof response) { res.json(listAll.all()); }
export function sqliteLimit(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT name FROM users LIMIT ?').all(20)); }
export function sqliteCount(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT count(*) FROM users').all()); }
`;
  assert.deepEqual(reportedHandlers(body), ['mysqlHit', 'mysqlRows', 'sqliteHit', 'sqliteConst']);
});

test('reports a postgres.js select without limit, and stays quiet on limits, fragments and unreturned rows', () => {
  const body = `
declare const maybeLimit: postgres.PendingQuery<object[]>;
export async function postgresHit(req: Request, res: typeof response) { res.json(await sql\`select * from users where active = \${true}\`); }
export async function postgresColumns(req: Request, res: typeof response) { res.json(await sql\`select \${sql(['id', 'name'])} from users\`); }
export async function postgresLimit(req: Request, res: typeof response) { res.json(await sql\`select * from users limit 20\`); }
export async function postgresFetchNext(req: Request, res: typeof response) { res.json(await sql\`select * from users order by id fetch next 20 rows only\`); }
export async function postgresFragment(req: Request, res: typeof response) { res.json(await sql\`select * from users \${sql\`limit 20\`}\`); }
export async function postgresVariable(req: Request, res: typeof response) { res.json(await sql\`select * from users \${maybeLimit}\`); }
export async function postgresPinned(req: Request, res: typeof response) { res.json(await sql\`select * from users where id = \${req.query.id}\`); }
export async function postgresUnreturned(req: Request, res: typeof response) { const rows = await sql\`select * from users\`; res.json(rows.length); }
`;
  assert.deepEqual(reportedHandlers(body), ['postgresHit', 'postgresColumns']);
  assert.ok(findings(body).every((finding) => finding.contextualReason));
});

test('reads bare Knex tables and non-equality id filters as lists', () => {
  const body = `
export async function knexBare(req: Request, res: typeof response) { res.json(await db('users')); }
export async function knexBareHeld(req: Request, res: typeof response) { const query = db('users'); res.json(await query.limit(20)); }
export async function knexWhereNot(req: Request, res: typeof response) { res.json(await db('users').whereNot('id', req.query.id)); }
export async function knexNotEqual(req: Request, res: typeof response) { res.json(await db('users').where('id', '!=', req.query.id)); }
export async function knexEqual(req: Request, res: typeof response) { res.json(await db('users').where('id', '=', req.query.id)); }
export async function kyselyGreater(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().where('id', '>', req.query.id).execute()); }
export async function kyselyIn(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().where('id', 'in', ['a', 'b']).execute()); }
`;
  assert.deepEqual(reportedHandlers(body), ['knexBare', 'knexWhereNot', 'knexNotEqual', 'kyselyGreater']);
});

test('reads MongoDB skip, a zero limit, request page sizes and request id lists', () => {
  const body = `
export async function mongoSkip(req: Request, res: typeof response) { res.json(await users.find({}).skip(20).toArray()); }
export async function mongoZeroLimit(req: Request, res: typeof response) { res.json(await users.find({}).limit(0).toArray()); }
export async function mongoZeroOption(req: Request, res: typeof response) { res.json(await users.find({}, { limit: 0 }).toArray()); }
export async function mongoSkipLimit(req: Request, res: typeof response) { res.json(await users.find({}).skip(20).limit(20).toArray()); }
export async function mongoRequestLimit(req: Request, res: typeof response) { res.json(await users.find({}, { limit: Number(req.query.limit) }).toArray()); }
export async function mongoCappedLimit(req: Request, res: typeof response) { res.json(await users.find({}, { limit: Math.min(Number(req.query.limit), 100) }).toArray()); }
export async function mongoRequestIds(req: Request, res: typeof response) { res.json(await users.find({ _id: { $in: req.query.ids } }).toArray()); }
export async function mongoMixedRequestIds(req: Request, res: typeof response) { res.json(await users.find({ _id: { $in: req.query.ids, $ne: req.query.id } }).toArray()); }
export async function mongoMixedLiteralIds(req: Request, res: typeof response) { res.json(await users.find({ _id: { $in: ['a', 'b'], $ne: req.query.id } }).toArray()); }
export async function mongoLiteralIds(req: Request, res: typeof response) { res.json(await users.find({ _id: { $in: ['a', 'b'] } }).toArray()); }
export async function mongoCheckedIds(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await users.find({ _id: { $in: req.query.ids } }).toArray()); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'mongoSkip',
    'mongoZeroLimit',
    'mongoZeroOption',
    'mongoRequestLimit',
    'mongoRequestIds',
    'mongoMixedRequestIds',
  ]);
});

test('only exact ID predicates pin a builder and a broad OR restores a list', () => {
  const body = `
export async function pinned(req: Request, res: typeof response) { res.json(await db('users').andWhere('id', req.query.id)); }
export async function twoIds(req: Request, res: typeof response) { res.json(await db('users').where('id', 1).orWhere('id', 2)); }
export async function broad(req: Request, res: typeof response) { res.json(await db('users').where('id', 1).orWhere('active', true)); }
export async function range(req: Request, res: typeof response) { res.json(await db('users').whereBetween('id', [1, 50000])); }
export async function pattern(req: Request, res: typeof response) { res.json(await db('users').whereLike('id', 'a%')); }
export async function nullable(req: Request, res: typeof response) { res.json(await db('users').whereNull('id')); }
export async function raw(req: Request, res: typeof response) { res.json(await db('users').whereRaw('id > 1')); }
export async function ref(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().whereRef('id', '=', 'owner').execute()); }`;
  assert.deepEqual(reportedHandlers(body), ['broad', 'range', 'pattern', 'nullable', 'raw', 'ref']);
});

test('only dominating request length checks cap builder ID lists', () => {
  const body = `
export async function sibling(req: Request, res: typeof response) { if (req.query.strict) { if (req.query.ids.length > 100) return; } res.json(await db('users').whereIn('id', req.query.ids)); }
export async function nested(req: Request, res: typeof response) { function check() { if (req.query.ids.length > 100) return; } res.json(await db('users').whereIn('id', req.query.ids)); }
export async function capped(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').whereIn('id', req.query.ids)); }`;
  assert.deepEqual(reportedHandlers(body), ['sibling', 'nested']);
});

test('mysql2 destructured rows returned through a service reach the response', () => {
  const body = `
async function rowsList() { const [rows] = await mysql.query('SELECT * FROM users'); return rows; }
async function rowsCount() { const [rows] = await mysql.query('SELECT * FROM users'); return rows.length; }
export async function list(req: Request, res: typeof response) { res.json(await rowsList()); }
export async function count(req: Request, res: typeof response) { res.json(await rowsCount()); }`;
  assert.deepEqual(reportedHandlers(body), ['rowsList']);
});

test('intersecting builder ID lists require all request lists to be uncapped', () => {
  const body = `
export async function knexTwo(req: Request, res: typeof response) { res.json(await db('users').whereIn('id', req.query.ids).whereIn('id', req.query.otherIds)); }
export async function kyselyTwo(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().where('id', 'in', req.query.ids).where('id', 'in', req.query.otherIds).execute()); }
export async function objectionTwo(req: Request, res: typeof response) { res.json(await Person.query().whereIn('id', req.query.ids).whereIn('id', req.query.otherIds)); }
export async function oneGuarded(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').whereIn('id', req.query.ids).whereIn('id', req.query.otherIds)); }
export async function oneLiteral(req: Request, res: typeof response) { res.json(await db('users').whereIn('id', req.query.ids).whereIn('id', ['a'])); }
export async function broadOr(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').whereIn('id', req.query.ids).orWhere('status', 'public')); }
export async function broadOrIn(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').whereIn('id', req.query.ids).orWhereIn('status', ['public'])); }
export async function oneMoreId(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').whereIn('id', req.query.ids).orWhere('id', 'one-more')); }
export async function fixedOrIds(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').whereIn('id', req.query.ids).orWhereIn('id', ['first', 'second'])); }
export async function ambiguousOr(req: Request, res: typeof response) { res.json(await db('users').whereIn('id', req.query.ids).orWhere('name', 'admin').whereIn('id', req.query.otherIds)); }
`;
  assert.deepEqual(reportedHandlers(body), ['knexTwo', 'kyselyTwo', 'objectionTwo', 'broadOr', 'broadOrIn']);
});

test('MongoDB reads request ID lists through shorthand and spreads and treats a possible zero as unlimited', () => {
  const body = `
const unlimited = 0;
declare const optionalPageSize: 20 | undefined;
export async function shorthandIds(req: Request, res: typeof response) { const $in = req.query.ids; res.json(await users.find({ _id: { $in } }).toArray()); }
export async function spreadIds(req: Request, res: typeof response) { res.json(await users.find({ _id: { $in: ['a', ...req.query.ids] } }).toArray()); }
export async function boundedSpread(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await users.find({ _id: { $in: ['a', ...req.query.ids] } }).toArray()); }
export async function zeroAlias(req: Request, res: typeof response) { res.json(await users.find({}).limit(unlimited).toArray()); }
export async function zeroOptionAlias(req: Request, res: typeof response) { const limit = unlimited; res.json(await users.find({}, { limit }).toArray()); }
export async function zeroBranch(req: Request, res: typeof response) { res.json(await users.find({}).limit(req.query.all ? 0 : 20).toArray()); }
export async function overridesCap(req: Request, res: typeof response) { res.json(await users.find({}).limit(20).limit(unlimited).toArray()); }
export async function undefinedOption(req: Request, res: typeof response) { res.json(await users.find({}, { limit: undefined }).toArray()); }
export async function optionalOption(req: Request, res: typeof response) { res.json(await users.find({}, { limit: optionalPageSize }).toArray()); }
export async function negativeLimit(req: Request, res: typeof response) { res.json(await users.find({}).limit(-20).toArray()); }
export async function overridesZero(req: Request, res: typeof response) { res.json(await users.find({}).limit(unlimited).limit(20).toArray()); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'shorthandIds',
    'spreadIds',
    'zeroAlias',
    'zeroOptionAlias',
    'zeroBranch',
    'overridesCap',
    'undefinedOption',
    'optionalOption',
  ]);
});

test('reads SQL code without comments and quoted text, and WITH ... SELECT lists', () => {
  const body = `
export async function sqlCommentLimit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users -- limit 10')); }
export async function sqlQuotedCount(req: Request, res: typeof response) { res.json(await mysql.query("SELECT * FROM users WHERE note = 'count('")); }
export async function sqlCte(req: Request, res: typeof response) { res.json(await mysql.query('WITH active AS (SELECT id FROM users WHERE active = 1) SELECT * FROM active')); }
export async function sqlCteLimit(req: Request, res: typeof response) { res.json(await mysql.query('WITH active AS (SELECT id FROM users) SELECT * FROM active LIMIT 20')); }
export async function sqlCteDelete(req: Request, res: typeof response) { res.json(await mysql.query('WITH old AS (SELECT id FROM users) DELETE FROM users')); }
export async function sqlLimitComment(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users LIMIT 10 -- first page')); }
export async function postgresRequestLimit(req: Request, res: typeof response) { res.json(await sql\`select * from users limit \${Number(req.query.limit)}\`); }
export async function postgresCappedLimit(req: Request, res: typeof response) { res.json(await sql\`select * from users limit \${Math.min(Number(req.query.limit), 100)}\`); }
`;
  assert.deepEqual(reportedHandlers(body), ['sqlCommentLimit', 'sqlQuotedCount', 'sqlCte', 'postgresRequestLimit']);
});

test('reads only the outer SELECT of a CTE and its actual limit', () => {
  const body = `
export async function limitedCte(req: Request, res: typeof response) { res.json(await mysql.query('WITH snapshot AS (SELECT * FROM users LIMIT 20) SELECT * FROM users')); }
export async function cteScalar(req: Request, res: typeof response) { res.json(await mysql.query('WITH snapshot AS (SELECT * FROM users) SELECT 1')); }
export async function cteCount(req: Request, res: typeof response) { res.json(await mysql.query('WITH snapshot AS (SELECT * FROM users) SELECT COUNT(*) FROM snapshot')); }
export async function mysqlEscape(req: Request, res: typeof response) { res.json(await mysql.query("SELECT * FROM users WHERE note = 'can\\\\'t LIMIT this string'")); }
export async function mysqlHashComment(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users # LIMIT 5')); }
export async function mysqlQuotedTable(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM \`LIMIT\`')); }
export async function mysqlCteColumns(req: Request, res: typeof response) { res.json(await mysql.query('WITH snapshot(id) AS (SELECT id FROM users) SELECT * FROM snapshot')); }
export async function postgresCommentLimit(req: Request, res: typeof response) { res.json(await sql\`select * from users limit /* page size */ \${Number(req.query.limit)}\`); }
export async function postgresDecoyLimit(req: Request, res: typeof response) { res.json(await sql\`select * from users where id = /* limit */ \${Number(req.query.id)}\`); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'limitedCte',
    'mysqlEscape',
    'mysqlHashComment',
    'mysqlQuotedTable',
    'mysqlCteColumns',
    'postgresCommentLimit',
  ]);
});

test('reads uncapped builder ID lists with the same guards as other ID lists', () => {
  const body = `
export async function knexIds(req: Request, res: typeof response) { res.json(await db('users').where('id', 'in', req.query.ids)); }
export async function objectionIds(req: Request, res: typeof response) { res.json(await Person.query().where('id', 'in', req.query.ids)); }
export async function kyselyIds(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().where('id', 'in', req.query.ids).execute()); }
export async function knexFixedIds(req: Request, res: typeof response) { res.json(await db('users').where('id', 'in', ['first', 'second'])); }
export async function cappedIds(req: Request, res: typeof response) { if (req.query.ids.length > 100) return; res.json(await db('users').where('id', 'in', req.query.ids)); }
`;
  assert.deepEqual(reportedHandlers(body), ['knexIds', 'objectionIds', 'kyselyIds']);
});

test('projection and filter subqueries do not cap the outer SELECT', () => {
  const body = `
export async function predicateLimit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT id FROM users WHERE category IN (SELECT category FROM flags LIMIT 2)')); }
export async function projectedCount(req: Request, res: typeof response) { res.json(await mysql.query('SELECT id, (SELECT count(*) FROM orders) AS total FROM users')); }
export async function scalarSubquery(req: Request, res: typeof response) { res.json(await mysql.query('SELECT (SELECT 1 FROM users LIMIT 1)')); }
export async function derivedLimit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM (SELECT * FROM users LIMIT 20) AS sampled')); }
export async function joinsDerivedLimit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM (SELECT * FROM users LIMIT 20) AS sampled CROSS JOIN roles')); }
export async function joinsDerivedFilter(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM (SELECT * FROM users WHERE id = ?) AS u, roles')); }
export async function mysqlAdjacentMinus(req: Request, res: typeof response) { res.json(await mysql.query('SELECT 2--1 AS score FROM users')); }
export async function outerCount(req: Request, res: typeof response) { res.json(await mysql.query('SELECT COALESCE(COUNT(*), 0) FROM users')); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'predicateLimit',
    'projectedCount',
    'joinsDerivedLimit',
    'joinsDerivedFilter',
    'mysqlAdjacentMinus',
  ]);
});

test('preserves CTE bounds, primary-key IN subqueries, identifier dollar quotes, and disjunctive ID-list caps', () => {
  const body = `
export async function referencedLimitedCte(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH recent AS (SELECT * FROM users LIMIT 10) SELECT * FROM recent').all()); }
export async function unusedLimitedCte(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH recent AS (SELECT * FROM users LIMIT 10) SELECT * FROM other_table').all()); }
export async function pkInLimitedSubquery(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users WHERE id IN (SELECT user_id FROM orders LIMIT 5)')); }
export async function nonUniqueInLimitedSubquery(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users WHERE category IN (SELECT category FROM orders LIMIT 5)')); }
export async function dollarInIdentifier(req: Request, res: typeof response) { res.json(await sqlite.prepare('SELECT * FROM users$tag$ LIMIT 10').all()); }
export async function cappedOrWhereInIds(req: Request, res: typeof response) { const ids = Array.isArray(req.query.ids) ? req.query.ids.slice(0, 20) : []; const otherIds = Array.isArray(req.query.otherIds) ? req.query.otherIds.slice(0, 20) : []; res.json(await db('users').whereIn('id', ids).orWhereIn('id', otherIds)); }
export async function uncappedOrWhereInIds(req: Request, res: typeof response) { const ids = Array.isArray(req.query.ids) ? req.query.ids.slice(0, 20) : []; res.json(await db('users').whereIn('id', ids).orWhereIn('id', req.query.otherIds)); }
`;
  assert.deepEqual(reportedHandlers(body), ['unusedLimitedCte', 'nonUniqueInLimitedSubquery', 'uncappedOrWhereInIds']);
});

test('MongoDB honours narrowed limit types, unique _id filters, and cursor limit overrides', () => {
  const body = `
declare function chooseSize(): 0 | 20;
declare function maybeSize(): 20 | undefined;
export async function guardedZeroLimit(req: Request, res: typeof response) { const size: 0 | 20 = chooseSize(); if (size === 0) return res.json([]); res.json(await users.find({}).limit(size).toArray()); }
export async function guardedOptionLimit(req: Request, res: typeof response) { const size: 20 | undefined = maybeSize(); if (size === undefined) return res.json([]); res.json(await users.find({}, { limit: size }).toArray()); }
export async function unguardedZeroLimit(req: Request, res: typeof response) { const zero = 0; res.json(await users.find({}).limit(zero).toArray()); }
export async function uniqueIdWithRequestOptionLimit(req: Request, res: typeof response) { res.json(await users.find({ _id: 'known-id' }, { limit: Number(req.query.limit) }).toArray()); }
export async function emptyFilterWithRequestOptionLimit(req: Request, res: typeof response) { res.json(await users.find({}, { limit: Number(req.query.limit) }).toArray()); }
export async function cursorLimitOverridesOptionLimit(req: Request, res: typeof response) { res.json(await users.find({}, { limit: Number(req.query.limit) }).limit(20).toArray()); }
`;
  assert.deepEqual(reportedHandlers(body), ['unguardedZeroLimit', 'emptyFilterWithRequestOptionLimit']);
});

test('bounds repeated CTE dependency analysis and preserves alternative-step indices with orWhere equality', () => {
  const chain = Array.from(
    { length: 24 },
    (_, i) => `c${i + 1} AS (SELECT id FROM c${i} WHERE id IN (SELECT id FROM c${i}))`,
  ).join(', ');
  const unboundedChainSql = `WITH c0 AS (SELECT id FROM users), ${chain} SELECT id FROM c24`;
  const boundedChainSql = `WITH c0 AS (SELECT id FROM users LIMIT 10), ${chain} SELECT id FROM c24`;
  const body = `
export async function repeatedUnboundedCte(req: Request, res: typeof response) { res.json(await sqlite.prepare('${unboundedChainSql}').all()); }
export async function repeatedBoundedCte(req: Request, res: typeof response) { res.json(await sqlite.prepare('${boundedChainSql}').all()); }
export async function cappedOrWhereInWithPinnedOrWhere(req: Request, res: typeof response) { const ids = Array.isArray(req.query.ids) ? req.query.ids.slice(0, 20) : []; const otherIds = Array.isArray(req.query.otherIds) ? req.query.otherIds.slice(0, 20) : []; res.json(await db('users').whereIn('id', ids).orWhereIn('id', otherIds).orWhere('id', 1)); }
export async function broadOrWhereAfterCappedLists(req: Request, res: typeof response) { const ids = Array.isArray(req.query.ids) ? req.query.ids.slice(0, 20) : []; const otherIds = Array.isArray(req.query.otherIds) ? req.query.otherIds.slice(0, 20) : []; res.json(await db('users').whereIn('id', ids).orWhereIn('id', otherIds).orWhere('email', req.query.email)); }
`;
  assert.deepEqual(reportedHandlers(body), ['repeatedUnboundedCte', 'broadOrWhereAfterCappedLists']);
});

test('handles CTE column lists, quoted identifiers, and multiple ID-list filters with OR branches', () => {
  const body = `
export async function cteWithColumnListBounded(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH recent (id, name) AS (SELECT id, name FROM users LIMIT 10) SELECT * FROM recent').all()); }
export async function cteWithColumnListUnbounded(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH recent (id, name) AS (SELECT id, name FROM users) SELECT * FROM recent').all()); }
export async function quotedCteBounded(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH "recent" AS (SELECT * FROM users LIMIT 10) SELECT * FROM "recent"').all()); }
export async function quotedIdLookup(req: Request, res: typeof response) { res.json(await sqlite.prepare('SELECT * FROM users WHERE "id" = ?').all()); }
export async function multiIdListWithBroadOr(req: Request, res: typeof response) { const a = Array.isArray(req.query.a) ? req.query.a.slice(0, 10) : []; const b = Array.isArray(req.query.b) ? req.query.b.slice(0, 10) : []; res.json(await db('users').whereIn('id', a).whereIn('id', b).orWhere('active', true)); }
export async function multiIdListWithUncappedOr(req: Request, res: typeof response) { const a = Array.isArray(req.query.a) ? req.query.a.slice(0, 10) : []; const b = Array.isArray(req.query.b) ? req.query.b.slice(0, 10) : []; res.json(await db('users').whereIn('id', a).whereIn('id', b).orWhereIn('id', req.query.c)); }
export async function multiIdListWithCappedOr(req: Request, res: typeof response) { const a = Array.isArray(req.query.a) ? req.query.a.slice(0, 10) : []; const b = Array.isArray(req.query.b) ? req.query.b.slice(0, 10) : []; const c = Array.isArray(req.query.c) ? req.query.c.slice(0, 10) : []; res.json(await db('users').whereIn('id', a).whereIn('id', b).orWhereIn('id', c)); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'cteWithColumnListUnbounded',
    'multiIdListWithBroadOr',
    'multiIdListWithUncappedOr',
  ]);
});

test('treats SQLite CTE names as case-insensitive across quoting, shadowing, and duplicate-name rejection', () => {
  const body = `
export async function sqliteDuplicateCaseInsensitiveCte(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH recent AS (SELECT * FROM users LIMIT 10), "Recent" AS (SELECT * FROM users) SELECT * FROM recent').all()); }
export async function sqliteCaseInsensitiveQuotedCteBounded(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH "Recent" AS (SELECT * FROM users LIMIT 10) SELECT * FROM recent').all()); }
export async function sqliteInnerCteShadowsOuterQuotedBounded(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH "Recent" AS (SELECT * FROM users), page AS (WITH recent AS (SELECT * FROM users LIMIT 10) SELECT * FROM "Recent") SELECT * FROM page').all()); }
export async function sqliteInnerCteShadowsOuterQuotedUnbounded(req: Request, res: typeof response) { res.json(await sqlite.prepare('WITH "Recent" AS (SELECT * FROM users LIMIT 10), page AS (WITH recent AS (SELECT * FROM users) SELECT * FROM "Recent") SELECT * FROM page').all()); }
`;
  assert.deepEqual(reportedHandlers(body), ['sqliteInnerCteShadowsOuterQuotedUnbounded']);
});

test('keeps distinct quoted PostgreSQL CTE names separate across scopes and lookups', () => {
  const body = `
export async function postgresDistinctQuotedCteBounded(req: Request, res: typeof response) { res.json(await sql\`WITH recent AS (SELECT * FROM users LIMIT 10), "Recent" AS (SELECT * FROM users) SELECT * FROM recent\`); }
export async function postgresDistinctQuotedCteUnbounded(req: Request, res: typeof response) { res.json(await sql\`WITH recent AS (SELECT * FROM users LIMIT 10), "Recent" AS (SELECT * FROM users) SELECT * FROM "Recent"\`); }
export async function postgresQuotedOuterNotShadowedByLowercaseInner(req: Request, res: typeof response) { res.json(await sql\`WITH "Recent" AS (SELECT * FROM users), page AS (WITH recent AS (SELECT * FROM users LIMIT 10) SELECT * FROM "Recent") SELECT * FROM page\`); }
export async function postgresQuotedCteNotMatchedByUnquoted(req: Request, res: typeof response) { res.json(await sql\`WITH "Recent" AS (SELECT * FROM users LIMIT 10) SELECT * FROM recent\`); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'postgresDistinctQuotedCteUnbounded',
    'postgresQuotedOuterNotShadowedByLowercaseInner',
    'postgresQuotedCteNotMatchedByUnquoted',
  ]);
});

test('tracks CTE cycle detection by resolved definition rather than normalized name alone', () => {
  const body = `
export function sqliteNestedSameNormalizedCteBounded(req: Request, res: typeof response) { res.json(sqlite.prepare('WITH "Recent" AS (WITH recent AS (SELECT * FROM users LIMIT 10) SELECT * FROM recent) SELECT * FROM "Recent"').all()); }
export function sqliteNestedSameNormalizedCteUnbounded(req: Request, res: typeof response) { res.json(sqlite.prepare('WITH "Recent" AS (WITH recent AS (SELECT * FROM users) SELECT * FROM recent) SELECT * FROM "Recent"').all()); }
export function sqliteRecursiveCteCycle(req: Request, res: typeof response) { res.json(sqlite.prepare('WITH RECURSIVE recent AS (SELECT * FROM recent) SELECT * FROM recent').all()); }
export function sqliteCrossScopeCteCycle(req: Request, res: typeof response) { res.json(sqlite.prepare('WITH a AS (WITH b AS (SELECT * FROM a) SELECT * FROM b) SELECT * FROM a').all()); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'sqliteNestedSameNormalizedCteUnbounded',
    'sqliteRecursiveCteCycle',
    'sqliteCrossScopeCteCycle',
  ]);
});
