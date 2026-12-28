import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory, createTempDirectory, removeTempDirectory } from '../shared/temp-project.js';
import { spawnSync } from 'node:child_process';
import { fileOf } from '../types/finding-fix.js';
import { parseReport } from '../types/cli-report.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const bin = path.join(import.meta.dirname, '../../bin/loadwise.js');

function perf(cwd: string, args: readonly string[]) {
  const result = spawnSync(process.execPath, [bin, 'perf', '--json', ...args], { cwd, encoding: 'utf8' });
  assert.ok(result.status === 0 || result.status === 1, result.stderr);
  return { report: parseReport(result.stdout), stderr: result.stderr };
}

test('newly installed declarations are seen on the next run', (context) => {
  const root = tempDirectory(context, 'loadwise-probes-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const source = path.join(root, 'query.ts');
  const modules = path.join(root, 'node_modules');
  const driver = path.join(modules, 'pg');
  const declaration = path.join(driver, 'index.d.ts');
  fs.writeFileSync(
    source,
    "import type {Pool} from 'pg'; export async function load(pool:Pool, ids:number[]) { for(const id of ids) await pool.query(String(id)); }",
  );
  // The uninstalled client is still reported at reduced precision from its annotation, so the
  // missing-package note is what shows whether a run resolved pg's declarations.
  const note =
    'Note: pg is imported but not installed; its checks run with reduced precision from client construction in the source until `npm install`.';
  const scan = () => {
    const result = perf(root, [source]);
    return {
      ruleIds: result.report.findings.map((finding) => finding.ruleId),
      noted: result.stderr.includes(note),
    };
  };
  assert.deepEqual(scan(), { ruleIds: ['pg-query-in-loop'], noted: true });
  fs.mkdirSync(driver, { recursive: true });
  fs.writeFileSync(declaration, 'export declare class Pool {query(text:string):Promise<unknown>}');
  assert.deepEqual(scan(), { ruleIds: ['pg-query-in-loop'], noted: false });
});

test('linked entry paths resolve their imports independently', (context) => {
  const root = createTempDirectory('loadwise-paths-');
  const files = {
    'shared/check.ts':
      "import {pool} from '../database'; export function check(ids: number[]) { for (const id of ids) pool.query(String(id)); }",
    'local/database.ts': 'export declare const pool: {query(sql: string): void};',
    'live/database.ts': "import type {Pool} from 'pg'; export declare const pool: Pool;",
    'node_modules/pg/index.d.ts': 'export declare class Pool { query(sql: string): void; }',
  };
  const directories = ['shared', 'local', 'live', 'node_modules', 'node_modules/pg'];
  const links: string[] = [];
  context.after(() => {
    for (const link of links) fs.unlinkSync(link);
    removeTempDirectory(root);
  });
  for (const directory of directories) fs.mkdirSync(path.join(root, directory));
  for (const [filename, code] of Object.entries(files)) fs.writeFileSync(path.join(root, filename), code);
  // The rule is hidden by default; the CLI run below opts in with this config.
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  for (const folder of ['local', 'live']) {
    const link = path.join(root, folder, 'entry');
    try {
      fs.symlinkSync(path.join(root, 'shared'), link, process.platform === 'win32' ? 'junction' : 'dir');
    } catch (error) {
      const linkUnavailable =
        error instanceof Error &&
        'code' in error &&
        typeof error.code === 'string' &&
        ['EPERM', 'ENOSYS', 'EACCES'].includes(error.code);
      if (!linkUnavailable) throw error;
      context.skip('Directory link creation is unavailable on this host');
      return;
    }
    links.push(link);
  }
  const { report } = perf(root, [
    '--loadwise-config',
    path.join(root, 'loadwise.config.json'),
    ...links.map((link) => path.join(link, 'check.ts')),
  ]);
  assert.equal(report.scannedFiles, 2);
  assert.deepEqual(
    report.findings.map((finding) => finding.ruleId),
    ['pg-query-in-loop'],
  );
  assert.match(fileOf(report.findings[0]), /(^|\/)live\/entry\/check\.ts$/);
});

test('the same file passed twice is counted and analyzed once', (context) => {
  const root = tempDirectory(context, 'loadwise-paths-twice-');
  fs.writeFileSync(path.join(root, 'read.ts'), 'export async function read() { return 1; }\n');
  const { report } = perf(root, ['read.ts', 'read.ts']);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(report.findings, []);
});
