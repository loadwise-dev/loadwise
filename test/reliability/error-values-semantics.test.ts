import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { applyChosenFixes } from '../../lib/performance/cli/fix-cli.js';
import { applyChangesToText } from '../../lib/editor/apply-fix.js';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import { writeFixes } from '../../lib/shared/fix/fix-convergence.js';
import { writeFixUpdates } from '../../lib/shared/fix/project-file-access.js';
const snapshotByteLimit = 8 * 1024 * 1024;
import { attachSiteFixes, loadBuilders } from '../../lib/performance/site-fix.js';
import { checkErrorValues } from '../../lib/reliability/error-values.js';
import { withProgram } from '../performance/helpers.js';
import { tempDirectory } from '../shared/temp-project.js';
import type { Finding, FindingFix } from '../../lib/shared/types.js';

const noPackages = {};

function errorFindings(source: string, useChecker = true): Finding[] {
  return withProgram(source, noPackages, (program, sourceFile) =>
    checkErrorValues(sourceFile, 'main.ts', useChecker ? program.getTypeChecker() : undefined),
  );
}

function errorRules(source: string, useChecker = true): string[] {
  return errorFindings(source, useChecker).map(({ ruleId }) => ruleId);
}

const rethrown = ['error-rethrown-without-cause'];
// The rule is hidden by default (see lib/shared/review-first-rules.ts), so CLI fixtures opt in to see and fix it.
const rethrownOptIn = JSON.stringify({ rules: { [rethrown[0]]: 'error' } });
const logged = ['error-logged-without-stack'];

test('a local parser fallback consumes a private thrown sentinel', () => {
  const sentinel = 'function parse() { try { throw undefined; } catch { return { enabled: true }; } }';
  assert.deepEqual(errorRules(sentinel), []);
  assert.deepEqual(errorRules(sentinel, false), []);
  for (const [escaping, column] of [
    ['function parse() { throw "invalid"; }', 20],
    ['function parse() { try { throw "invalid"; } catch (reason) { return reason; } }', 26],
    [
      'function parse() { try { try { throw "invalid"; } catch (reason) { throw reason; } } catch { return null; } }',
      32,
    ],
    ['function parse() { try { register(() => { throw "later"; }); } catch { return null; } }', 43],
  ] as const) {
    const throws = errorFindings(escaping).filter(({ ruleId }) => ruleId === 'throw-non-error');
    assert.deepEqual(
      throws.map(({ line, column }) => [line, column]),
      [[1, column]],
      escaping,
    );
  }
});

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
  await loadBuilders();
  for (const [index, { source, extras, fix }] of examples.entries()) {
    const directory = path.join(root, `case-${index}`);
    fs.mkdirSync(directory);
    const file = path.join(directory, 'main.ts');
    fs.writeFileSync(file, source);
    const files = [file];
    for (const [name, text] of Object.entries(extras ?? {})) {
      const extra = path.join(directory, name);
      fs.writeFileSync(extra, text);
      files.push(extra);
    }
    const program = ts.createProgram(files, { module: ts.ModuleKind.NodeNext, types: [] });
    const parsed = program.getSourceFile(file);
    assert.ok(parsed);
    const findings = checkErrorValues(parsed, file, program.getTypeChecker(), false, program).filter(
      ({ ruleId }) => ruleId === 'throw-non-error',
    );
    assert.equal(findings.length, 1, source);
    attachSiteFixes(findings, { comments: false });
    const edit = findings[0].fix;
    if (fix) {
      assert.equal(edit?.requiresReview, true, source);
      assert.match(edit.note ?? '', /caught value/);
      assert.equal(applyChangesToText(source, edit.changes).text, source.replace("'failure'", "new Error('failure')"));
      assert.equal(fs.readFileSync(file, 'utf8'), source);
    } else assert.equal(edit, undefined, source);
  }
});

function resolveReviewPaths(review: FindingFix): FindingFix {
  const snapshot = review.sourceSnapshot;
  assert.ok(snapshot?.membership);
  return {
    ...review,
    sourceSnapshot: {
      ...snapshot,
      files: snapshot.files.map((file) => path.resolve(file)),
      membership: { ...snapshot.membership, root: path.resolve(snapshot.membership.root) },
    },
  };
}

test('direct and unified throw edits refuse changed project source even if the target is unchanged', async (context) => {
  const root = tempDirectory(context, 'loadwise-throw-project-');
  const file = path.join(root, 'main.ts');
  const setup = path.join(root, 'setup.ts');
  const source = "import './setup.js'; export function fail() { throw 'failure'; }";
  const safeSetup = 'export const ready = true;';
  fs.writeFileSync(file, source);
  fs.writeFileSync(setup, safeSetup);
  const program = ts.createProgram([file, setup], {
    module: ts.ModuleKind.NodeNext,
    types: [],
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  const [finding] = checkErrorValues(parsed, file, program.getTypeChecker(), false, program);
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
  assert.equal(review.sourceSnapshot.files.length, 2);
  fs.writeFileSync(setup, safeSetup);
  assert.throws(
    () =>
      writeFixes([{ ...fromReport, id: 'throw-case', fix: resolveReviewPaths(review) }], root, {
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
  const program = ts.createProgram(files, { module: ts.ModuleKind.NodeNext, types: [] });
  const findings = files.map((file, index) => {
    const parsed = program.getSourceFile(file);
    assert.ok(parsed);
    const [finding] = checkErrorValues(parsed, file, program.getTypeChecker(), false, program);
    assert.equal(finding?.ruleId, 'throw-non-error');
    return { ...finding, id: 'throw-' + index };
  });
  const ids = findings.map(({ id }) => id);
  context.mock.method(console, 'log', () => {});
  const options = { json: true, checker: 'rel', project: root, format: false, comments: false };
  assert.equal(await applyChosenFixes(findings, ids, options), 0);
  for (const file of files) {
    assert.match(fs.readFileSync(file, 'utf8'), /new Error/);
    fs.writeFileSync(file, source);
  }

  const selected = findings.map((finding) => {
    assert.ok(finding.fix?.sourceSnapshot);
    return { ...finding, fix: resolveReviewPaths(finding.fix) };
  });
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
      () => writeFixes([...selected, peer], root, { format: false, verifyTypes: false, dryRun }),
      /another selected edit changes its project sources/,
    );
    assert.equal(fs.existsSync(path.join(root, 'setup.ts')), false);
  }
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), source);
  assert.equal(writeFixes(selected, root, { format: false, verifyTypes: false }).applied.length, 2);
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
  const parsed = ts.getParsedCommandLineOfConfigFile(
    config,
    {},
    {
      ...ts.sys,
      onUnRecoverableConfigFileDiagnostic: (diagnostic) => assert.fail(String(diagnostic.messageText)),
    },
  );
  assert.ok(parsed);
  const program = ts.createProgram(parsed.fileNames, parsed.options);
  const main = program.getSourceFile(file);
  assert.ok(main);
  const [finding] = checkErrorValues(main, file, program.getTypeChecker(), false, program);
  assert.equal(finding?.ruleId, 'throw-non-error');
  finding.id = 'inherited-config';
  await loadBuilders();
  attachSiteFixes([finding]);
  assert.ok(finding.fix?.sourceSnapshot?.files.some((name) => path.resolve(name) === inherited));
  const oldGeneration = ts.createProgram(parsed.fileNames, parsed.options);
  const oldMain = oldGeneration.getSourceFile(file);
  assert.ok(oldMain);

  const log = context.mock.method(console, 'log', () => {});
  const options = { json: true, checker: 'rel', project: root, format: false };
  fs.writeFileSync(inherited, JSON.stringify({ files: ['main.ts', 'setup.ts'] }));
  const broadened = checkErrorValues(oldMain, file, oldGeneration.getTypeChecker(), false, oldGeneration);
  assert.deepEqual(
    broadened.map(({ ruleId }) => ruleId),
    ['throw-non-error'],
  );
  attachSiteFixes(broadened);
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
  function scan(target?: string, lib?: string[], engine = 'auto') {
    fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ compilerOptions: { target, lib, types: [] } }));
    const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
    const result = spawnSync(process.execPath, [cli, 'rel', '-p', 'tsconfig.json', '--engine', engine, '--json'], {
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
    });
    assert.equal(result.status, 1, result.stderr);
    const output: { findings: Finding[] } = JSON.parse(result.stdout);
    return output.findings.filter(({ ruleId }) => ruleId === 'error-rethrown-without-cause');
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
  const defaultTargetEngines = ['js'];
  try {
    executable();
    defaultTargetEngines.push('native');
  } catch {
    // The native compiler is optional.
  }
  for (const engine of defaultTargetEngines) {
    assert.deepEqual(
      scan(undefined, undefined, engine).map(({ fix }) => fix?.changes),
      findings.map(({ fix }) => fix?.changes),
      engine,
    );
  }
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
  const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = (...args: string[]) =>
    spawnSync(process.execPath, args, {
      cwd: root,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    });
  const runtimeBefore = run(file);
  assert.equal(runtimeBefore.status, 0, runtimeBefore.stderr);
  assert.deepEqual(JSON.parse(runtimeBefore.stdout), ['wrapped', false]);
  const review = run(cli, 'fix', '--only', 'rel', '--apply', '--json');
  assert.equal(review.status, 0, review.stderr);
  const { id } = JSON.parse(review.stdout).pendingReview.find(({ ruleId }: Finding) => ruleId === rethrown[0]);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  const apply = run(cli, 'fix', '--only', 'rel', '--id', id, '--json');
  assert.equal(apply.status, 0, apply.stderr);
  assert.deepEqual(
    JSON.parse(apply.stdout).applied.map(({ id }: Finding) => id),
    [id],
  );
  const runtimeAfter = run(file);
  assert.equal(runtimeAfter.status, 0, runtimeAfter.stderr);
  assert.deepEqual(JSON.parse(runtimeAfter.stdout), ['wrapped', true]);
  const fixed = fs.readFileSync(file);
  const rescan = run(cli, 'rel', '--json');
  assert.equal(rescan.status, 0, rescan.stderr);
  assert.equal(JSON.parse(rescan.stdout).findings.length, 0);
  const second = run(cli, 'fix', '--only', 'rel', '--apply', '--json');
  assert.equal(second.status, 0, second.stderr);
  assert.equal(JSON.parse(second.stdout).applied.length, 0);
  assert.deepEqual(fs.readFileSync(file), fixed);
});

test('a reviewed Error cause fix refuses a stale catch binding above the throw', async (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-error-cause-stale-'), 'main.ts');
  const source = [
    'declare function load(): void;',
    'try {',
    '  load();',
    '} catch (error) {',
    "  throw new Error('wrapped');",
    '}',
  ].join('\n');
  fs.writeFileSync(file, source);
  const findings = withProgram(source, noPackages, (program, sourceFile) =>
    checkErrorValues(sourceFile, file, program.getTypeChecker(), true),
  );
  await loadBuilders();
  attachSiteFixes(findings, { comments: false });
  const fix = findings.find(({ ruleId }) => ruleId === rethrown[0])?.fix;
  assert.ok(fix?.requiresReview);
  const renamed = source.replace('catch (error)', 'catch (renamed)');
  assert.match(applyChangesToText(renamed, fix.changes).error ?? '', /changed since the scan/);
  assert.equal(
    applyChangesToText(source, fix.changes).text,
    source.replace("new Error('wrapped')", "new Error('wrapped', { cause: error })"),
  );
});

test('the checker keeps every name-based result for code without shadowing', () => {
  const cases: [string, string[]][] = [
    ["try { work(); } catch (err) { throw new Error('work failed'); }", rethrown],
    ["try { work(); } catch (err) { throw new globalThis.Error('work failed'); }", rethrown],
    ["try { work(); } catch (err) { throw (new Error('work failed')); }", rethrown],
    ['try { work(); } catch (error) { throw new TypeError(`bad config ${path}`); }', rethrown],
    ["try { work(); } catch (e) { throw new AggregateError([], 'gave up'); }", rethrown],
    ["try { work(); } catch (e) { throw Error('gave up'); }", rethrown],
    ['try { work(); } catch (err) { throw new Error(config.err); }', rethrown],
    ["try { work(); } catch (err) { throw new Error('work failed', { cause: err }); }", []],
    ["try { work(); } catch (err) { throw new Error('work failed', { cause: previous }); }", []],
    ["try { work(); } catch (err) { throw new domain.Error('not found'); }", []],
    ['try { work(); } catch (err) { throw new Error(`work failed: ${err}`); }', []],
    ["try { work(); } catch (err) { throw new NotFoundException('no such user'); }", []],
    ["try { work(); } catch (_error) { throw new Error('work failed'); }", []],
    ["try { work(); } catch (err) { callbacks.push(() => { throw new Error('later'); }); }", []],
    ["throw 'not found';", ['throw-non-error']],
    ['throw -1n;', ['throw-non-error']],
    ['throw undefined;', ['throw-non-error']],
    ["throw 'failed: ' + reason;", ['throw-non-error']],
    ['throw error;', []],
    ["throw Object.assign(new Error('x'), { status: 404 });", []],
    ['try { work(); } catch (err) { console.error(err.message); }', logged],
    ['try { work(); } catch (err) { console.error((err as Error).message); }', logged],
    ['try { work(); } catch (err) { if (err instanceof Error) console.error(err.message); }', logged],
    [
      'try { work(); } catch (err) { console.error(err.message); try { cleanup(); } catch (err) { console.error(err); } }',
      logged,
    ],
    ['try { work(); } catch (err) { console.error(err); }', []],
    ["try { work(); } catch (err) { logger.error({ err }, 'failed'); }", []],
    ['try { work(); } catch (err) { console.error(err.message); throw err; }', []],
    ['try { work(); } catch (err) { console.error(err.message); process.exit(1); }', []],
    ['try { work(); } catch (err) { console.error(err.message); report(err); }', []],
    ["try { work(); } catch (err) { logger.warn('failed: ' + err.message); }", []],
  ];
  for (const [source, expected] of cases) {
    assert.deepEqual(errorRules(source), expected, source);
    assert.deepEqual(errorRules(source, false), expected, `${source} (no checker)`);
  }
});

test('error-rethrown-without-cause ignores a local class that shadows a built-in error name', () => {
  const local = `class Error { constructor(readonly text: string) {} }
try { work(); } catch (err) { throw new Error('work failed'); }
export {};`;
  assert.deepEqual(errorRules(local), []);
  const parameter = `export function run(TypeError: new (text: string) => object) {
  try { work(); } catch (err) { throw new TypeError('work failed'); }
}`;
  assert.deepEqual(errorRules(parameter), []);
  assert.deepEqual(
    errorRules("try { work(); } catch (err) { throw new TypeError('work failed'); }\nexport {};"),
    rethrown,
  );
});

test('error-rethrown-without-cause needs the global object behind window.Error', () => {
  const shadowed = `export function run(window: { Error: new (text: string) => object }) {
  try { work(); } catch (err) { throw new window.Error('work failed'); }
}`;
  assert.deepEqual(errorRules(shadowed), []);
  assert.deepEqual(errorRules("try { work(); } catch (err) { throw new window.Error('work failed'); }"), rethrown);
});

test('error-rethrown-without-cause reads a bracket member of the global object', () => {
  assert.deepEqual(
    errorRules("try { work(); } catch (err) { throw new globalThis['Error']('work failed'); }"),
    rethrown,
  );
  assert.deepEqual(errorRules("try { work(); } catch (err) { throw new domain['Error']('work failed'); }"), []);
  assert.deepEqual(errorRules("try { work(); } catch (err) { throw new globalThis['AppError']('work failed'); }"), []);
});

test('error-rethrown-without-cause accepts a quoted or computed cause key', () => {
  for (const options of ["{ 'cause': previous }", "{ ['cause']: previous }", '({ cause: previous })'])
    assert.deepEqual(
      errorRules(`try { work(); } catch (err) { throw new Error('work failed', ${options}); }`),
      [],
      options,
    );
  for (const options of ['{ reason: previous }', '{ [causeKey]: previous }'])
    assert.deepEqual(
      errorRules(`try { work(); } catch (err) { throw new Error('work failed', ${options}); }`),
      rethrown,
      options,
    );
});

test('error-rethrown-without-cause does not count a nested binding or key that reuses the caught name', () => {
  const sources = [
    'try { work(); } catch (err) { throw new Error(describe((err: Error) => err.message)); }',
    "try { work(); } catch (err) { throw new Error(format({ err: 'failed' })); }",
  ];
  for (const source of sources) {
    assert.deepEqual(errorRules(source), rethrown, source);
    assert.deepEqual(errorRules(source, false), [], `${source} (no checker)`);
  }
  for (const source of [
    'try { work(); } catch (err) { throw new Error(describe(() => err.message)); }',
    'try { work(); } catch (err) { throw new Error(format({ err })); }',
  ])
    assert.deepEqual(errorRules(source), [], source);
});

test('error-rethrown-without-cause does not count a nested catch that reuses the caught name, with or without a checker', () => {
  const nested =
    'try { work(); } catch (err) { throw new Error(run(() => { try { return 1; } catch (err) { return err; } })); }';
  assert.deepEqual(errorRules(nested), rethrown);
  assert.deepEqual(errorRules(nested, false), rethrown);
  const outer =
    'try { work(); } catch (err) { throw new Error(run(() => { try { return 1; } catch { return err; } })); }';
  assert.deepEqual(errorRules(outer), []);
  assert.deepEqual(errorRules(outer, false), []);
});

test('error-logged-without-stack does not count a callback parameter that reuses the caught name', () => {
  const reused =
    'try { work(); } catch (err) { console.error(err.message); items.forEach((err) => console.error(err)); }';
  assert.deepEqual(errorRules(reused), logged);
  assert.deepEqual(errorRules(reused, false), []);
  const outer =
    'try { work(); } catch (err) { console.error(err.message); items.forEach((item) => console.error(err)); }';
  assert.deepEqual(errorRules(outer), []);
});

test('error-logged-without-stack reads a bracket message as the message', () => {
  for (const useChecker of [true, false]) {
    assert.deepEqual(errorRules("try { work(); } catch (err) { console.error(err['message']); }", useChecker), logged);
    assert.deepEqual(
      errorRules("try { work(); } catch (err) { console.error(err['message'], err['stack']); }", useChecker),
      [],
    );
  }
});

test('error-logged-without-stack recognises process.exit through syntax variants and the process module', () => {
  const exits = ["process['exit'](1);", '(process).exit(1);', 'process?.exit(1);'];
  for (const exit of exits)
    for (const useChecker of [true, false])
      assert.deepEqual(
        errorRules(`try { work(); } catch (err) { console.error(err.message); ${exit} }`, useChecker),
        [],
        exit,
      );
  const imported = `import proc from 'node:process';
try { work(); } catch (err) { console.error(err.message); proc.exit(1); }`;
  assert.deepEqual(errorRules(imported), []);
  const namespace = `import * as proc from 'process';
try { work(); } catch (err) { console.error(err.message); proc.exit(1); }`;
  assert.deepEqual(errorRules(namespace), []);
  assert.deepEqual(errorRules('try { work(); } catch (err) { console.error(err.message); worker.exit(1); }'), logged);
});

test('error-logged-without-stack does not treat a local process as ending the program', () => {
  const local = `export function handle(process: { exit(code: number): void }) {
  try { work(); } catch (err) { console.error(err.message); process.exit(1); }
}`;
  assert.deepEqual(errorRules(local), logged);
  assert.deepEqual(errorRules(local, false), []);
});

test('error-rethrown-without-cause reads cause only from the built-in error options argument', () => {
  const prefix = 'declare const previous: Error; declare function work(): void;';
  const iterable = '{ cause: previous, *[Symbol.iterator]() { yield previous; } }';
  for (const [expression, expected] of [
    [`new AggregateError(${iterable}, 'failed')`, rethrown],
    [`AggregateError(${iterable}, 'failed', { ['cause']: previous })`, []],
    ["new globalThis['AggregateError']([], 'failed', { cause: previous })", []],
    ["TypeError('failed', { cause: previous })", []],
    ["new Error(({ cause: previous, toString: () => 'failed' }) as unknown as string)", rethrown],
  ] as const) {
    const source = `${prefix} try { work(); } catch (failure) { throw ${expression}; }`;
    assert.deepEqual(errorRules(source), expected, expression);
  }
});

test('a global Error interface extension leaves the built-in constructor visible', () => {
  const files = { 'global.ts': 'export {}; declare global { interface Error { code?: string } }' };
  const source =
    "declare function work(): void; export function run() { try { work(); } catch (failure) { throw new Error('failed'); } }";
  const findings = withProgram(source, files, (program, sourceFile) =>
    checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()).map(({ ruleId }) => ruleId),
  );
  assert.deepEqual(findings, rethrown);
});

test('a CommonJS process property does not stand for the process module', () => {
  for (const binding of [
    "const proc = require('node:process').default;",
    "import nodeProcess = require('node:process'); const proc = nodeProcess.default;",
    "const { default: proc } = require('node:process');",
    "const proc = require('node:process').process;",
  ]) {
    const source = `${binding} try { work(); } catch (failure) { console.error(failure.message); proc.exit(1); }`;
    assert.deepEqual(errorRules(source), logged, binding);
  }
});

test('a real process import or require remains valid through a constant alias', () => {
  for (const binding of [
    "import nodeProcess from 'node:process'; const proc = nodeProcess;",
    "import * as nodeProcess from 'node:process'; const proc = nodeProcess.default;",
    "const nodeProcess = require('node:process'); const proc = nodeProcess;",
    "import nodeProcess = require('node:process'); const proc = nodeProcess;",
  ]) {
    const source = `${binding} try { work(); } catch (failure) { console.error(failure.message); proc.exit(1); }`;
    assert.deepEqual(errorRules(source), [], binding);
  }
});
test('a spread through the error options position can preserve the cause', () => {
  const prefix = 'declare const previous: Error; declare function work(): void;';
  for (const [details, thrown, expected] of [
    ["[[], 'failed']", 'new AggregateError(...details, { cause: previous })', []],
    ["['failed', { cause: previous }]", 'Error(...details)', []],
    ['[]', "new Error('failed', {}, ...details)", rethrown],
  ] as const) {
    const source = `${prefix} const details = ${details} as const;
      try { work(); } catch (failure) { throw ${thrown}; }`;
    assert.deepEqual(errorRules(source), expected, thrown);
  }
});

test('throw-non-error distinguishes the global undefined from a local binding', () => {
  const local = 'export function fail(undefined: Error) { throw undefined; }';
  const global = 'export function fail() { throw undefined; }';
  assert.deepEqual(errorRules(local), []);
  assert.deepEqual(errorRules(global), ['throw-non-error']);
  assert.deepEqual(errorRules(global, false), ['throw-non-error']);
});

test('error-logged-without-stack recognises non-zero process.exitCode assignments', () => {
  const clean = [
    'try { work(); } catch (err) { console.error(err.message); process.exitCode = 1; }',
    "try { work(); } catch (err) { console.error(err.message); process['exitCode'] = 1; }",
  ];
  for (const source of clean) {
    assert.deepEqual(errorRules(source), [], source);
    assert.deepEqual(errorRules(source, false), [], source);
  }
  const imported = `import proc from 'node:process';
try { work(); } catch (err) { console.error(err.message); proc.exitCode = 1; }`;
  assert.deepEqual(errorRules(imported), []);
  for (const cleared of ['0', '0x0', '0_0', '-0', 'undefined', 'void 0', 'null', 'code', '1; process.exitCode = 0']) {
    assert.deepEqual(
      errorRules(`try { work(); } catch (err) { console.error(err.message); process.exitCode = ${cleared}; }`),
      logged,
      cleared,
    );
  }
  for (const exit of [
    'process.exitCode ||= 1;',
    'process.exitCode = 1; process.exitCode ||= 0;',
    '(process.exitCode = 1);',
    'process.exitCode = 1; if (process.exitCode === 1) work();',
  ]) {
    assert.deepEqual(errorRules(`try { work(); } catch (err) { console.error(err.message); ${exit} }`), [], exit);
  }
  for (const exit of [
    'if (retry) process.exitCode = 1;',
    'process.exitCode = 1; if (retry) process.exitCode = 0;',
    'process.exitCode = 1; process.exitCode &&= 0;',
    'process.exitCode = 1; process.exitCode--;',
  ]) {
    assert.deepEqual(errorRules(`try { work(); } catch (err) { console.error(err.message); ${exit} }`), logged, exit);
  }
  assert.deepEqual(
    errorRules('try { work(); } catch (err) { console.error(err.message); worker.exitCode = 1; }'),
    logged,
  );
  const local = `export function handle(process: { exitCode: number }) {
  try { work(); } catch (err) { console.error(err.message); process.exitCode = 1; }
}`;
  assert.deepEqual(errorRules(local), logged);
});

test('a CLI catch can set its failure status in the same branch as the log and rethrow other errors', () => {
  const source = `try { work(); } catch (err) {
    if (err instanceof Error) {
      console.error(err.message);
      process.exitCode = 1;
    } else { throw err; }
  }`;
  for (const useChecker of [true, false]) {
    assert.deepEqual(errorRules(source, useChecker), []);
    assert.deepEqual(errorRules(source.replace('process.exitCode', 'if (fatal) process.exitCode'), useChecker), logged);
    const retry = source.replace('process.exitCode', 'if (retry) return; process.exitCode');
    assert.deepEqual(errorRules(`function run() { ${retry} }`, useChecker), logged);
    assert.deepEqual(errorRules(source.replace('1;', '1; process.exitCode = 0;'), useChecker), logged);
    assert.deepEqual(
      errorRules(source.replace('throw err; }', 'throw err; } process.exitCode = 0;'), useChecker),
      logged,
    );
  }
});

test('a CLI catch can report multiple known errors and rethrow the rest', () => {
  const source = `try { work(); } catch (error) {
    if (error instanceof PublishError) {
      console.error(error.message);
      process.exitCode = 1;
    } else if (error instanceof InstallError) {
      console.error(error.message);
      process.exitCode = 2;
    } else { throw error; }
  }`;
  for (const useChecker of [true, false]) {
    assert.deepEqual(errorRules(source, useChecker), []);
    assert.deepEqual(errorRules(source.replace('= 2;', '= 0;'), useChecker), logged);
    assert.deepEqual(errorRules(source.replace('else { throw error; }', ''), useChecker), logged);
    assert.deepEqual(errorRules(source.replace('= 1;', '= 1; process.exitCode = 0;'), useChecker), logged);
  }
});

test('error-logged-without-stack recognises Node process despite sibling JavaScript property writes', () => {
  const sibling = { 'startup.mjs': 'process.env.LOG_LEVEL = "fatal";' };
  const terminal = 'try { work(); } catch (err) { console.error(err.message); process.exitCode = 1; }';
  const rules = (source: string, companions: Record<string, string> = sibling) =>
    withProgram('', { ...companions, 'cli.mjs': source }, (program) => {
      const file = program.getSourceFiles?.().find(({ fileName }) => fileName.endsWith('/cli.mjs'));
      assert.ok(file);
      return checkErrorValues(file, 'cli.mjs', program.getTypeChecker())
        .filter(({ ruleId }) => ruleId === 'error-logged-without-stack')
        .map(({ ruleId }) => ruleId);
    });

  assert.deepEqual(rules(terminal), []);
  assert.deepEqual(rules(terminal.replace('process.exitCode = 1', 'read(process.exitCode)')), logged);
  assert.deepEqual(rules('const process = { exitCode: 0 }; ' + terminal), logged);
  assert.deepEqual(rules('process = { exitCode: 0 }; ' + terminal), logged);
  assert.deepEqual(rules('globalThis.process = { exitCode: 0 }; ' + terminal), logged);
  assert.deepEqual(rules("globalThis['process'] = { exitCode: 0 }; " + terminal), logged);
  assert.deepEqual(rules("global['process'] = { exitCode: 0 }; " + terminal), logged);
  assert.deepEqual(rules("const global = {}; global['process'] = {}; " + terminal), []);
  assert.deepEqual(
    rules("import nodeProcess from 'node:process'; globalThis.process ??= nodeProcess; " + terminal),
    [],
  );
  assert.deepEqual(rules('function local(process) { process = {}; } ' + terminal), []);
  assert.deepEqual(rules('function unused() { globalThis.process = {}; } ' + terminal), []);
  assert.deepEqual(rules('function replace() { globalThis.process = {}; } replace(); ' + terminal), logged);
  assert.deepEqual(rules(terminal, { 'startup.mjs': sibling['startup.mjs'] + ' process = { exitCode: 0 };' }), logged);
  assert.deepEqual(rules(terminal, { 'globals.d.ts': 'declare const process: { exitCode: number };' }), logged);
  assert.deepEqual(
    rules(terminal, {
      'vendor/node/globals.d.ts': `declare namespace NodeJS {
    interface Process { env: Record<string, string>; versions: Record<string, string>; exit(code?: number): never; exitCode?: number; }
  }
  declare var process: NodeJS.Process;`,
    }),
    [],
  );

  const exiting = terminal.replace('process.exitCode = 1;', 'process.exit(1);');
  assert.deepEqual(rules(exiting.replace('process.exit(1);', 'process.exit(1); globalThis.process = {};')), []);
  assert.deepEqual(
    rules(
      exiting.replace(
        'process.exit(1);',
        'replace(); process.exit(1); function replace() { globalThis.process = {}; }',
      ),
    ),
    logged,
  );
  for (const target of ['process.exit', "process['exit']", "global['process']['exit']"]) {
    assert.deepEqual(
      rules("import './patch.mjs'; " + exiting, { ...sibling, 'patch.mjs': `${target} = () => {};` }),
      logged,
      target,
    );
  }
  assert.deepEqual(
    rules("import './patch.js'; " + terminal, { ...sibling, 'patch.ts': 'globalThis.process = { exitCode: 0 };' }),
    logged,
  );
});

test('a guarded clone with an unresolved stack stays available for review', () => {
  const source = `import { result } from 'missing-package';
if (result.error) {
  const { error } = result;
  throw { ...error, stack: error.stack };
}`;
  const findings = errorFindings(source);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'throw-non-error');
  assert.equal(findings[0].line, 4);
  assert.match(findings[0].contextualReason ?? '', /stack/);
  assert.match(findings[0].message, /instanceof Error/);
  assert.doesNotMatch(findings[0].message, /has no stack/);
  const wrapped = source.replace(
    'throw { ...error, stack: error.stack };',
    'throw ({ ...error, stack: error.stack });',
  );
  assert.ok(errorFindings(wrapped)[0].contextualReason);
  const logged = source.replace('const { error }', 'console.info(JSON.stringify(result, null, 2)); const { error }');
  assert.ok(errorFindings(logged)[0].contextualReason);
  for (const control of [
    source.replace('const { error }', 'result.error = {}; const { error }'),
    source.replace('const { error }', 'replace(result); const { error }'),
    source.replace('const { error }', 'console.info(result.error = {}); const { error }'),
    source.replace('const { error }', 'delete result.error.stack; const { error }'),
    source.replace('if (result.error)', 'if (result.other)'),
    source.replace('const { error }', 'let { error }'),
    source.replace('= result;', '= other;'),
    source.replace('const { error }', 'const result = other; const { error }'),
    source.replace('throw {', 'error.stack = undefined; throw {'),
    source.replace('error.stack', 'other.stack'),
    source.replace('error.stack', 'error.stack, ...extra'),
    source.replace('error.stack', 'error.stack, stack: undefined'),
    source.replace("import { result } from 'missing-package';", 'declare const result: {error: {message: string}};'),
  ]) {
    const [finding] = errorFindings(control);
    assert.equal(finding.ruleId, 'throw-non-error', control);
    assert.equal(finding.contextualReason, undefined, control);
  }
});

test('throw-non-error accepts cloned error objects that preserve stack', () => {
  const prefix = 'declare const error: Error;';
  assert.deepEqual(errorRules(`${prefix}\nthrow { ...error, stack: error.stack };`), []);
  assert.deepEqual(errorRules(`${prefix}\nthrow { ...error, stack: error.stack, ...{ marker: true } };`), []);
  // An alias may come from another binding or an earlier value, so only an in-place read counts.
  assert.deepEqual(errorRules(`${prefix}\nconst stack = error.stack;\nthrow { ...error, stack };`), [
    'throw-non-error',
  ]);
  assert.deepEqual(errorRules(`${prefix}\nthrow { ...error, stack: '' };`), ['throw-non-error']);
  assert.deepEqual(errorRules(`${prefix}\ndeclare const other: Error;\nthrow { ...error, stack: other.stack };`), [
    'throw-non-error',
  ]);
  assert.deepEqual(errorRules(`${prefix}\nthrow { ...error };`), ['throw-non-error']);
  assert.deepEqual(errorRules(`${prefix}\nthrow { message: error.message };`), ['throw-non-error']);
  assert.deepEqual(errorRules(`${prefix}\nthrow { ...error, stack: undefined };`), ['throw-non-error']);
  const overwritten = [
    `${prefix}\nthrow { ...error, stack: error.stack, stack: '' };`,
    `${prefix}\ndeclare const extra: object;\nthrow { ...error, stack: error.stack, ...extra };`,
    'declare function make(): Error;\nthrow { ...make(), stack: make().stack };',
    'declare const record: { message: string };\nthrow { ...record, stack: (record as any).stack };',
    `declare const maybe: Error | undefined;\nthrow { ...maybe, stack: maybe?.stack };`,
    `${prefix}\nthrow { ...error, stack: error.stack, get stack() { return ''; } };`,
    `${prefix}\ndeclare const key: string;\nthrow { ...error, stack: error.stack, [key]: '' };`,
  ];
  for (const source of overwritten) assert.deepEqual(errorRules(source), ['throw-non-error'], source);
});

const loggerPackages = {
  'node_modules/pino/package.json': '{"name":"pino","types":"index.d.ts"}',
  'node_modules/pino/index.d.ts': [
    'interface LogFn { (object: object, message?: string, ...args: unknown[]): void; (message: string, ...args: unknown[]): void; }',
    'export interface BaseLogger { info: LogFn; error: LogFn; fatal: LogFn; }',
    'export type Logger = BaseLogger & { child(bindings: object): Logger };',
    'declare function pino(options?: object): Logger;',
    'declare namespace pino { function destination(): { write(line: string): void }; }',
    'export default pino;',
  ].join('\n'),
  'node_modules/@types/bunyan/package.json': '{"name":"@types/bunyan","types":"index.d.ts"}',
  'node_modules/@types/bunyan/index.d.ts':
    'declare class Logger { error(...params: unknown[]): void; }\nexport = Logger;',
};

function libraryLoggerRules(body: string): string[] {
  const source = [
    "import pino from 'pino';",
    "import Bunyan = require('bunyan');",
    'declare function work(): void;',
    'const appLog = pino();',
    'const hookOptions = { hooks: { logMethod(args: unknown[], method: Function) { method(...args); } } };',
    'const hooked = pino({ hooks: hookOptions.hooks });',
    'const optioned = pino(hookOptions);',
    'declare const verbose: boolean;',
    'const either = verbose ? pino({ hooks: hookOptions.hooks }) : pino();',
    'class Worker { private readonly hookedLog = pino({ hooks: hookOptions.hooks }); run() { try { work(); } catch (err) { this.hookedLog.error("payment failed", err); } } }',
    `export function run(trail: Bunyan) { try { work(); } catch (err) { ${body} } }`,
  ].join('\n');
  return withProgram(source, loggerPackages, (program, sourceFile) =>
    checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
  ).map(({ ruleId }) => ruleId);
}

test('error-logged-without-stack recognises pino and bunyan loggers by type', () => {
  assert.deepEqual(libraryLoggerRules('appLog.error(err.message);'), logged);
  assert.deepEqual(libraryLoggerRules('trail.error(err.message);'), logged);
  assert.deepEqual(libraryLoggerRules('appLog.error({ err }, err.message);'), []);
  assert.deepEqual(libraryLoggerRules('trail.error(err);'), []);
});

test('error-logged-without-stack reports a pino error passed after a plain string message', () => {
  assert.deepEqual(libraryLoggerRules("appLog.error('payment failed', err);"), logged);
  assert.deepEqual(libraryLoggerRules("appLog.error({ err }, 'payment failed');"), []);
  assert.deepEqual(libraryLoggerRules("appLog.error('payment failed: %o', err);"), logged);
  assert.deepEqual(libraryLoggerRules("hooked.error('payment failed', err);"), []);
  assert.deepEqual(libraryLoggerRules("optioned.error('payment failed', err);"), []);
  assert.deepEqual(libraryLoggerRules("either.error('payment failed', err);"), []);
  assert.deepEqual(libraryLoggerRules("appLog.error('payment failed', err); throw err;"), []);
  assert.deepEqual(libraryLoggerRules("appLog.error('payment failed', err); if (fatal) throw err;"), logged);
  assert.deepEqual(libraryLoggerRules("trail.error('payment failed', err);"), []);
});

const exportedLoggers = {
  ...loggerPackages,
  'log.ts': [
    "import pino from 'pino';",
    'const hooks = { logMethod(args: unknown[], method: Function) { method(...args); } };',
    'export const hookedLog = pino({ hooks });',
    'export const plainLog = pino();',
    'export default pino({ hooks });',
  ].join('\n'),
};

function pinoShapeRules(body: string): string[] {
  const source = [
    "import pino from 'pino';",
    "import hookedDefault, { hookedLog, plainLog } from './log.js';",
    'declare function work(): void;',
    'declare function makeDeps(): { log: ReturnType<typeof pino> };',
    'declare const destination: { write(line: string): void };',
    'const hooks = { logMethod(args: unknown[], method: Function) { method(...args); } };',
    'const appLog = pino();',
    'const toFile = pino({ level: "info" }, destination);',
    'const unsetHooks = pino({ hooks: undefined });',
    'const hookedChild = pino({ hooks }).child({ hooks: true });',
    'const plainChild = appLog.child({ hooks: true });',
    'const deps = { log: pino({ hooks }), plain: pino() };',
    'const { log: destructured, plain: destructuredPlain } = deps;',
    'const { log: opaque } = makeDeps();',
    'class Worker {',
    '  private log = pino();',
    '  private assigned: ReturnType<typeof pino>;',
    '  constructor() { this.log = pino({ hooks }); this.assigned = pino({ hooks }); }',
    `  run(id: string) { try { work(); } catch (err) { ${body} } }`,
    '}',
  ].join('\n');
  return withProgram(source, exportedLoggers, (program, sourceFile) =>
    checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
  ).map(({ ruleId }) => ruleId);
}

test('error-logged-without-stack reports a pino error after any string message, nested or formatted', () => {
  for (const body of [
    'appLog.error(`payment ${id} failed`, err);',
    "appLog.error('payment %s failed', id, err);",
    "appLog.error('payment failed: %s', err);",
    "appLog.error('payment failed: 100%% %j', err);",
    "appLog.error('payment failed', { err });",
    "appLog.error('payment failed', { cause: err, id });",
    "appLog.error('payment failed', [err]);",
    "appLog.error('payment failed', { err: 'earlier', err });",
    "appLog.error('payment failed', { ...{ err } });",
    "appLog.error('payment failed', [...[err]]);",
    "const extra = {}; appLog.error('payment failed', { ...{ err }, ...extra });",
    "appLog.error('payment failed: %j', { err, stack: undefined });",
    "appLog.error('payment failed: %j', { err, stack: 'unrelated' });",
    // A computed key held in a readable const still names the hooks option, so an unset hook is read.
    "const key = 'hooks'; pino({ [key]: undefined }).error('payment failed', err);",
  ])
    assert.deepEqual(pinoShapeRules(body), logged, body);
  for (const body of [
    "appLog.error('payment failed', { stack: err.stack });",
    "appLog.error('payment failed', { err, err: 'final' });",
    "const key = 'err'; appLog.error('payment failed', { err, [key]: 'redacted' });",
    "appLog.error('payment failed: %j', { err, stack: err.stack });",
    "appLog.error('payment failed: %j', { err, nested: { stack: err.stack } });",
    "appLog.error('payment failed', { nested: { message: err }, ...{ nested: { message: 'final' } } });",
    'appLog.error({ err }, `payment ${id} failed`);',
  ])
    assert.deepEqual(pinoShapeRules(body), [], body);
  for (const body of [
    "appLog.error('payment failed', { err, stack: err.stack });",
    "appLog.error('payment failed: %s', { err, stack: err.stack });",
  ])
    assert.deepEqual(pinoShapeRules(body), logged, body);
});

test('error-logged-without-stack reads pino options through destinations, children, imports and destructuring', () => {
  for (const body of [
    "toFile.error('payment failed', err);",
    "pino(pino.destination()).error('payment failed', err);",
    "const stream = pino.destination(); pino(stream).error('payment failed', err);",
    "unsetHooks.error('payment failed', err);",
    "plainChild.error('payment failed', err);",
    "plainLog.error('payment failed', err);",
    "destructuredPlain.error('payment failed', err);",
    "const plainOptions = { level: 'info' }; pino({ ...plainOptions }).error('payment failed', err);",
    "pino(destination).error('payment failed', err);",
    "const { logger = pino({ hooks }) } = { logger: undefined }; logger.error('payment failed', err);",
  ])
    assert.deepEqual(pinoShapeRules(body), body.includes('logger = pino({ hooks })') ? [] : logged, body);
  for (const body of [
    "hookedChild.error('payment failed', err);",
    "hookedLog.error('payment failed', err);",
    "hookedDefault.error('payment failed', err);",
    "destructured.error('payment failed', err);",
    "opaque.error('payment failed', err);",
    "const hookOptions = { hooks }; pino({ ...hookOptions }).error('payment failed', err);",
  ])
    assert.deepEqual(pinoShapeRules(body), [], body);
  // A class logger property written with `hooks` after its initializer is followed to the write.
  assert.deepEqual(pinoShapeRules("this.log.error('payment failed', err);"), []);
  assert.deepEqual(pinoShapeRules("this.assigned.error('payment failed', err);"), []);
});

test('error-logged-without-stack understands an unset Pino hook and string unions', () => {
  assert.deepEqual(libraryLoggerRules("const hooks = undefined; pino({ hooks }).error('failed', err);"), logged);
  assert.deepEqual(
    libraryLoggerRules("const message = verbose ? 'failed' : 'retry'; appLog.error(message, err);"),
    logged,
  );
  const exportedOptionsSource = [
    "import pino from 'pino';",
    'declare function work(): void;',
    'export const sharedOptions = {};',
    'export function run() {',
    '  const log = pino(sharedOptions);',
    "  try { work(); } catch (err) { log.error('failed', err); }",
    '}',
  ].join('\n');
  assert.deepEqual(
    withProgram(exportedOptionsSource, exportedLoggers, (program, sourceFile) =>
      checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
    ).map(({ ruleId }) => ruleId),
    [],
  );
  const otherInstanceSource = [
    "import pino from 'pino';",
    'declare function work(): void;',
    'const hooks = { logMethod(args: unknown[], method: Function) { method(...args); } };',
    'class Svc {',
    '  private log = pino();',
    '  run(other: Svc) {',
    '    other.log = pino({ hooks });',
    "    try { work(); } catch (err) { this.log.error('failed', err); }",
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(
    withProgram(otherInstanceSource, exportedLoggers, (program, sourceFile) =>
      checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
    ).map(({ ruleId }) => ruleId),
    logged,
  );
  const mixedUnionSource = [
    "import pino from 'pino';",
    'declare function work(): void;',
    'declare const maybeMsg: string | undefined;',
    'const log = pino();',
    'try { work(); } catch (err) { log.error(maybeMsg, err); }',
  ].join('\n');
  assert.deepEqual(
    withProgram(mixedUnionSource, exportedLoggers, (program, sourceFile) =>
      checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
    ).map(({ ruleId }) => ruleId),
    logged,
  );
  const earlierLogSource = [
    "import pino from 'pino';",
    'declare function work(): void;',
    'const hooks = { logMethod(args: unknown[], method: Function) { method(...args); } };',
    'class Svc {',
    '  private log = pino();',
    '  run() {',
    "    try { work(); } catch (err) { this.log.error('failed', err); }",
    '    this.log = pino({ hooks });',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(
    withProgram(earlierLogSource, exportedLoggers, (program, sourceFile) =>
      checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
    ).map(({ ruleId }) => ruleId),
    logged,
  );
  assert.deepEqual(pinoShapeRules("appLog.error('failed: %s\\n%s', err, err.stack);"), []);
  assert.deepEqual(pinoShapeRules("appLog.error('failed: %s', err, err.stack);"), logged);
  // A stable message or template evaluates to the same format string as a literal one.
  assert.deepEqual(pinoShapeRules("const msg = 'failed: %s\\n%s'; appLog.error(msg, err, err.stack);"), []);
  assert.deepEqual(pinoShapeRules('appLog.error(`failed: %s\\n%s`, err, err.stack);'), []);
  assert.deepEqual(pinoShapeRules("const msg = 'failed: %s'; appLog.error(msg, err);"), logged);
  assert.deepEqual(pinoShapeRules('appLog.error(`failed: ${err.stack}`);'), []);
});

// A private method nothing references cannot run before the log site, so its configured logger does not
// hide the plain logger's lost stack. A called method still counts.
test('error-logged-without-stack ignores a logger written by an uncalled private method', () => {
  const source = [
    "import pino from 'pino';",
    'declare function work(): void;',
    'const hooks = { logMethod(args: unknown[], method: Function) { method(...args); } };',
    'class Svc {',
    '  private log = pino();',
    '  private configure() { this.log = pino({ hooks }); }',
    "  run() { try { work(); } catch (err) { this.log.error('failed', err); } }",
    '}',
  ].join('\n');
  assert.deepEqual(
    withProgram(source, exportedLoggers, (program, sourceFile) =>
      checkErrorValues(sourceFile, 'main.ts', program.getTypeChecker()),
    ).map(({ ruleId }) => ruleId),
    logged,
  );
});

test('cyclic object spreads stop while checking serialized stack properties', () => {
  assert.doesNotThrow(() =>
    errorRules(
      'function run(){ try { work(); } catch(error) { const fields = {...fields}; console.error(JSON.stringify({...fields, message: error.message})); } }',
    ),
  );
});
