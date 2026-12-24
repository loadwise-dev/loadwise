import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import fs from 'node:fs';
import path from 'node:path';
import { createInterface } from 'node:readline';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { fileOf } from '../types/finding-fix.js';
import { parseReport } from '../types/cli-report.js';
import type { CliReport } from '../types/cli-report.js';
import { tempDirectory } from '../shared/temp-project.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const policyName = 'loadwise.config.json';
const rawPolicyName = 'scope.json';
const scopeRule = 'prisma-scope-unverified';
const regExpRule = 'js-fixed-regexp-in-loop';
const requirement = { field: 'tenantId', from: '@app/auth', export: 'requireAuthorizedTenantId' };
const rawPolicyFor = (model: string) => JSON.stringify({ prismaScopes: { [model]: requirement } });
// Every project config also shows the rules hidden by default.
const optIn: { rules: Record<string, string> } = JSON.parse(reviewFirstOptInConfig);
const policyFor = (model: string) =>
  JSON.stringify({ ...optIn, performance: { prismaScopes: { [model]: requirement } } });
const config = JSON.stringify({
  compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true, types: [] },
  files: ['reads.ts', 'perf.ts'],
});

function project(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-query-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  // Watch polls policy files every 250 ms. An in-place write can show the poller the truncated file and then the
  // written one, which refreshes twice and prints an extra report that the next transition then read as its own.
  // Replacing the file in one rename gives each write one stat change.
  function write(name: string, contents: string) {
    const filename = path.join(root, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename + '.tmp', contents);
    fs.renameSync(filename + '.tmp', filename);
  }
  write('app/tsconfig.json', config);
  write('node_modules/@app/auth/index.d.ts', 'export declare function requireAuthorizedTenantId(): string;');
  write('node_modules/@prisma/client/index.d.ts', "export * from '.prisma/client';");
  write(
    'node_modules/.prisma/client/index.d.ts',
    [
      'export interface InvoiceDelegate { findMany(args?: { where?: { tenantId: string } }): Promise<unknown[]> }',
      'export declare class PrismaClient { invoice: InvoiceDelegate }',
    ].join('\n'),
  );
  write(
    'app/reads.ts',
    [
      "import type { PrismaClient } from '@prisma/client';",
      "import { requireAuthorizedTenantId as tenant } from '@app/auth';",
      'export function scoped(db: PrismaClient) { return db.invoice.findMany({ where: { tenantId: tenant() } }); }',
      'export function unscoped(db: PrismaClient) { return db.invoice.findMany(); }',
    ].join('\n'),
  );
  write(
    'app/perf.ts',
    'export async function select(ids: string[], db: { find(): Promise<string[]> }) { const allowed = await db.find(); return ids.filter(id => allowed.includes(id)); }',
  );
  return { root, write };
}

function run(root: string, args: readonly string[], command = 'perf') {
  return spawnSync(process.execPath, [bin, command, ...args, '--json'], { cwd: root, encoding: 'utf8' });
}

function checked(root: string, args: readonly string[], expectedExit: number, command = 'perf') {
  const result = run(root, args, command);
  assert.equal(result.status, expectedExit, result.stderr || result.stdout);
  return parseReport(result.stdout);
}

// [file name, line, rule id] of a finding.
type Location = [string, number | undefined, string];

function locations(result: CliReport): Location[] {
  return result.findings.map((finding): Location => [path.basename(fileOf(finding)), finding.line, finding.ruleId]);
}

const expectedProject: Location[] = [
  ['perf.ts', 1, 'array-repeated-membership'],
  ['reads.ts', 4, scopeRule],
];

// The scope rules are security rules; the performance checker reads the same policy file for its
// own sections.
test('query policy discovery follows project configuration or the explicit-file working directory', (context) => {
  const { root, write } = project(context);
  write('app/' + policyName, policyFor('Invoice'));
  write(policyName, policyFor('Ledger'));
  write('app/' + rawPolicyName, rawPolicyFor('Invoice'));
  write(rawPolicyName, rawPolicyFor('Ledger'));
  assert.deepEqual(locations(checked(root, ['-p', 'app/tsconfig.json'], 1)), [expectedProject[0]]);
  assert.deepEqual(locations(checked(root, ['-p', 'app/tsconfig.json'], 1, 'sec')), [expectedProject[1]]);
  assert.deepEqual(checked(root, ['app/reads.ts'], 0, 'sec').findings, []);
  const explicitFile = checked(root, ['app/reads.ts', '--policy', 'app/' + rawPolicyName], 1, 'sec');
  assert.deepEqual(locations(explicitFile), [expectedProject[1]]);
  assert.deepEqual(checked(root, ['-p', 'app', '--policy', rawPolicyName], 0, 'sec').findings, []);
});

test('opting out preserves existing performance checks and malformed policy files stop analysis', (context) => {
  const { root, write } = project(context);
  write('app/' + policyName, reviewFirstOptInConfig);
  assert.deepEqual(locations(checked(root, ['-p', 'app'], 1)), [expectedProject[0]]);
  write('broken.json', '{');
  write('wrong-shape.json', JSON.stringify({ prismaScopes: [] }));
  for (const filename of ['missing.json', 'broken.json', 'wrong-shape.json']) {
    const result = run(root, ['-p', 'app', '--policy', filename]);
    assert.equal(result.status, 2, result.stdout || result.stderr);
    assert.ok(result.stderr.trim());
    assert.equal(result.stdout.trim(), '');
  }
  write('app/' + policyName, '[');
  const invalidAuto = run(root, ['-p', 'app']);
  assert.equal(invalidAuto.status, 2, invalidAuto.stdout || invalidAuto.stderr);
  assert.equal(invalidAuto.stdout.trim(), '');
});

// The first snapshot includes spawning the CLI and building the TypeScript program.
const watchStartupTimeout = 30_000;
// Each refresh is a full scan, which takes several seconds while coverage is measured.
const watchTransitionTimeout = 30_000;
const watchTestTimeout = 240_000;

async function exerciseWatch(context: TestContext, explicit: boolean) {
  const { root, write } = project(context);
  const filename = explicit ? rawPolicyName : 'app/' + policyName;
  const contentsFor = explicit ? rawPolicyFor : policyFor;
  write(filename, contentsFor('Ledger'));
  // A heap-size respawn would leave the watcher in a grandchild without the IPC disconnect signal.
  const args = ['--max-old-space-size=512', bin, 'perf', '--watch', '--json', '-p', 'app'];
  const setRegExpLevel = (level: 'off' | 'warn', ignore: string[] = []) =>
    write('app/' + policyName, JSON.stringify({ rules: { ...optIn.rules, [regExpRule]: level }, ignore }));
  if (explicit) {
    args.push('--policy', filename, '--include-contextual');
    fs.appendFileSync(
      path.join(root, 'app', 'perf.ts'),
      "\nexport function scan(values: string[]) { for (const value of values) new RegExp('loadwise-watch-regexp').test(value); }",
    );
    setRegExpLevel('off');
  }
  const child = spawn(process.execPath, args, {
    cwd: root,
    stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
    windowsHide: true,
  });
  assert.ok(child.stdout && child.stderr);
  const exited = once(child, 'exit');
  const combined = new PassThrough();
  child.stdout.pipe(combined, { end: false });
  child.stderr.pipe(combined, { end: false });
  child.once('close', () => combined.end());
  // Bound each read so a missing file watcher cannot leave a test child running.
  const reader = createInterface({ input: combined, crlfDelay: Infinity });
  const lines = reader[Symbol.asyncIterator]();
  async function readLine(transition: string, timeoutMs: number) {
    let timeout: NodeJS.Timeout | undefined;
    try {
      const result = await Promise.race([
        lines.next(),
        new Promise<never>((resolve, reject) => {
          timeout = setTimeout(() => reject(new Error('No watch response after ' + transition)), timeoutMs);
        }),
      ]);
      assert.ok(!result.done, 'watch exited before it reported a policy change');
      return result.value;
    } finally {
      clearTimeout(timeout);
    }
  }
  // A late file event replaces a scan that has already printed its message, and the next scan prints it again.
  let lastMessage: string | undefined;
  async function nextLine(transition: string, timeoutMs = watchTransitionTimeout) {
    let line = await readLine(transition, timeoutMs);
    while (line === lastMessage) line = await readLine(transition, timeoutMs);
    lastMessage = line.startsWith('{') ? undefined : line;
    return line;
  }
  async function expectSnapshot(expected: Location[], transition: string, timeoutMs = watchTransitionTimeout) {
    const line = await nextLine(transition, timeoutMs);
    assert.ok(line.startsWith('{'), line);
    const report = parseReport(line);
    assert.ok(Array.isArray(report.findings), transition + ': ' + line);
    assert.deepEqual(locations(report), expected);
  }
  try {
    await expectSnapshot([expectedProject[0]], 'initial startup', watchStartupTimeout);
    if (explicit) {
      setRegExpLevel('warn');
      const enabled = parseReport(await nextLine('enabling the fixed RegExp rule'));
      assert.deepEqual(locations(enabled), [expectedProject[0], ['perf.ts', 2, regExpRule]]);
      assert.equal(enabled.findings.find(({ ruleId }) => ruleId === regExpRule)?.level, 'warn');
      setRegExpLevel('warn', ['perf.ts']);
      await expectSnapshot([], 'ignoring the file with the fixed RegExp rule');
      setRegExpLevel('off');
      await expectSnapshot([expectedProject[0]], 'disabling the fixed RegExp rule');

      write('app/' + policyName, '{');
      const invalidSettings = [
        await nextLine('invalid settings warning and report'),
        await nextLine('invalid settings warning and report'),
      ];
      assert.ok(invalidSettings.some((line) => line.startsWith('Keeping previous watch settings:')));
      const retained = invalidSettings.find((line) => line.startsWith('{'));
      assert.ok(retained);
      assert.deepEqual(locations(parseReport(retained)), [expectedProject[0]]);

      setRegExpLevel('off');
      await expectSnapshot([expectedProject[0]], 'restoring valid settings');
    }
    write(filename, contentsFor('Invoice'));
    await expectSnapshot([expectedProject[0]], 'enabling the Invoice policy');
    write(filename, '{');
    const invalid = await nextLine('invalid JSON');
    assert.ok(invalid.trim() && !invalid.startsWith('{'), invalid);
    write(filename, contentsFor('Ledger'));
    await expectSnapshot([expectedProject[0]], 'recovering the Ledger policy');
    fs.unlinkSync(path.join(root, filename));
    const deleted = await nextLine('deleting the existing policy');
    assert.ok(deleted.trim() && !deleted.startsWith('{'), deleted);
    write(filename, contentsFor('Invoice'));
    await expectSnapshot([expectedProject[0]], 'restoring the deleted policy');
  } finally {
    if (child.connected) child.disconnect();
    await exited;
    reader.close();
  }
}

test(
  'watch discovers an added policy and recovers from edits, parse errors and deletion',
  { timeout: watchTestTimeout },
  (context) => exerciseWatch(context, false),
);
test(
  'watch follows changes to an explicit policy outside the source directory',
  { timeout: watchTestTimeout },
  (context) => exerciseWatch(context, true),
);
