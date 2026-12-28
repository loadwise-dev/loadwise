import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { reviewFirstOptInConfig } from '../../shared/show-review-first.js';
import { tempProject } from '../../shared/temp-project.js';
import { runCli } from '../cli/scan-project.js';

test('fix --yes leaves both sides of a transaction boundary intact', (context) => {
  const source = [
    "import { DataSource } from 'typeorm';",
    'declare const dataSource: DataSource;',
    'export async function notify(endpoint: string) {',
    '  await dataSource.transaction(async (manager) => {',
    '    await fetch(endpoint, { signal: AbortSignal.timeout(1_000) });',
    "    await manager.query('select 1');",
    '  });',
    '  await dataSource.transaction(async (manager) => {',
    "    await manager.query('insert into notices default values');",
    '    await fetch(endpoint, { signal: AbortSignal.timeout(1_000) });',
    '  });',
    '}',
  ].join('\n');
  const root = tempProject(context, {
    'a.ts': source,
    'globals.d.ts': 'declare function fetch(url: string, options: { signal: AbortSignal }): Promise<{ ok: boolean }>;',
    'node_modules/typeorm/index.d.ts': `
      export class EntityManager { query(sql: string): Promise<unknown>; transaction<T>(run: (manager: EntityManager) => Promise<T>): Promise<T> }
      export class DataSource extends EntityManager {}
    `,
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['*.ts'] }),
    'loadwise.config.json': reviewFirstOptInConfig,
  });
  const result = runCli(root, ['fix', '--yes']);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /Applied: 0 automatic fixes in 0 files\.\s+Requires individual review \(2\)/);
  assert.equal(fs.readFileSync(path.join(root, 'a.ts'), 'utf8'), source);
});
