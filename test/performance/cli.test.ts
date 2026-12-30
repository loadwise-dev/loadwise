import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';
import ts from 'typescript';
import type { Finding } from '../../lib/shared/types.js';
import type { FileMap } from '../types/project-files.js';
import { parseReport } from '../types/cli-report.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { showReviewFirst } from '../shared/show-review-first.js';
import { showUnprovenRulesInChildren } from '../shared/show-review-first.js';

showUnprovenRulesInChildren();

type VisibleNames = (
  requests: { id?: number; customerId?: number }[],
  customers: { id: number; name: string }[],
  request: { body: { allowed: number[] } },
) => unknown;

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const root = packageRoot;
function run(args: string[], cwd = root) {
  return spawnSync(process.execPath, [bin, ...showReviewFirst(['perf', ...args])], { cwd, encoding: 'utf8' });
}

// Without the review-first flag, for tests that assert what the default output hides.
function runDefault(args: string[], cwd = root) {
  return spawnSync(process.execPath, [bin, 'perf', ...args], { cwd, encoding: 'utf8' });
}

function fixture(context: TestContext, files: FileMap) {
  const directory = tempDirectory(context, 'loadwise-cli-');
  for (const [name, contents] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), contents);
  return directory;
}

test('CLI detects all sample problems and accepts the indexed implementation', () => {
  const slow = run(['examples/slow.ts', '--json']);
  assert.equal(slow.status, 1, slow.stderr);
  const result = parseReport(slow.stdout);
  assert.equal(result.scannedFiles, 1);
  assert.deepEqual(
    result.findings.map(({ ruleId, file, line, column }) => ({ ruleId, file, line, column })),
    [
      { ruleId: 'array-repeated-membership', file: 'examples/slow.ts', line: 6, column: 50 },
      { ruleId: 'array-repeated-find', file: 'examples/slow.ts', line: 7, column: 48 },
      { ruleId: 'reduce-copy-accumulator', file: 'examples/slow.ts', line: 8, column: 52 },
    ],
  );
  const clean = run(['examples/indexed.ts']);
  assert.equal(clean.status, 0, clean.stderr);
  assert.match(clean.stdout, /0 finding/);
});

function applyAndVerifySelectedFixes(
  directory: string,
  filename: string,
  expectedFixes: number,
  reviewedRule: string,
): Buffer {
  const sample = path.join(directory, filename);
  const { findings } = parseReport(run([filename, '--json'], directory).stdout);
  assert.equal(findings.length, expectedFixes);
  assert.deepEqual(
    findings.filter(({ fix }) => fix?.requiresReview).map(({ ruleId }) => ruleId),
    [reviewedRule],
  );
  const ids = findings.map(({ id }) => {
    assert.ok(id);
    return id;
  });
  const firstRun = run([filename, '--fix', '--only', ids.join(','), '--json'], directory);
  assert.equal(firstRun.status, 0, firstRun.stderr);
  assert.deepEqual(JSON.parse(firstRun.stdout).applied.sort(), ids.sort());
  const fixed = fs.readFileSync(sample);

  const rescan = run([filename, '--json'], directory);
  assert.equal(rescan.status, 0, rescan.stderr);
  assert.deepEqual(parseReport(rescan.stdout).findings, []);

  const secondRun = run([filename, '--fix', '--yes'], directory);
  assert.equal(secondRun.status, 0, secondRun.stderr);
  assert.deepEqual(fs.readFileSync(sample), fixed, 'a second fix run must preserve every byte');
  return fixed;
}

test('selected collection fixes preserve example results and converge after one CLI run', (context) => {
  const original = fs.readFileSync(path.join(root, 'examples/slow.ts'), 'utf8');
  const indexed = fs.readFileSync(path.join(root, 'examples/indexed.ts'), 'utf8');
  const directory = fixture(context, { 'sample.ts': original });
  const fixed = applyAndVerifySelectedFixes(directory, 'sample.ts', 3, 'array-repeated-find');
  const implementations = [original, indexed, fixed.toString('utf8')].map((code) => {
    const compiled = ts.transpileModule(code, {
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2022,
      },
    });
    const exports: { visibleNames?: VisibleNames } = {};
    new Function('exports', compiled.outputText)(exports);
    assert.ok(exports.visibleNames, 'expected the example to export visibleNames');
    return exports.visibleNames;
  });
  const ids = [2, 7, Number.NaN, 2, 5, 11, -0];
  const customers = [
    { id: 2, name: 'first' },
    { id: 2, name: 'later' },
    { id: Number.NaN, name: 'skip' },
    { id: 0, name: 'zero' },
  ];
  const sparseOrders = [{ id: 0, customerId: 2 }];
  sparseOrders[2] = { id: 2, customerId: 7 };
  for (const visible of implementations) {
    assert.deepEqual(visible(sparseOrders, customers, { body: { allowed: [2, 7] } }), ['first', 'Unknown']);
    assert.deepEqual(visible([], [], { body: { allowed: [] } }), []);
    assert.deepEqual(
      visible(
        ids.map((customerId, id) => ({ id, customerId })),
        customers,
        { body: { allowed: [2, 7, Number.NaN, 0] } },
      ),
      ['first', 'Unknown', 'Unknown', 'first', 'zero'],
    );
  }
});

test('async file-read autofix preserves UTF-8 text and missing-file rejection', async (context) => {
  const source = `import * as disk from 'node:fs';
export async function readText(filename) {
  return disk.readFileSync(filename, 'utf8');
}
`;
  const text = 'A multilingual file: café · مرحبا\n';
  const directory = fixture(context, { 'original.mjs': source, 'fixed.mjs': source, 'data.txt': text });
  applyAndVerifySelectedFixes(directory, 'fixed.mjs', 1, 'node-sync-fs-in-async');

  for (const filename of ['original.mjs', 'fixed.mjs']) {
    const { readText }: { readText: (filename: string) => Promise<string> } = await import(
      pathToFileURL(path.join(directory, filename)).href
    );
    assert.equal(await readText(path.join(directory, 'data.txt')), text);
    await assert.rejects(readText(path.join(directory, 'missing.txt')), { code: 'ENOENT' });
  }
});

test('default solution follows references and honors JS config inputs and rule exclusions', (context) => {
  const directory = fixture(context, {
    'tsconfig.json': JSON.stringify({ files: [], references: [{ path: './child.json' }] }),
    'child.json': JSON.stringify({
      compilerOptions: { allowJs: true, target: 'ES2022' },
      files: ['server.cjs'],
      exclude: ['excluded.ts'],
    }),
    'server.cjs': 'const {readFileSync: read} = require("node:fs"); async function load() { return read("demo"); }',
    'excluded.ts': 'const !!!',
  });
  const finding = run(['--json'], directory);
  assert.equal(finding.status, 1, finding.stderr);
  assert.equal(JSON.parse(finding.stdout).findings[0].ruleId, 'node-sync-fs-in-async');
  fs.writeFileSync(path.join(directory, 'unlisted.ts'), 'const !!!');
  // A directory gets fallback coverage, while a named config keeps its declared inputs.
  const partial = run(['-p', '.', '--json'], directory);
  assert.equal(partial.status, 2, partial.stderr);
  const report = parseReport(partial.stdout);
  assert.deepEqual(
    report.skippedFiles?.map((skipped) => skipped.file),
    ['unlisted.ts'],
  );
  assert.deepEqual(
    report.findings.map((item) => item.file),
    ['server.cjs'],
  );
  assert.match(partial.stderr, /1 additional source file\(s\).*\(unlisted\.ts\)/);
  const ignored = run(['-p', 'tsconfig.json', '--ignore', 'node-sync-fs-in-async', '--json'], directory);
  assert.equal(ignored.status, 0, ignored.stderr);
  assert.deepEqual(
    { ...JSON.parse(ignored.stdout), engine: undefined },
    { scannedFiles: 1, findings: [], engine: undefined },
  );
});

test('bad code, missing files, invalid configs and unknown rules fail with exit 2', (context) => {
  const directory = fixture(context, { 'bad.ts': 'const !!!', 'config.json': '{ "files": 5 }' });
  for (const args of [['bad.ts'], ['missing.ts'], ['-p', 'config.json'], ['--ignore', 'typo'], ['-p', '.', 'bad.ts']]) {
    const result = run(args, directory);
    assert.equal(result.status, 2, result.stdout);
    assert.ok(result.stderr.trim());
  }
});

test('absent configured root files are noted while existing roots are checked', (context) => {
  const directory = fixture(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022' }, files: ['app.ts', 'uninstalled.d.ts'] }),
    'app.ts': 'export const app = 1;\n',
  });
  const result = run(['--json'], directory);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(parseReport(result.stdout).scannedFiles, 1);
  assert.equal(result.stderr.match(/uninstalled\.d\.ts/g)?.length, 1);
  assert.match(result.stderr, /checked the project without it/);
});

test('Flow syntax skips share a note while ordinary syntax errors keep their own diagnostic', (context) => {
  const directory = fixture(context, {
    'jsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022' } }),
    'first.js': '// @flow\nopaque type First = string;\n',
    'second.js': '/* @flow */\nopaque type Second = string;\n',
    'imports.js': "// @flow\nimport typeof App from './app';\n",
    'exact.js': '// @flow\ntype Exact = {| name: string |};\n',
    'bad.js': 'const = ;\n',
    'broken.js': '// @flow\nconst = ;\n',
    'regex.js': '// @flow\nconst brace = /{|/; run(brace;\n',
    'string.js': "// @flow\nrun('|}';\n",
    'mixed.js': '// @flow\nconst count: number = 1;\nrun(count;\n',
    'opaque-mixed.js': '// @flow\nopaque type Id = string;\nrun(1;\n',
    'app.js': 'export const app = 1;\n',
  });
  const flowFiles = ['exact.js', 'first.js', 'imports.js', 'second.js'];
  const ordinaryErrors = { 'broken.js': 2, 'regex.js': 2, 'string.js': 2, 'mixed.js': 3, 'opaque-mixed.js': 3 };
  const result = run(['--json'], directory);
  assert.equal(result.status, 2, result.stderr);
  const report: { scannedFiles: number; skippedFiles: { file: string }[] } = JSON.parse(result.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(
    report.skippedFiles.map(({ file }) => file).sort(),
    ['bad.js', ...Object.keys(ordinaryErrors), ...flowFiles].sort(),
  );
  assert.equal(result.stderr.match(/4 Flow-typed files were skipped/g)?.length, 1);
  assert.match(result.stderr, /bad\.js/);
  for (const [file, line] of Object.entries(ordinaryErrors))
    assert.match(result.stderr, new RegExp(`${file}\\(${line},\\d+\\).*expected.*Skipped that file`));
  for (const file of flowFiles) assert.ok(!result.stderr.includes(file), result.stderr);
});

test('contextual findings are counted by default and retrievable at their original locations', (context) => {
  const directory = fixture(context, {
    'service.js': [
      "const { readFileSync } = require('node:fs');",
      'exports.handle = async function () {',
      '  // loadwise-reviewed node-sync-fs-in-async -- Read a one-time fixture.',
      "  readFileSync('fixture');",
      '};',
    ].join('\n'),
  });
  const checked = runDefault(['service.js', '--json'], directory);
  assert.equal(checked.status, 0, checked.stderr);
  assert.deepEqual(
    { ...JSON.parse(checked.stdout), engine: undefined },
    { scannedFiles: 1, findings: [], contextualFindingCount: 1, engine: undefined },
  );
  // A listed contextual finding never counts toward the exit code.
  const full = run(['service.js', '--json', '--include-contextual'], directory);
  assert.equal(full.status, 0, full.stderr);
  const { findings, contextualFindingCount } = JSON.parse(full.stdout);
  assert.equal(contextualFindingCount, 1);
  assert.equal(findings[0].line, 4);
  assert.match(findings[0].contextualReason, /one-time fixture/);
  const contract = run(['service.js', '--include-contextual', '--fail-on', 'contract'], directory);
  assert.equal(contract.status, 0, contract.stderr);
  const ignored = run(['service.js', '--json', '--include-contextual', '--ignore', 'node-sync-fs-in-async'], directory);
  assert.deepEqual(
    { ...JSON.parse(ignored.stdout), engine: undefined },
    { scannedFiles: 1, findings: [], engine: undefined },
  );
});

test('help respects option terminators and cannot hide a missing option value', (context) => {
  const directory = fixture(context, { '--help': '{"resourceSpans":[]}' });
  const trace = run(['traces', '--json', '--', '--help'], directory);
  assert.equal(trace.status, 0, trace.stderr);
  assert.equal(JSON.parse(trace.stdout).scannedSpans, 0);
  assert.equal(run(['--policy', '--help'], directory).status, 2);
  for (const args of [['--help'], ['plan', '-h'], ['polyglot', '--help'], ['traces', '-h']]) {
    const help = run(args, directory);
    assert.equal(help.status, 0, help.stderr);
    assert.match(help.stdout, /Usage:/);
  }
});

test('a shared file can resolve to a built-in array in just one referenced project', (context) => {
  const child = (pathKey: string) =>
    JSON.stringify({
      compilerOptions: { target: 'ES2022', baseUrl: '.', paths: { models: [pathKey] } },
      files: ['service.ts'],
    });
  const directory = fixture(context, {
    'tsconfig.json': JSON.stringify({
      files: [],
      references: [{ path: './custom.json' }, { path: './array.json' }, { path: './duplicate.json' }],
    }),
    'custom.json': child('custom.d.ts'),
    'array.json': child('array.d.ts'),
    'duplicate.json': child('array.d.ts'),
    'custom.d.ts': 'export interface Labels { includes(id: string): boolean }',
    'array.d.ts': 'export type Labels = string[];',
    'service.ts':
      "import type { Labels } from 'models'; export async function filter(ids: string[], db: { find(): Promise<Labels> }) { const labels = await db.find(); return ids.filter(id => labels.includes(id)); }",
  });
  const checked = run(['--json'], directory);
  assert.equal(checked.status, 1, checked.stderr);
  const result = JSON.parse(checked.stdout);
  assert.equal(result.scannedFiles, 1);
  assert.deepEqual(
    result.findings.map((finding: Finding) => finding.ruleId),
    ['array-repeated-membership'],
  );
});

test('trace CLI returns 1 at the threshold, 0 above it and 2 for invalid input', (context) => {
  const example = path.join(root, 'examples/repeated-db.otlp.json');
  const flagged = run(['traces', example, '--json']);
  assert.equal(flagged.status, 1, flagged.stderr);
  const result = JSON.parse(flagged.stdout);
  assert.equal(result.findings[0].count, 5);
  assert.equal(result.findings[0].system, 'mongodb');
  assert.equal(run(['traces', example, '--threshold', '6']).status, 0);
  assert.equal(run(['traces', example, '--threshold', '1']).status, 2);
  const directory = fixture(context, { 'invalid.json': 'SECRET-SENTINEL' });
  const invalid = run(['traces', 'invalid.json'], directory);
  assert.equal(invalid.status, 2);
  assert.doesNotMatch(invalid.stdout + invalid.stderr, /SECRET-SENTINEL/);
});

test('plan CLI recognizes both engines and rejects estimates', (context) => {
  for (const [file, engine] of [
    ['postgres-plan.json', 'postgresql'],
    ['mongo-plan.json', 'mongodb'],
  ]) {
    const result = run(['plan', 'examples/' + file, '--json']);
    assert.equal(result.status, 1, result.stderr);
    assert.equal(JSON.parse(result.stdout).engine, engine);
  }
  const directory = fixture(context, {
    'indexed.json': JSON.stringify([{ Plan: { 'Node Type': 'Index Scan', 'Actual Rows': 1, 'Actual Loops': 1 } }]),
    'estimate.json': JSON.stringify([{ Plan: { 'Node Type': 'Seq Scan', 'Plan Rows': 50 } }]),
  });
  assert.equal(run(['plan', 'indexed.json'], directory).status, 0);
  assert.equal(run(['plan', 'estimate.json'], directory).status, 2);
});

test('JavaScript a tsconfig leaves out without allowJs is still checked', (context) => {
  const syncRead = 'const { readFileSync } = require("node:fs");\nmodule.exports = async () => readFileSync("demo");\n';
  const directory = fixture(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] } }),
    'app.ts': 'export const app = 1;\n',
    'report.js': syncRead,
    'eslint.config.js': syncRead,
    // node-sync-fs-in-async is hidden by default; the test is about which JavaScript is checked.
    'loadwise.config.json': JSON.stringify({ rules: { 'node-sync-fs-in-async': 'error' } }),
  });
  const result = runDefault(['--json'], directory);
  assert.equal(result.status, 1, result.stderr);
  const report = parseReport(result.stdout);
  assert.equal(report.scannedFiles, 2);
  assert.deepEqual(
    report.findings.map((finding) => [finding.file, finding.ruleId]),
    [['report.js', 'node-sync-fs-in-async']],
  );
  assert.match(result.stderr, /does not set "allowJs", so 1 JavaScript file\(s\) \(report\.js\) were checked/);
  // A config named with -p is scanned exactly as it lists its files.
  const explicit = runDefault(['-p', 'tsconfig.json', '--json'], directory);
  assert.equal(parseReport(explicit.stdout).findings.length, 0, explicit.stderr);
  assert.match(explicit.stderr, /skip 1 JavaScript file\(s\) \(report\.js\) in \. because .*"allowJs"/);
  // A jsconfig beside the tsconfig carries the project's own settings, so it checks the JavaScript instead.
  fs.writeFileSync(path.join(directory, 'jsconfig.json'), JSON.stringify({ compilerOptions: { types: [] } }));
  const withJsconfig = runDefault(['--json'], directory);
  fs.unlinkSync(path.join(directory, 'jsconfig.json'));
  assert.equal(parseReport(withJsconfig.stdout).findings.length, 1, withJsconfig.stderr);
  assert.doesNotMatch(withJsconfig.stderr, /allowJs/);
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { types: [], allowJs: true } }),
  );
  assert.doesNotMatch(runDefault(['--json'], directory).stderr, /allowJs/);
});

test("JavaScript left out without allowJs keeps the config's exclude and the ignore patterns", (context) => {
  const syncRead = 'const { readFileSync } = require("node:fs");\nmodule.exports = async () => readFileSync("demo");\n';
  const directory = fixture(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, exclude: ['legacy.js'] }),
    'loadwise.config.json': JSON.stringify({ ignore: ['ignored.js'] }),
    'app.ts': 'export const app = 1;\n',
    'report.js': syncRead,
    // A wildcard keeps one of two same-named files, which is not an exclusion.
    'report.jsx': syncRead,
    'legacy.js': syncRead,
    'ignored.js': syncRead,
  });
  const result = run(['--json'], directory);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(
    parseReport(result.stdout)
      .findings.map((finding) => finding.file)
      .sort(),
    ['report.js', 'report.jsx'],
  );
  assert.match(result.stderr, /so 2 JavaScript file\(s\) \(report\.js, report\.jsx\) were checked/);
});

test('a companion jsconfig checks its inputs and leaves other eligible JavaScript to the fallback', (context) => {
  const syncRead = 'const { readFileSync } = require("node:fs");\nmodule.exports = async () => readFileSync("demo");\n';
  const directory = fixture(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['app.ts'] }),
    'jsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, files: ['report.js'], exclude: ['legacy.js'] }),
    'loadwise.config.json': JSON.stringify({ ignore: ['ignored.js'] }),
    'legacy.js': syncRead,
    'ignored.js': syncRead,
    'app.ts': 'export const app = 1;\n',
    'report.js': syncRead,
    'task.js': syncRead,
  });
  const result = run(['--json'], directory);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(
    parseReport(result.stdout).findings.map((finding) => finding.file),
    ['report.js', 'task.js'],
  );
  assert.match(result.stderr, /1 additional source file\(s\).*\(task\.js\)/);
  assert.doesNotMatch(result.stderr, /allowJs/);
  const explicit = run(['-p', 'jsconfig.json', '--json'], directory);
  assert.equal(explicit.status, 1, explicit.stderr);
  assert.deepEqual(
    parseReport(explicit.stdout).findings.map((finding) => finding.file),
    ['report.js'],
  );
  assert.doesNotMatch(explicit.stderr, /additional source/);
  // The tsconfig may reference the companion, which then is visited before its companion entry.
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { types: [] }, include: ['app.ts'], references: [{ path: './jsconfig.json' }] }),
  );
  const referenced = run(['--json'], directory);
  assert.equal(referenced.status, 1, referenced.stderr);
  assert.deepEqual(
    parseReport(referenced.stdout).findings.map((finding) => finding.file),
    ['report.js', 'task.js'],
  );
  assert.match(referenced.stderr, /1 additional source file\(s\).*\(task\.js\)/);
});

test("a workspace package's companion jsconfig also allows fallback for unlisted JavaScript", (context) => {
  const syncRead = 'const { readFileSync } = require("node:fs");\nmodule.exports = async () => readFileSync("demo");\n';
  // Build nested workspace packages separately from the flat fixture helper.
  const directory = tempDirectory(context, 'loadwise-cli-workspace-');
  fs.writeFileSync(path.join(directory, 'package.json'), JSON.stringify({ private: true, workspaces: ['packages/*'] }));
  const packageDirectory = path.join(directory, 'packages', 'api');
  fs.mkdirSync(packageDirectory, { recursive: true });
  const packageFiles: Record<string, string> = {
    'package.json': JSON.stringify({ name: 'api' }),
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['app.ts'] }),
    'jsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, files: ['report.js'] }),
    'app.ts': 'export const app = 1;\n',
    'report.js': syncRead,
    'task.js': syncRead,
  };
  for (const [name, contents] of Object.entries(packageFiles)) {
    fs.writeFileSync(path.join(packageDirectory, name), contents);
  }
  const result = run(['--json'], directory);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(
    parseReport(result.stdout).findings.map((finding) => finding.file),
    ['packages/api/report.js', 'packages/api/task.js'],
  );
  assert.match(result.stderr, /1 additional source file\(s\).*\(packages\/api\/task\.js\)/);
  assert.doesNotMatch(result.stderr, /allowJs/);
});

test('an empty tsconfig beside only JavaScript is checked, and checkJs counts as allowJs', (context) => {
  const syncRead = 'const { readFileSync } = require("node:fs");\nmodule.exports = async () => readFileSync("demo");\n';
  const directory = fixture(context, { 'tsconfig.json': '{}', 'report.js': syncRead });
  const result = run(['--json'], directory);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(
    parseReport(result.stdout).findings.map((finding) => finding.file),
    ['report.js'],
  );
  // A config named with -p is checked exactly, so its lack of inputs stays an error.
  const explicit = run(['-p', 'tsconfig.json', '--json'], directory);
  assert.equal(explicit.status, 2, explicit.stdout);
  assert.match(explicit.stderr, /No inputs were found/);
  // checkJs turns JavaScript on. The directory scan still checks unlisted sources.
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { types: [], checkJs: true }, files: ['other.ts'] }),
  );
  fs.writeFileSync(path.join(directory, 'other.ts'), 'export const other = 1;\n');
  const withCheckJs = run(['--json'], directory);
  const explicitCheckJs = run(['-p', 'tsconfig.json', '--json'], directory);
  fs.unlinkSync(path.join(directory, 'other.ts'));
  assert.equal(withCheckJs.status, 1, withCheckJs.stderr);
  assert.deepEqual(
    parseReport(withCheckJs.stdout).findings.map((finding) => finding.file),
    ['report.js'],
  );
  assert.match(withCheckJs.stderr, /1 additional source file\(s\).*\(report\.js\)/);
  assert.doesNotMatch(withCheckJs.stderr, /allowJs/);
  assert.equal(explicitCheckJs.status, 0, explicitCheckJs.stderr);
  assert.equal(parseReport(explicitCheckJs.stdout).scannedFiles, 1);
  assert.doesNotMatch(explicitCheckJs.stderr, /additional source/);
});

test('an uninstalled Mongoose loaded with require() is recognised like an import', (context) => {
  const loop =
    'export async function load(ids: string[]) {\n  const out = [];\n  for (const id of ids) out.push(await User.findById(id));\n  return out;\n}\n';
  const sources = {
    imported: "import mongoose from 'mongoose';\nconst User = mongoose.model('User', new mongoose.Schema({}));\n",
    required: "const mongoose = require('mongoose');\nconst User = mongoose.model('User', new mongoose.Schema({}));\n",
    destructured: "const { model, Schema } = require('mongoose');\nconst User = model('User', new Schema({}));\n",
  };
  for (const [form, header] of Object.entries(sources)) {
    const directory = fixture(context, {
      'package.json': JSON.stringify({ dependencies: { mongoose: '^8.0.0' } }),
      'tsconfig.json': JSON.stringify({ compilerOptions: { types: [], strict: true } }),
      'users.ts': header + loop,
    });
    const result = run(['--json'], directory);
    const ruleIds = JSON.parse(result.stdout).findings.map((finding: Finding) => finding.ruleId);
    assert.ok(ruleIds.includes('orm-query-in-loop'), `${form}: ${ruleIds.join(', ')} ${result.stderr}`);
  }
});

test('--concurrency accepts off, auto and a positive whole number', (context) => {
  const directory = fixture(context, { 'app.ts': 'export const app = 1;\n' });
  for (const value of ['off', 'auto', '4']) assert.equal(run(['app.ts', '--concurrency', value], directory).status, 0);
  for (const value of ['0', '-1', '1.5', 'many']) {
    const rejected = run(['app.ts', `--concurrency=${value}`], directory);
    assert.equal(rejected.status, 2, value);
    assert.match(rejected.stderr, /--concurrency must be off, auto or a positive whole number/);
  }
});
