import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { applyChosenFixes } from '../../lib/shared/fix/checker-fix-source.js';
import { applyChangesToText } from '../../lib/editor/apply-fix.js';
import { writeFixes } from '../../lib/shared/fix/fix-convergence.js';
import { writeFixUpdates } from '../../lib/shared/fix/project-file-access.js';
import type { Finding, FindingFix } from '../../lib/shared/types.js';
import { showUnprovenRulesInChildren } from '../shared/show-review-first.js';
import { tempDirectory } from '../shared/temp-project.js';

showUnprovenRulesInChildren();

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const snapshotByteLimit = 8 * 1024 * 1024;
const rethrown = 'error-rethrown-without-cause';
// The rule is hidden by default (see lib/shared/review-first-rules.ts), so CLI fixtures opt in to see and fix it.
const rethrownOptIn = JSON.stringify({ rules: { [rethrown]: 'error' } });

function runCommand(cwd: string, ...args: string[]) {
  return spawnSync(process.execPath, args, {
    cwd,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
}

function writeTsconfig(directory: string, files: string[], target?: string): void {
  const compilerOptions = { module: 'NodeNext', types: [], target };
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), JSON.stringify({ compilerOptions, files }));
}

function scanFindings(directory: string): Finding[] {
  const result = runCommand(directory, bin, 'rel', '--json');
  assert.ok(result.stdout, result.stderr);
  return JSON.parse(result.stdout).findings;
}

function throwFindings(directory: string): Finding[] {
  return scanFindings(directory).filter(({ ruleId }) => ruleId === 'throw-non-error');
}

// The report names files from the scanned folder; applying in this process resolves them from its own.
function resolvePaths(root: string, finding: Finding): Finding & { id: string; fix: FindingFix } {
  const snapshot = finding.fix?.sourceSnapshot;
  assert.ok(finding.id && finding.fix && snapshot?.membership);
  const resolve = (file: string) => path.resolve(root, file);
  return {
    ...finding,
    id: finding.id,
    file: resolve(finding.file ?? ''),
    fix: {
      ...finding.fix,
      changes: finding.fix.changes.map((change) => ({ ...change, file: resolve(change.file) })),
      sourceSnapshot: {
        ...snapshot,
        files: snapshot.files.map(resolve),
        membership: { ...snapshot.membership, root: resolve(snapshot.membership.root) },
      },
    },
  };
}

test('a thrown string literal produces an individual review edit only for the built-in Error', async (context) => {
  const root = tempDirectory(context, 'loadwise-throw-values-');
  const examples = [
    { source: "export function fail() { throw /* keep */ 'failure'; }", fix: true },
    { source: "export function fail(Error: (text: string) => unknown) { throw 'failure'; }" },
    {
      source: "import { Error } from './domain.js'; export function fail() { throw 'failure'; }",
      extras: { 'domain.ts': 'export class Error {}' },
    },
    { source: "globalThis.Error = TypeError; export function fail() { throw 'failure'; }" },
    { source: "Object.defineProperty(globalThis, 'Error', { value: TypeError }); throw 'failure';" },
    {
      source: "import './setup.js'; export function fail() { throw 'failure'; }",
      extras: { 'setup.ts': 'globalThis.Error = TypeError;' },
    },
    {
      source: "import './setup.js'; export function fail() { throw 'failure'; }",
      extras: { 'setup.ts': 'globalThis.globalThis.Error = () => null;' },
    },
    {
      source: "import './setup.js'; export function fail() { throw 'failure'; }",
      extras: { 'setup.ts': "globalThis['globalThis']['Error'] = TypeError;" },
    },
    {
      source: "import './setup.js'; export function fail() { throw 'failure'; }",
      extras: { 'setup.ts': 'export const ready = true;' },
      fix: true,
    },
    { source: "export function fail(detail: string) { throw 'failed: ' + detail; }" },
    { source: "(Error as unknown) = () => null; export function fail() { throw 'failure'; }" },
    { source: "export function fail() { throw ('failure' as const); }" },
    { source: "export function fail() { throw <const>'failure'; }" },
    { source: "export function fail() { throw ('failure' satisfies string); }" },
    { source: "export function fail() { throw ('failure'); }", fix: true },
  ];
  for (const [index, { source, extras, fix }] of examples.entries()) {
    const directory = path.join(root, `case-${index}`);
    fs.mkdirSync(directory);
    const file = path.join(directory, 'main.ts');
    fs.writeFileSync(file, source);
    for (const [name, text] of Object.entries(extras ?? {})) fs.writeFileSync(path.join(directory, name), text);
    writeTsconfig(directory, ['main.ts', ...Object.keys(extras ?? {})]);
    const findings = throwFindings(directory);
    assert.equal(findings.length, 1, source);
    const edit = findings[0].fix;
    if (fix) {
      assert.equal(edit?.requiresReview, true, source);
      assert.match(edit.note ?? '', /caught value/);
      assert.equal(applyChangesToText(source, edit.changes).text, source.replace("'failure'", "new Error('failure')"));
      assert.equal(fs.readFileSync(file, 'utf8'), source);
    } else assert.equal(edit, undefined, source);
  }
});

test('direct and unified throw edits refuse changed project source even if the target is unchanged', async (context) => {
  const root = tempDirectory(context, 'loadwise-throw-project-');
  const file = path.join(root, 'main.ts');
  const setup = path.join(root, 'setup.ts');
  const source = "import './setup.js'; export function fail() { throw 'failure'; }";
  const safeSetup = 'export const ready = true;';
  fs.writeFileSync(file, source);
  fs.writeFileSync(setup, safeSetup);
  writeTsconfig(root, ['main.ts', 'setup.ts']);
  const [finding] = throwFindings(root).map((found) => resolvePaths(root, found));
  assert.equal(finding?.ruleId, 'throw-non-error');
  finding.id = 'throw-case';
  const log = context.mock.method(console, 'log', () => {});
  const options = { json: true, checker: 'rel', project: root, format: false };

  fs.writeFileSync(setup, 'globalThis.Error = TypeError;');
  assert.equal(await applyChosenFixes([finding], ['throw-case'], options), 2);
  assert.match(String(log.mock.calls[0]?.arguments[0]), /Project sources changed after the scan/);
  assert.equal(fs.readFileSync(file, 'utf8'), source);

  fs.truncateSync(setup, snapshotByteLimit + 1);
  assert.equal(await applyChosenFixes([finding], ['throw-case'], options), 2);
  assert.equal(fs.readFileSync(file, 'utf8'), source);

  const fromReport: Finding = JSON.parse(JSON.stringify(finding));
  const review = fromReport.fix;
  assert.ok(review?.sourceSnapshot);
  assert.deepEqual(review.sourceSnapshot.files.map((name) => path.basename(name)).sort(), [
    'main.ts',
    'setup.ts',
    'tsconfig.json',
  ]);
  fs.writeFileSync(setup, safeSetup);
  assert.throws(
    () =>
      writeFixes([{ ...fromReport, id: 'throw-case', fix: review }], root, {
        format: false,
        verifyTypes: false,
        commitUpdates(_accepted, updates, beforeWrite) {
          const chmod = fs.fchmodSync;
          const staged = context.mock.method(fs, 'fchmodSync', (descriptor: number, mode: number) => {
            chmod(descriptor, mode);
            fs.writeFileSync(setup, 'globalThis.Error = TypeError;');
          });
          try {
            writeFixUpdates(updates, undefined, beforeWrite);
          } finally {
            staged.mock.restore();
          }
        },
      }),
    /Project sources changed after the scan.*No files changed/,
  );
  assert.equal(fs.readFileSync(file, 'utf8'), source);

  fs.writeFileSync(setup, safeSetup);
  assert.equal(await applyChosenFixes([finding], ['throw-case'], options), 0);
  assert.match(fs.readFileSync(file, 'utf8'), /throw new Error/);
});

test('direct and unified CLI preserve compatible edits from one throw proof', async (context) => {
  const root = tempDirectory(context, 'loadwise-throw-batch-');
  const files = ['first.ts', 'second.ts'].map((name) => path.join(root, name));
  const source = "export function fail() { throw 'failure'; }";
  for (const file of files) fs.writeFileSync(file, source);
  writeTsconfig(root, ['first.ts', 'second.ts']);
  const findings = throwFindings(root).map((found, index) => ({ ...resolvePaths(root, found), id: 'throw-' + index }));
  assert.equal(findings.length, 2);
  const ids = findings.map(({ id }) => id);
  context.mock.method(console, 'log', () => {});
  const options = { json: true, checker: 'rel', project: root, format: false, comments: false };
  assert.equal(await applyChosenFixes(findings, ids, options), 0);
  for (const file of files) {
    assert.match(fs.readFileSync(file, 'utf8'), /new Error/);
    fs.writeFileSync(file, source);
  }

  const peer = {
    id: 'peer-edit',
    ruleId: 'unrelated-edit',
    message: 'Add a different global constructor',
    fix: {
      changes: [
        {
          file: path.join(root, 'setup.ts'),
          line: 1,
          before: '',
          after: 'globalThis.Error = TypeError;',
          create: true,
        },
      ],
    },
  };
  for (const dryRun of [true, false]) {
    assert.throws(
      () => writeFixes([...findings, peer], root, { format: false, verifyTypes: false, dryRun }),
      /another selected edit changes its project sources/,
    );
    assert.equal(fs.existsSync(path.join(root, 'setup.ts')), false);
  }
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), source);
  assert.equal(writeFixes(findings, root, { format: false, verifyTypes: false }).applied.length, 2);
  for (const file of files) assert.match(fs.readFileSync(file, 'utf8'), /new Error/);
});

test('a reviewed throw edit follows inherited compiler configuration inputs', async (context) => {
  const root = tempDirectory(context, 'loadwise-throw-inherited-config-');
  const file = path.join(root, 'main.ts');
  const config = path.join(root, 'tsconfig.json');
  const inherited = path.join(root, 'base.json');
  const source = "export function fail() { throw 'failure'; }";
  fs.writeFileSync(file, source);
  fs.writeFileSync(path.join(root, 'setup.ts'), 'globalThis.Error = TypeError;');
  fs.writeFileSync(config, JSON.stringify({ extends: './base.json', compilerOptions: { types: [] } }));
  const initial = JSON.stringify({ files: ['main.ts'] });
  fs.writeFileSync(inherited, initial);
  const [finding] = throwFindings(root).map((found) => resolvePaths(root, found));
  assert.equal(finding?.ruleId, 'throw-non-error');
  finding.id = 'inherited-config';
  assert.ok(finding.fix?.sourceSnapshot?.files.some((name) => path.resolve(name) === inherited));

  const log = context.mock.method(console, 'log', () => {});
  const options = { json: true, checker: 'rel', project: root, format: false };
  fs.writeFileSync(inherited, JSON.stringify({ files: ['main.ts', 'setup.ts'] }));
  const broadened = throwFindings(root);
  assert.deepEqual(
    broadened.map(({ ruleId }) => ruleId),
    ['throw-non-error'],
  );
  assert.equal(broadened[0].fix, undefined);
  assert.equal(await applyChosenFixes([finding], ['inherited-config'], options), 2);
  assert.match(String(log.mock.calls[0]?.arguments[0]), /Project sources changed after the scan/);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  fs.writeFileSync(inherited, initial);
  assert.equal(await applyChosenFixes([finding], ['inherited-config'], options), 0);
  assert.match(fs.readFileSync(file, 'utf8'), /new Error/);
});

test('Error cause previews preserve messages and literal options only on supported targets', (context) => {
  const root = tempDirectory(context, 'loadwise-error-cause-');
  const source = [
    'interface ErrorOptions { flag?: boolean; }',
    'declare function load(): void;',
    'declare const options: ErrorOptions;',
    "function plain() { try { load(); } catch (err) { throw new Error('load failed'); } }",
    "function configured() { try { load(); } catch (error) { throw new Error('load failed', { flag: true }); } }",
    "function external() { try { load(); } catch (err) { throw new Error('load failed', options); } }",
    "function spread() { try { load(); } catch (err) { throw new Error('load failed', { ...options }); } }",
    "function shadow(Error: typeof globalThis.Error) { try { load(); } catch (err) { throw new Error('load failed'); } }",
    "function original() { try { load(); } catch (err) { throw new Error('load failed', { cause: err }); } }",
    "function destructured() { try { load(); } catch ({ message }) { throw new Error('load failed'); } }",
    'class DomainError extends Error {}',
    "function domain() { try { load(); } catch (err) { throw new DomainError('load failed'); } }",
  ].join('\n');
  fs.writeFileSync(path.join(root, 'main.ts'), source);
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), rethrownOptIn);
  function scan(target?: string, lib?: string[]) {
    fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ compilerOptions: { target, lib, types: [] } }));
    const result = runCommand(root, bin, 'rel', '-p', 'tsconfig.json', '--json');
    assert.equal(result.status, 1, result.stderr);
    const output: { findings: Finding[] } = JSON.parse(result.stdout);
    return output.findings.filter(({ ruleId }) => ruleId === rethrown);
  }
  const findings = scan('ES2022');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4, 5, 6, 7],
  );
  const [plain, configured, external, spread] = findings;
  assert.equal(plain.fix?.requiresReview, true);
  assert.equal(configured.fix?.requiresReview, true);
  assert.match(plain.fix?.changes[0].after ?? '', /new Error\('load failed', \{ cause: err \}\)/);
  assert.match(configured.fix?.changes[0].after ?? '', /new Error\('load failed', \{ cause: error, flag: true \}\)/);
  assert.equal(external.fix, undefined);
  assert.equal(spread.fix, undefined);
  assert.deepEqual(
    scan().map(({ fix }) => fix?.changes),
    findings.map(({ fix }) => fix?.changes),
  );
  assert.ok(scan('ES2020').every(({ fix }) => fix === undefined));
  assert.ok(scan('ES2022', ['ES2020']).every(({ fix }) => fix === undefined));
  assert.equal(fs.readFileSync(path.join(root, 'main.ts'), 'utf8'), source);
});

test('a selected Error cause edit preserves the original error and is stable on a second fix', (context) => {
  const root = tempDirectory(context, 'loadwise-error-cause-apply-');
  const file = path.join(root, 'main.ts');
  const source = [
    "const original = new Error('underlying');",
    'function wrap() {',
    "  try { throw original; } catch (error) { throw new Error('wrapped', {}); }",
    '}',
    'try { wrap(); } catch (error) {',
    '  if (!(error instanceof Error)) throw error;',
    '  console.log(JSON.stringify([error.message, error.cause === original]));',
    '}',
  ].join('\n');
  fs.writeFileSync(file, source);
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ compilerOptions: { target: 'ES2022' } }));
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), rethrownOptIn);
  const run = (...args: string[]) => runCommand(root, ...args);
  const runtimeBefore = run(file);
  assert.equal(runtimeBefore.status, 0, runtimeBefore.stderr);
  assert.deepEqual(JSON.parse(runtimeBefore.stdout), ['wrapped', false]);
  const review = run(bin, 'fix', '--only', 'rel', '--apply', '--json');
  assert.equal(review.status, 0, review.stderr);
  const { id } = JSON.parse(review.stdout).pendingReview.find(({ ruleId }: Finding) => ruleId === rethrown);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  const apply = run(bin, 'fix', '--only', 'rel', '--id', id, '--json');
  assert.equal(apply.status, 0, apply.stderr);
  assert.deepEqual(
    JSON.parse(apply.stdout).applied.map(({ id }: Finding) => id),
    [id],
  );
  const runtimeAfter = run(file);
  assert.equal(runtimeAfter.status, 0, runtimeAfter.stderr);
  assert.deepEqual(JSON.parse(runtimeAfter.stdout), ['wrapped', true]);
  const fixed = fs.readFileSync(file);
  const rescan = run(bin, 'rel', '--json');
  assert.equal(rescan.status, 0, rescan.stderr);
  assert.equal(JSON.parse(rescan.stdout).findings.length, 0);
  const second = run(bin, 'fix', '--only', 'rel', '--apply', '--json');
  assert.equal(second.status, 0, second.stderr);
  assert.equal(JSON.parse(second.stdout).applied.length, 0);
  assert.deepEqual(fs.readFileSync(file), fixed);
});

test('a reviewed Error cause fix refuses a stale catch binding above the throw', async (context) => {
  const root = tempDirectory(context, 'loadwise-error-cause-stale-');
  const file = path.join(root, 'main.ts');
  const source = [
    'declare function load(): void;',
    'try {',
    '  load();',
    '} catch (error) {',
    "  throw new Error('wrapped');",
    '}',
  ].join('\n');
  fs.writeFileSync(file, source);
  writeTsconfig(root, ['main.ts'], 'ES2022');
  const fix = scanFindings(root).find(({ ruleId }) => ruleId === rethrown)?.fix;
  assert.ok(fix?.requiresReview);
  const renamed = source.replace('catch (error)', 'catch (renamed)');
  assert.match(applyChangesToText(renamed, fix.changes).error ?? '', /changed since the scan/);
  const comment =
    '// Loadwise error-rethrown-without-cause: A catch block throws a new error\n' +
    '// without the caught one, so the original message and stack are lost.\n';
  const expected = source
    .replace('try {', `${comment}try {`)
    .replace("new Error('wrapped')", "new Error('wrapped', { cause: error })");
  assert.equal(applyChangesToText(source, fix.changes).text, expected);
});
