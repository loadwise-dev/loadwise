import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { cliEntryPath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../../shared/temp-project.js';
import { withReviewFirstOptIn } from '../../shared/show-review-first.js';
import type { Finding } from '../../../lib/shared/types.js';

// Each report is a fresh scan in a child process.
const reportTimeout = 60_000;
const watchTestTimeout = 240_000;
// An explicit heap limit keeps the CLI from re-spawning itself, so killing the child stops the whole watch.
const heapFlag = '--max-old-space-size=4096';

interface WatchReport {
  scannedFiles: number;
  findings: Finding[];
}

/** A report on stdout, or the message a failed refresh prints on stderr. */
type Refresh = { report: WatchReport } | { error: string };

function startWatch(context: TestContext, directory: string, [checker = 'perf', ...options]: string[] = []) {
  const args = [heapFlag, cliEntryPath, checker, '--watch', '--json', '-p', 'tsconfig.json', ...options];
  const child = spawn(process.execPath, args, {
    cwd: directory,
    windowsHide: true,
    stdio: ['ignore', 'pipe', 'pipe'],
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  const closed = new Promise((resolve) => child.once('close', resolve));
  const refreshes: Refresh[] = [];
  let notify = () => {};
  const collect = (stream: NodeJS.ReadableStream, parse: (line: string) => Refresh | undefined) => {
    let pending = '';
    stream.setEncoding('utf8').on('data', (text: string) => {
      const lines = (pending + text).split('\n');
      pending = lines.pop() ?? '';
      for (const line of lines) {
        const refresh = parse(line.trim());
        if (refresh) refreshes.push(refresh);
      }
      notify();
    });
  };
  collect(child.stdout, (line) => (line ? { report: JSON.parse(line) } : undefined));
  // Coverage notes are not results of their own.
  collect(child.stderr, (line) => (line && !line.startsWith('Note:') ? { error: line } : undefined));
  async function stop(): Promise<void> {
    child.kill();
    await closed;
  }
  context.after(stop);
  let read = 0;
  let last: string | undefined;
  return {
    stop,
    next(): Promise<Refresh> {
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error('No watch refresh ' + (read + 1))), reportTimeout);
        notify = () => {
          if (refreshes.length <= read) return;
          clearTimeout(timer);
          resolve(refreshes[read++]);
          notify = () => {};
        };
        notify();
      });
    },
    async report(): Promise<WatchReport> {
      const refresh = await this.next();
      assert.ok('report' in refresh, JSON.stringify(refresh));
      last = JSON.stringify(refresh.report);
      return refresh.report;
    },
    async error(): Promise<string> {
      let refresh = await this.next();
      // A busy system can deliver an edit in parts, further apart than watch waits, and the scan then runs again.
      while ('report' in refresh && JSON.stringify(refresh.report) === last) refresh = await this.next();
      assert.ok('error' in refresh, JSON.stringify(refresh));
      return refresh.error;
    },
  };
}

const ruleIds = ({ findings }: WatchReport) => findings.map(({ ruleId }) => ruleId);

test('a terminal perf watch reports performance findings only', { timeout: watchTestTimeout }, async (context) => {
  const directory = tempProject(
    context,
    withReviewFirstOptIn({
      'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, files: ['a.ts'] }),
      'a.ts': 'export function pick() {\n  try {\n    return 1;\n  } finally {\n    return 2;\n  }\n}\n',
    }),
  );
  const watch = startWatch(context, directory);
  assert.deepEqual(ruleIds(await watch.report()), []);
  await watch.stop();
});

test(
  'the watch refresh rereads Next env publication when its config or nearest package changes',
  { timeout: watchTestTimeout },
  async (context) => {
    const directory = tempProject(
      context,
      withReviewFirstOptIn({
        'tsconfig.json': '{"compilerOptions":{"types":[],"noLib":true},"files":["src/client.ts"]}',
        'package.json': '{}',
        'src/client.ts': "'use client'; export const url = process.env.apiUrl;",
      }),
    );
    const watch = startWatch(context, directory, ['rel']);
    const reportsLeak = async () => ruleIds(await watch.report()).includes('next-server-env-in-client');
    assert.equal(await reportsLeak(), true);
    fs.writeFileSync(path.join(directory, 'next.config.js'), "module.exports = { env: { apiUrl: '' } }");
    assert.equal(await reportsLeak(), false);
    fs.writeFileSync(path.join(directory, 'src', 'package.json'), '{}');
    assert.equal(await reportsLeak(), true);
    await watch.stop();
  },
);

test(
  'watch refreshes keep the findings of unchanged files and follow edits in the files they depend on',
  { timeout: watchTestTimeout },
  async (context) => {
    const sources = ['cache.ts', 'loop.ts', 'user.ts', 'rows.ts', 'main.ts'];
    const directory = tempProject(
      context,
      withReviewFirstOptIn({
        'package.json': '{}',
        'node_modules/typeorm/index.d.ts':
          'export declare class Repository<T> { findOne(options: object): Promise<T | null> }',
        'tsconfig.json': JSON.stringify({
          compilerOptions: {
            target: 'ES2022',
            lib: ['ES2022'],
            types: [],
            module: 'NodeNext',
            moduleResolution: 'NodeNext',
          },
          files: sources.map((source) => `src/${source}`),
        }),
        'src/cache.ts': [
          'const cache = new Map<string, string>();',
          'export function lookup(userId: string) {',
          '  const hit = cache.get(userId);',
          '  if (hit) return hit;',
          '  const value = userId.toUpperCase();',
          '  cache.set(userId, value);',
          '  return value;',
          '}',
        ].join('\n'),
        'src/loop.ts': [
          "import { loadUser } from './user';",
          'export async function loadAll(ids: string[]) {',
          '  for (const id of ids) await loadUser(id);',
          '}',
        ].join('\n'),
        'src/user.ts': [
          "import { findRow } from './rows';",
          'export async function loadUser(id: string) {',
          '  return findRow(id);',
          '}',
        ].join('\n'),
        'src/rows.ts': [
          "import { Repository } from 'typeorm';",
          'declare const rows: Repository<{ id: string }>;',
          'export async function findRow(id: string) {',
          '  return rows.findOne({ where: { id } });',
          '}',
        ].join('\n'),
        'src/main.ts': 'export const started = true;',
      }),
    );
    const watch = startWatch(context, directory);
    const watchedRules = new Set(['service-query-in-loop', 'unbounded-module-cache']);
    const reported = ({ findings }: WatchReport) =>
      findings
        .flatMap(({ file, ruleId }) => (watchedRules.has(ruleId) ? [`${path.basename(file ?? '')} ${ruleId}`] : []))
        .sort();
    const first = await watch.report();
    assert.deepEqual(reported(first), ['cache.ts unbounded-module-cache', 'loop.ts service-query-in-loop']);
    fs.writeFileSync(path.join(directory, 'src', 'main.ts'), 'export const started = false;');
    assert.deepEqual((await watch.report()).findings, first.findings);
    fs.writeFileSync(
      path.join(directory, 'src', 'rows.ts'),
      'export async function findRow(id: string) {\n  return { id };\n}',
    );
    assert.deepEqual(reported(await watch.report()), ['cache.ts unbounded-module-cache']);
    await watch.stop();
  },
);

test(
  'watch reports complete snapshots, follows dependency edits, and recovers from invalid inputs',
  { timeout: watchTestTimeout },
  async (context) => {
    const validConfig = JSON.stringify({
      compilerOptions: { target: 'ES2022', lib: ['ES2022'], types: [], incremental: true },
      files: ['route.ts', 'model.ts', 'runtime.d.ts'],
    });
    const slowRoute = `import type { Labels, ItemDelegate } from './model';
export function select(ids: string[], labels: Labels) {
  return ids.filter(id => labels.includes(id));
}
export async function count(items: ItemDelegate) { return (await items.findMany()).length; }`;
    const freshRoute = 'export const count = 1;';
    const modelText = `// This is code generated by Prisma
import type { Item } from '@prisma/client/runtime/fixture';
export interface ItemDelegate { findMany(): Promise<Item[]> }
export type Labels = string[];`;
    const directory = tempProject(
      context,
      withReviewFirstOptIn({
        'tsconfig.json': validConfig,
        'route.ts': slowRoute,
        'model.ts': modelText,
        'runtime.d.ts': "declare module '@prisma/client/runtime/fixture' { export interface Item { id: string } }",
      }),
    );
    const files = fs.readdirSync(directory).sort();
    // The membership finding is listed only with the lower-priority ones.
    const watch = startWatch(context, directory, ['perf', '--include-contextual']);
    const edit = (name: string, text: string) => fs.writeFileSync(path.join(directory, name), text);
    const snapshot = async () => {
      const { scannedFiles, findings } = await watch.report();
      return { scannedFiles, findings };
    };
    const first = await snapshot();
    assert.equal(first.scannedFiles, 2);
    assert.deepEqual(
      first.findings.map((finding) => finding.ruleId),
      ['array-repeated-membership', 'prisma-count-materialization'],
    );

    edit('model.ts', modelText.replace('This is code generated by Prisma', 'Application model'));
    assert.deepEqual(ruleIds(await watch.report()), ['array-repeated-membership']);
    edit(
      'model.ts',
      modelText.replace('type Labels = string[];', 'interface Labels { includes(id: string): boolean }'),
    );
    assert.deepEqual(ruleIds(await watch.report()), ['prisma-count-materialization']);
    edit('model.ts', modelText);
    assert.deepEqual(await snapshot(), first);
    edit('route.ts', 'const = ;');
    assert.match(await watch.error(), /route\.ts/);
    edit('route.ts', freshRoute);
    assert.deepEqual(await snapshot(), { scannedFiles: 2, findings: [] });
    edit('tsconfig.json', '{ "compilerOptions": { "strict": "yes" } }');
    assert.match(await watch.error(), /strict/);
    edit(
      'tsconfig.json',
      JSON.stringify({
        compilerOptions: { module: 'ESNext', moduleResolution: 'NodeNext' },
        files: ['route.ts', 'model.ts', 'runtime.d.ts'],
      }),
    );
    assert.match(await watch.error(), /module.*NodeNext/);
    edit('tsconfig.json', validConfig);
    assert.deepEqual(await snapshot(), { scannedFiles: 2, findings: [] });
    fs.rmSync(path.join(directory, 'tsconfig.json'));
    assert.match(await watch.error(), /config does not exist/);
    edit('tsconfig.json', validConfig);
    assert.deepEqual(await snapshot(), { scannedFiles: 2, findings: [] });
    await watch.stop();
    assert.deepEqual(fs.readdirSync(directory).sort(), files);
  },
);
