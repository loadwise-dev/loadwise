import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import { validateQueryPolicy } from '../../lib/performance/query-loops/query-policy.js';
import { main as securityMain } from '../../lib/security/cli.js';
import { tempProject } from '../shared/temp-project.js';
import { lint } from './helpers.js';

const policyInput = { kyselyScopes: { invoice: { field: 'organizationId', from: '@app/auth', export: 'requireOrg' } } };
const files = {
  'node_modules/@app/auth/index.d.ts': 'export declare function requireOrg(): string;',
  'node_modules/kysely/index.d.ts': `
    export declare class Kysely<DB> {
      selectFrom(table: keyof DB): SelectQueryBuilder;
      deleteFrom(table: keyof DB): DeleteQueryBuilder;
    }
    export declare class ExpressionBuilder<DB> {
      selectFrom(table: keyof DB): SelectQueryBuilder;
      exists(query: SelectQueryBuilder): boolean;
    }
    export declare class SelectQueryBuilder {
      selectAll(): this;
      select(columns: unknown): this;
      as(alias: string): { alias: string };
      where(...expression: unknown[]): this;
      innerJoin(...expression: unknown[]): this;
      limit(limit: number): this;
      union(query: SelectQueryBuilder): this;
      execute(): Promise<object[]>;
    }
    export declare class DeleteQueryBuilder {
      execute(): Promise<object[]>;
    }
  `,
};

test('Kysely policy distinguishes unscoped reads from ambiguous query construction', () => {
  const policy = validateQueryPolicy(policyInput);
  const source = `import { Kysely } from 'kysely';
import { requireOrg } from '@app/auth';
declare const db: Kysely<{invoice: object; publicData: object}>;
declare const fake: { selectFrom(table: string): { selectAll(): { execute(): void } } };
declare const dynamicTable: 'invoice' | 'publicData';
db.selectFrom('invoice').selectAll().where('organizationId', '=', requireOrg()).execute();
db.selectFrom('invoice').selectAll().execute();
db.selectFrom('invoice').selectAll().where('organizationId', '=', 'fixed').execute();
fake.selectFrom('invoice').selectAll().execute();
db.selectFrom('publicData').selectAll().execute();
db.selectFrom('invoice').selectAll().where(() => true).execute();
db.selectFrom(dynamicTable).selectAll().execute();
const builder = db.selectFrom('invoice').selectAll();
builder.execute();
db.selectFrom('invoice').select(['id', 'invoice.name']).where('invoice.organizationId', '=', requireOrg()).execute();
db.selectFrom('invoice').select(() => 'id').where('organizationId', '=', requireOrg()).execute();
`;
  const found = lint(source, files, policy).filter(({ ruleId }) => ruleId === 'kysely-scope-unverified');
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [7, false],
      [8, false],
      [11, true],
      [12, true],
      [14, true],
      [16, true],
    ],
  );
});

test('Kysely reads an aliased root table as a static table identity', () => {
  const policy = validateQueryPolicy(policyInput);
  const source = `import { Kysely } from 'kysely';
import { requireOrg } from '@app/auth';
declare const db: Kysely<{ invoice: object; publicData: object }>;
db.selectFrom('invoice as i').selectAll().where('i.organizationId', '=', requireOrg()).execute();
db.selectFrom('invoice as i').selectAll().where('organizationId', '=', requireOrg()).execute();
db.selectFrom('invoice as i').selectAll().execute();
db.selectFrom('invoice as i').selectAll().where('other.organizationId', '=', requireOrg()).execute();
db.selectFrom('publicData as p').selectAll().execute();
`;
  const found = lint(source, files, policy).filter(({ ruleId }) => ruleId === 'kysely-scope-unverified');
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, contextualReason]),
    [
      [6, undefined],
      [7, undefined],
    ],
  );
});

test('Kysely scope policy rejects unstable identifiers and incomplete policy entries', () => {
  assert.throws(
    () => validateQueryPolicy({ kyselyScopes: { invoice: { field: 'scope.id' } } }),
    /Invalid kyselyScopes/,
  );
});

test('Kysely scope proof keeps unrelated filters separate from tenant predicates', () => {
  const source = `import { Kysely } from 'kysely';
import { requireOrg } from '@app/auth';
declare const db: Kysely<{invoice: object}>;
db.selectFrom('invoice').where('organizationId', '=', requireOrg()).where('status', '!=', 'deleted').execute();
db.selectFrom('invoice').where('organizationId', '!=', requireOrg()).execute();
db.selectFrom('invoice').where('status', '!=', 'deleted').execute();
`;
  const found = lint(source, files, validateQueryPolicy(policyInput)).filter(
    ({ ruleId }) => ruleId === 'kysely-scope-unverified',
  );
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [5, true],
      [6, false],
    ],
  );
});

test('Kysely reports nested predicate reads independently of the outer table scope', () => {
  const source = `import { ExpressionBuilder, Kysely, SelectQueryBuilder } from 'kysely';
import { requireOrg } from '@app/auth';
type Tables = { invoice: object; publicData: object; audit: object };
declare const db: Kysely<Tables>;
declare const fake: { selectFrom(table: string): object };
declare const nestedTable: 'invoice' | 'audit';
declare const opaque: SelectQueryBuilder;
const nested = db.selectFrom('invoice').select('id');
const unrelated = db.selectFrom('audit').select('id');
db.selectFrom('publicData').where('id', 'in', db.selectFrom('invoice').select('id')).execute();
db.selectFrom('invoice').where('organizationId', '=', requireOrg()).where('id', 'in', nested).execute();
db.selectFrom('publicData').where((eb: ExpressionBuilder<Tables>) => eb.exists(eb.selectFrom('invoice').select('id'))).execute();
db.selectFrom('publicData').where('id', 'in', db.selectFrom(nestedTable).select('id')).execute();
db.selectFrom('publicData').where('id', 'in', opaque).execute();
db.selectFrom('publicData').where('id', 'in', unrelated).execute();
db.selectFrom('invoice').where('organizationId', '=', requireOrg()).where('id', 'in', unrelated).execute();
db.selectFrom('publicData').where('id', 'in', fake.selectFrom('invoice')).execute();
db.selectFrom('invoice').where('id', 'in', nested).execute();
db.selectFrom('publicData').where(() => { const discarded = db.selectFrom('invoice'); return true; }).execute();
db.selectFrom('publicData').where((eb: ExpressionBuilder<Tables>) => { const subquery = db.selectFrom('invoice'); return eb.exists(subquery); }).execute();
`;
  const found = lint(source, files, validateQueryPolicy(policyInput)).filter(
    ({ ruleId }) => ruleId === 'kysely-scope-unverified',
  );
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [10, true],
      [11, true],
      [12, true],
      [13, true],
      [14, true],
      [18, false],
      [20, true],
    ],
  );
});

test('Kysely reviews projected subqueries on unconfigured roots and keeps them contextual by default', async (context) => {
  const source = `import { ExpressionBuilder, Kysely } from 'kysely';
type Tables = { invoice: object; publicData: object; audit: object };
declare const db: Kysely<Tables>;
declare const other: { selectFrom(table: string): object };
db.selectFrom('publicData').select((eb: ExpressionBuilder<Tables>) => [eb.selectFrom('invoice').select('id').as('badge')]).execute();
db.selectFrom('publicData').select((eb: ExpressionBuilder<Tables>) => [eb.selectFrom('audit').select('id').as('badge')]).execute();
db.selectFrom('publicData').select(() => [other.selectFrom('invoice')]).execute();
db.selectFrom('publicData').select(() => { const unused = db.selectFrom('invoice'); return ['id']; }).execute();
`;
  const project = tempProject(context, { ...files, 'query.ts': source, 'policy.json': JSON.stringify(policyInput) });
  const output = context.mock.method(console, 'log', () => {});
  const scan = (...options: string[]) =>
    securityMain(['--json', '--policy', path.join(project, 'policy.json'), ...options, path.join(project, 'query.ts')]);
  const report = () => JSON.parse(String(output.mock.calls.at(-1)?.arguments[0]));

  assert.equal(await scan(), 0);
  assert.deepEqual(report().findings, []);
  assert.equal(report().contextualFindingCount, 1);
  // Listed contextual findings never count toward the exit code.
  assert.equal(await scan('--include-contextual'), 0);
  assert.deepEqual(
    report().findings.map(({ line, ruleId }: { line: number; ruleId: string }) => [line, ruleId]),
    [[5, 'kysely-scope-unverified']],
  );
  assert.match(report().findings[0].contextualReason, /query composition/);
});

test('Kysely follows predicates and projections recovered from intermediate builders', () => {
  const source = `import { Kysely } from 'kysely';
type Tables = { invoice: object; publicData: object; audit: object };
declare const db: Kysely<Tables>;
const scoped = db.selectFrom('invoice').select('id');
const viaPredicate = db.selectFrom('audit').where('id', 'in', scoped).select('id');
const viaProjection = db.selectFrom('audit').select(() => [scoped.as('badge')]);
const intermediate = db.selectFrom('audit').where('id', 'in', viaProjection).select('id');
const unrelated = db.selectFrom('audit').where('id', 'in', db.selectFrom('publicData').select('id')).select('id');
const discarded = db.selectFrom('audit').select(() => { const unused = scoped; return ['id']; });
const cycle = db.selectFrom('audit').where(() => cycle);
db.selectFrom('publicData').where('id', 'in', viaPredicate).execute();
db.selectFrom('publicData').select(() => [viaProjection.as('label')]).execute();
db.selectFrom('publicData').where('id', 'in', intermediate).execute();
db.selectFrom('publicData').where('id', 'in', unrelated).execute();
db.selectFrom('publicData').where('id', 'in', discarded).execute();
db.selectFrom('publicData').where('id', 'in', cycle).execute();
`;
  const found = lint(source, files, validateQueryPolicy(policyInput)).filter(
    ({ ruleId }) => ruleId === 'kysely-scope-unverified',
  );
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [11, true],
      [12, true],
      [13, true],
    ],
  );
});

test('Kysely package-owned selects without a visible root are contextual', () => {
  const source = `import { Kysely, SelectQueryBuilder } from 'kysely';
declare const db: Kysely<{invoice: object; publicData: object}>;
declare function build(): SelectQueryBuilder;
declare const unrelated: { execute(): Promise<object[]> };
function run(builder: SelectQueryBuilder) {
  builder.execute();
}
build().execute();
unrelated.execute();
db.deleteFrom('invoice').execute();
db.selectFrom('publicData').execute();
let reassigned = db.selectFrom('publicData');
reassigned = db.selectFrom('invoice');
reassigned.execute();
`;
  const found = lint(source, files, validateQueryPolicy(policyInput)).filter(
    ({ ruleId }) => ruleId === 'kysely-scope-unverified',
  );
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [6, true],
      [8, true],
      [14, true],
    ],
  );
});

test('Kysely preserves an explicitly configured __proto__ table as an own entry', () => {
  const policy = validateQueryPolicy({
    kyselyScopes: { ['__proto__']: { field: 'organizationId', from: '@app/auth', export: 'requireOrg' } },
  });
  assert.equal(Object.hasOwn(policy.kyselyScopes ?? {}, '__proto__'), true);
  const source = `import { Kysely } from 'kysely';
declare const db: Kysely<{__proto__: object}>;
db.selectFrom('__proto__').execute();
`;
  const found = lint(source, files, policy).filter(({ ruleId }) => ruleId === 'kysely-scope-unverified');
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [[3, false]],
  );
});

test('Kysely checks optional executions and joins that can read a scoped table', () => {
  const source = `import { Kysely, SelectQueryBuilder } from 'kysely';
import { requireOrg } from '@app/auth';
declare const db: Kysely<{invoice: object; publicData: object; audit: object}>;
declare const optionalDb: typeof db | undefined;
declare const builder: SelectQueryBuilder | undefined;
declare const fake: { execute(): Promise<object[]> } | undefined;
declare const joinedTable: string;
db.selectFrom('invoice').execute?.();
optionalDb?.selectFrom('invoice').execute();
optionalDb?.selectFrom('invoice').where('organizationId', '=', requireOrg()).execute();
builder?.execute();
fake?.execute();
db.selectFrom('publicData').innerJoin('invoice as selected', 'selected.id', 'publicData.id').execute();
db.selectFrom('publicData').innerJoin(joinedTable, 'audit.id', 'publicData.id').execute();
db.selectFrom('publicData').innerJoin('audit', 'audit.id', 'publicData.id').execute();
db.selectFrom('publicData').limit(10).execute();
db.selectFrom('publicData').union(db.selectFrom('invoice')).execute();
`;
  const found = lint(source, files, validateQueryPolicy(policyInput)).filter(
    ({ ruleId }) => ruleId === 'kysely-scope-unverified',
  );
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [8, false],
      [9, false],
      [11, true],
      [13, true],
      [14, true],
      [17, true],
    ],
  );
});
