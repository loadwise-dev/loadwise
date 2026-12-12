import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { paginationHeader, paginationStubs } from '../fixtures/schema/pagination-stubs.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'orm-deep-offset';

function reportedHandlers(body: string): string[] {
  const source = paginationHeader + body;
  const lines = source.split('\n');
  return lint(source, paginationStubs)
    .filter((finding: Finding) => finding.ruleId === RULE_ID)
    .map((finding) => /function (\w+)/.exec(lines[(finding.line ?? 0) - 1])?.[1] ?? '?');
}

test('reports request offsets in Kysely, Objection, MongoDB and MikroORM, and stays quiet when capped', () => {
  const body = `
export async function kyselyHit(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().limit(20).offset(Number(req.query.offset)).execute()); }
export async function kyselyCapped(req: Request, res: typeof response) { res.json(await kysely.selectFrom('users').selectAll().limit(20).offset(Math.min(Number(req.query.offset), 1000)).execute()); }
export async function objectionOffsetHit(req: Request, res: typeof response) { res.json(await Person.query().limit(20).offset(Number(req.query.offset))); }
export async function objectionPageHit(req: Request, res: typeof response) { res.json(await Person.query().page(Number(req.query.page), 20)); }
export async function objectionPageCapped(req: Request, res: typeof response) { res.json(await Person.query().page(Math.min(Number(req.query.page), 50), 20)); }
export async function mongoSkipHit(req: Request, res: typeof response) { res.json(await users.find({}).skip(Number(req.query.offset)).limit(20).toArray()); }
export async function mongoOptionHit(req: Request, res: typeof response) { res.json(await users.find({}, { skip: Number(req.query.offset), limit: 20 }).toArray()); }
export async function mongoOptionSpread(req: Request, res: typeof response) { res.json(await users.find({}, { skip: Number(req.query.offset), ...{ skip: 0, limit: 20 } }).toArray()); }
export async function mongoOptionCapped(req: Request, res: typeof response) { res.json(await users.find({}, { skip: Math.min(Number(req.query.offset), 1000), limit: 20 }).toArray()); }
export async function mikroManagerHit(req: Request, res: typeof response) { res.json(await em.find('User', {}, { limit: 20, offset: Number(req.query.offset) })); }
export async function mikroRepositoryHit(req: Request, res: typeof response) { res.json(await repo.findAll({ limit: 20, offset: Number(req.query.offset) })); }
export async function mikroWhereOnly(req: Request, res: typeof response) { res.json(await repo.find({ offset: Number(req.query.offset) })); }
export async function mikroBuilderHit(req: Request, res: typeof response) { res.json(await mikroQb.limit(20, Number(req.query.offset)).getResultList()); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'kyselyHit',
    'objectionOffsetHit',
    'objectionPageHit',
    'mongoSkipHit',
    'mongoOptionHit',
    'mikroManagerHit',
    'mikroRepositoryHit',
    'mikroBuilderHit',
  ]);
});

test('an explicit pagination option after a spread takes precedence for MongoDB and MikroORM', () => {
  const body = `
declare const defaults: object;
export async function mongoHit(req: Request, res: typeof response) { res.json(await users.find({}, { ...defaults, skip: Number(req.query.offset) }).toArray()); }
export async function mikroHit(req: Request, res: typeof response) { res.json(await repo.findAll({ ...defaults, offset: Number(req.query.offset) })); }
export async function mongoUnknown(req: Request, res: typeof response) { res.json(await users.find({}, { skip: Number(req.query.offset), ...defaults }).toArray()); }
export async function mikroOverridden(req: Request, res: typeof response) { res.json(await repo.findAll({ offset: Number(req.query.offset), ...{ offset: 0 } })); }
`;
  assert.deepEqual(reportedHandlers(body), ['mongoHit', 'mikroHit']);
});

test('reports request offsets bound to mysql2, better-sqlite3 and postgres.js placeholders', () => {
  const body = `
export async function mysqlHit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users LIMIT ? OFFSET ?', [20, Number(req.query.offset)])); }
export async function mysqlPairHit(req: Request, res: typeof response) { res.json(await mysql.execute('SELECT * FROM users LIMIT ?, ?', [Number(req.query.offset), 20])); }
export async function mysqlHashComment(req: Request, res: typeof response) { res.json(await mysql.execute('SELECT * FROM users # offset ? ignored\\nLIMIT ? OFFSET ?', [20, Number(req.query.offset)])); }
export async function mysqlHashQuery(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM users # offset ? ignored\\nLIMIT ? OFFSET ?', [20, Number(req.query.offset)])); }
export async function mysqlQuotedHash(req: Request, res: typeof response) { res.json(await mysql.execute("SELECT 'hash # ?', id FROM users LIMIT ? OFFSET ?", [20, Number(req.query.offset)])); }
export async function mysqlQuotedOffset(req: Request, res: typeof response) { res.json(await mysql.execute("SELECT 'offset ?' AS label FROM users LIMIT ?", [Number(req.query.limit)])); }
export async function mysqlSpread(req: Request, res: typeof response) { res.json(await mysql.execute('SELECT * FROM users LIMIT ? OFFSET ?', [...[], Number(req.query.limit), 0])); }
export async function mysqlLimitOnly(req: Request, res: typeof response) { res.json(await mysql.execute('SELECT * FROM users LIMIT ?, ?', [0, Number(req.query.limit)])); }
export function sqliteHit(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT * FROM users LIMIT ? OFFSET ?').all(20, Number(req.query.offset))); }
export function sqliteCapped(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT * FROM users LIMIT ? OFFSET ?').all(20, Math.min(Number(req.query.offset), 1000))); }
export async function postgresHit(req: Request, res: typeof response) { res.json(await sql\`select * from users limit 20 offset \${Number(req.query.offset)}\`); }
export async function postgresCapped(req: Request, res: typeof response) { res.json(await sql\`select * from users limit 20 offset \${Math.min(Number(req.query.offset), 1000)}\`); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'mysqlHit',
    'mysqlPairHit',
    'mysqlHashComment',
    'mysqlHashQuery',
    'mysqlQuotedHash',
    'sqliteHit',
    'postgresHit',
  ]);
});

test('reads mysql2 identifier and SQLite numbered placeholders, prepared statements in a const and literal Objection pages', () => {
  const body = `
const pageOfUsers = sqlite.prepare('SELECT * FROM users LIMIT ? OFFSET ?');
export async function mysqlIdentifierHit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM ?? LIMIT 20 OFFSET ?', ['users', Number(req.query.offset)])); }
export async function mysqlIdentifierLimit(req: Request, res: typeof response) { res.json(await mysql.query('SELECT * FROM ?? LIMIT ? OFFSET 0', ['users', Number(req.query.limit)])); }
export function sqliteNumberedHit(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT * FROM users LIMIT ?2 OFFSET ?1').all(Number(req.query.offset), 20)); }
export function sqliteNumberedLimit(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT * FROM users LIMIT ?1 OFFSET ?2').all(Number(req.query.limit), 0)); }
export function sqliteConstHit(req: Request, res: typeof response) { res.json(pageOfUsers.all(20, Number(req.query.offset))); }
export function sqliteConstCapped(req: Request, res: typeof response) { res.json(pageOfUsers.all(20, Math.min(Number(req.query.offset), 1000))); }
export async function objectionDeepPage(req: Request, res: typeof response) { res.json(await Person.query().page(600, 20)); }
export async function objectionSeparatedPage(req: Request, res: typeof response) { res.json(await Person.query().page(20, 1_000)); }
export async function objectionRequestSize(req: Request, res: typeof response) { res.json(await Person.query().page(1, Number(req.query.limit))); }
export async function objectionConstantSize(req: Request, res: typeof response) { const size = 1_000; res.json(await Person.query().page(20, size)); }
export async function objectionFirstPage(req: Request, res: typeof response) { res.json(await Person.query().page(0, Number(req.query.limit))); }
export async function objectionCappedSize(req: Request, res: typeof response) { res.json(await Person.query().page(1, Math.min(Number(req.query.limit), 100))); }
export async function objectionShallowPage(req: Request, res: typeof response) { res.json(await Person.query().page(400, 20)); }
`;
  assert.deepEqual(reportedHandlers(body), [
    'mysqlIdentifierHit',
    'sqliteNumberedHit',
    'sqliteConstHit',
    'objectionDeepPage',
    'objectionSeparatedPage',
    'objectionRequestSize',
    'objectionConstantSize',
  ]);
});

test('Objection only calculates a literal depth when the page size is known', () => {
  const source =
    paginationHeader +
    `
    const page = 20_000, size = Number('0');
    Person.query().page(page, size);
    Person.query().page(page, 0);
    Person.query().page(page, 2);
    export async function load(req: Request, res: typeof response) {
      res.json(await Person.query().page(page, Number(req.query.limit)));
    }`;
  const findings = lint(source, paginationStubs).filter(({ ruleId }) => ruleId === RULE_ID);
  assert.equal(findings.length, 2);
  assert.match(findings[0].message, /is 40000/);
  assert.match(findings[1].message, /comes from request input/);
});

test('uses SQLite comment lexical rules for better-sqlite3 statements', () => {
  const body = `
export function sqliteCommentedOffset(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT id FROM users --OFFSET ?\\nWHERE name = ? LIMIT 20').all(req.query.id)); }
export function sqliteActualOffset(req: Request, res: typeof response) { res.json(sqlite.prepare('SELECT id FROM users --comment\\nLIMIT 20 OFFSET ?').all(Number(req.query.offset))); }
`;
  assert.deepEqual(reportedHandlers(body), ['sqliteActualOffset']);
});
