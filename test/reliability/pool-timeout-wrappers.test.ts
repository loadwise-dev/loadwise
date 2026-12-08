import assert from 'node:assert/strict';
import test from 'node:test';
import { checkPoolTimeout } from '../../lib/reliability/pool-timeout.js';
import { withProgram } from '../performance/helpers.js';

const packages = {
  'node_modules/typeorm/index.d.ts': 'export declare class DataSource { constructor(options: object) }',
  'node_modules/drizzle-orm/node-postgres/index.d.ts':
    'export declare function drizzle(config: string | object, options?: object): object;',
  'node_modules/drizzle-orm/mysql2/index.d.ts': 'export declare function drizzle(config: string | object): object;',
};
const header = [
  "import { DataSource } from 'typeorm';",
  "import { drizzle } from 'drizzle-orm/node-postgres';",
  "import { drizzle as mysqlDrizzle } from 'drizzle-orm/mysql2';",
  'declare const url: string, pool: object, options: object;',
];

function timeoutLines(...body: string[]): number[] {
  return withProgram([...header, ...body].join('\n'), packages, (program, sourceFile) =>
    checkPoolTimeout(sourceFile, 'main.ts', program.getTypeChecker()),
  ).map(({ ruleId, line }) => (ruleId === 'pool-without-connection-timeout' ? Number(line) - header.length : -1));
}

test('reports a TypeORM postgres data source and a node-postgres drizzle() that build a pg pool without a timeout', () => {
  assert.deepEqual(
    timeoutLines(
      "export const a = new DataSource({ type: 'postgres', url });",
      "export const b = new DataSource({ type: 'postgres', url, extra: { max: 10 } });",
      'export const c = drizzle(url);',
      'export const d = drizzle({ connection: url });',
      'export const e = drizzle({ connection: { connectionString: url } });',
    ),
    [1, 2, 3, 4, 5],
  );
});

test('a set or hidden timeout, another database or an existing pool stays quiet', () => {
  assert.deepEqual(
    timeoutLines(
      "export const a = new DataSource({ type: 'postgres', url, connectTimeoutMS: 5000 });",
      "export const b = new DataSource({ type: 'postgres', url, extra: { connectionTimeoutMillis: 5000 } });",
      "export const c = new DataSource({ type: 'postgres', url, extra: options });",
      "export const d = new DataSource({ type: 'mysql', url });",
      "export const e = new DataSource({ ...options, type: 'postgres' } as never);",
      'export const f = drizzle(pool);',
      'export const g = drizzle({ client: pool });',
      'export const h = drizzle({ connection: { connectionString: url, connectionTimeoutMillis: 5000 } });',
      'export const i = mysqlDrizzle(url);',
      'export const j = new DataSource(options);',
    ),
    [],
  );
});

test('a zero timeout, an overriding extra and a shorthand connection are still reported', () => {
  assert.deepEqual(
    timeoutLines(
      "export const a = new DataSource({ type: 'postgres', url, connectTimeoutMS: 5000, extra: { connectionTimeoutMillis: 0 } });",
      'export const b = drizzle({ connection: { connectionString: url, connectionTimeoutMillis: 0 } });',
      'export function c(connection: string) { return drizzle({ connection }); }',
      "export const d = new DataSource({ type: 'postgres', url, connectTimeoutMS: 0, extra: { connectionTimeoutMillis: 5000 } });",
    ),
    [1, 2, 3],
  );
});
