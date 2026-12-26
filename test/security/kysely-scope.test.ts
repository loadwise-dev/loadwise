import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import { spawnSync } from 'node:child_process';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';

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
  let output = '';
  const report = () => JSON.parse(output);
  const scan = (...options: string[]) => {
    const args = ['sec', '--json', '--policy', path.join(project, 'policy.json'), ...options];
    const child = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), ...args, 'query.ts'], {
      cwd: project,
      encoding: 'utf8',
      windowsHide: true,
    });
    output = child.stdout;
    return child.status;
  };
  assert.equal(scan(), 0);
  assert.deepEqual(report().findings, []);
  assert.equal(report().contextualFindingCount, 1);
  // Listed contextual findings never count toward the exit code.
  assert.equal(scan('--include-contextual'), 0);
  assert.deepEqual(
    report().findings.map(({ line, ruleId }: { line: number; ruleId: string }) => [line, ruleId]),
    [[5, 'kysely-scope-unverified']],
  );
  assert.match(report().findings[0].contextualReason, /query composition/);
});
