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
`;
  assert.deepEqual(reportedHandlers(body), ['mongoHit']);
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
