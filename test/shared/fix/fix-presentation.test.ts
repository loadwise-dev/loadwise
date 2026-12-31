import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { isRecord } from '../../../lib/shared/system/is-record.js';
import type { Finding, FixChange } from '../../../lib/shared/types.js';
import type { FixableFinding } from '../../types/findings.js';
import type { TestContext } from 'node:test';
import { exampleFor } from '../../../lib/editor/performance-examples.js';
import { packagePath, packageRoot } from '../../../lib/shared/package-root.js';
import { tempDirectory } from '../temp-project.js';
import { reviewFirstOptInConfig } from '../show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const loadwisePrettier = path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json')));
const ruleId = 'array-repeated-membership';
const comment =
  '// Loadwise array-repeated-membership: A Set answers each membership test in\n// constant time, where includes scanned the whole array.';
// The comment as inserted above a statement indented by two spaces.
const indentedComment = comment.replaceAll(/^/gm, '  ');

// The fixtures' rules are hidden by default; `loadwise fix` sees them only when the config opts in.
function temporaryDirectory(context: TestContext, prefix: string) {
  const directory = tempDirectory(context, prefix);
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  return directory;
}

// Gives the project a `node_modules/prettier` that loads Loadwise's own copy.
function installPrettier(directory: string) {
  const folder = path.join(directory, 'node_modules', 'prettier');
  fs.mkdirSync(folder, { recursive: true });
  fs.writeFileSync(path.join(folder, 'package.json'), '{"name":"prettier","main":"index.js"}');
  fs.writeFileSync(path.join(folder, 'index.js'), `module.exports = require(${JSON.stringify(loadwisePrettier)});`);
}

test('the why-comment goes above the statement once, indented like it, and --no-comments leaves it out', (context) => {
  const directory = temporaryDirectory(context, 'loadwise-comment-placement-');
  const lookup = 'rows.filter((row) => ids.includes(row))';
  const signature = '(rows: number[], ids: number[]) {';
  const source = [
    'export function above' + signature,
    '  const hit = ' + lookup + ';',
    '  return hit;',
    '}',
    'export function reviewed' + signature,
    '  // loadwise-reviewed other-rule -- checked',
    '  /** The hit. */',
    '  const hit = ' + lookup + ';',
    '  return hit;',
    '}',
    'export function inCatch' + signature,
    '  try {',
    '    return rows;',
    '  } catch {',
    '    return ' + lookup + ';',
    '  }',
    '}',
    '',
  ].join('\n');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(path.join(directory, 'site.ts'), source);
  const preview = (...args: string[]) => {
    const run = spawnSync(
      process.execPath,
      [bin, 'fix', '--only', 'perf', '--rule', ruleId, '--all-findings', '--json', ...args],
      { cwd: directory, encoding: 'utf8' },
    );
    const report: { pendingReview: FixableFinding[] } = JSON.parse(run.stdout);
    return report.pendingReview.map((finding) => finding.fix.changes.map((change) => change.after).join('\n'));
  };

  const [above, reviewed, inCatch] = preview();
  const inserted = indentedComment + '\n  const idsSet = new Set(ids);';
  assert.ok(above.includes(inserted), above);
  assert.equal(above.split(indentedComment).length, 2);
  // A review directive and a JSDoc stay attached to their statement.
  assert.ok(reviewed.startsWith(indentedComment), reviewed);
  assert.ok(!reviewed.slice(indentedComment.length).includes('Loadwise'), reviewed);
  assert.doesNotMatch(comment, /^\/\/\s+loadwise-reviewed\b/);
  assert.doesNotMatch(inCatch, /Loadwise/);
  for (const change of preview('--no-comments')) assert.doesNotMatch(change, /Loadwise/);
});

// Identifiers in TypeScript code, read with the scanner so strings and comments are left out.
function identifiersOf(code: string) {
  const scanner = ts.createScanner(ts.ScriptTarget.Latest, true, ts.LanguageVariant.Standard, code);
  const names = new Set<string>();
  for (let token = scanner.scan(); token !== ts.SyntaxKind.EndOfFileToken; token = scanner.scan()) {
    if (token === ts.SyntaxKind.Identifier) names.add(scanner.getTokenText());
  }
  return names;
}

test('the why-comment names no identifier of the rule example that the fixed file lacks', () => {
  const scan = spawnSync(process.execPath, [bin, 'perf', 'examples/slow.ts', '--json', '--include-contextual'], {
    cwd: packageRoot,
    encoding: 'utf8',
  });
  const membership = JSON.parse(scan.stdout).findings.find((finding: Finding) => finding.ruleId === ruleId);
  const original = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
  const fixedNames = identifiersOf(
    [original, ...membership.fix.changes.map((change: FixChange) => change.after)].join('\n'),
  );
  const ruleExample = exampleFor(ruleId, 'typescript', '');
  assert.ok(ruleExample);
  const { code } = ruleExample;
  const exampleOnly = [...identifiersOf(code)].filter((name) => !fixedNames.has(name));
  assert.ok(exampleOnly.includes('allowedIds'), 'the example names a variable the file does not have');
  const fixComment = membership.fix.changes
    .flatMap((change: FixChange) => change.after.split('\n').filter((line) => line.trim().startsWith('//')))
    .map((line: string) => line.trim())
    .join('\n');
  assert.equal(fixComment, comment);
  const words = new Set(fixComment.match(/[A-Za-z_$][\w$]*/g));
  assert.deepEqual(
    exampleOnly.filter((name) => words.has(name)),
    [],
  );
});

test('--no-comments and --no-format are refused without a fix run', (context) => {
  const directory = temporaryDirectory(context, 'loadwise-presentation-flags-');
  const run = (...args: string[]) => spawnSync(process.execPath, [bin, ...args], { cwd: directory, encoding: 'utf8' });
  for (const args of [
    ['perf', '--no-comments'],
    ['sec', '--no-format'],
    ['maint', '.', '--no-comments'],
  ]) {
    const result = run(...args);
    assert.equal(result.status, 2, args.join(' ') + result.stdout);
    assert.match(result.stderr, /--no-comments and --no-format are only valid with --fix/);
  }
  const handoff = run('fix', '--handoff', '--no-format');
  assert.equal(handoff.status, 2, handoff.stdout);
  assert.match(handoff.stderr, /--handoff cannot be combined with .*--no-format/);
});

function fixtureBiomeBinary(): string {
  const report = process.platform === 'linux' ? process.report.getReport() : undefined;
  const musl = isRecord(report) && isRecord(report.header) && !report.header.glibcVersionRuntime;
  const platform = [process.platform, process.arch, ...(musl ? ['musl'] : [])].join('-');
  return path.join('@biomejs', 'cli-' + platform, process.platform === 'win32' ? 'biome.exe' : 'biome');
}
function installBiomeFixture(biomeFolder: string, context: TestContext) {
  const shim = path.join(biomeFolder, 'node_modules', '@biomejs', 'biome', 'bin');
  fs.mkdirSync(shim, { recursive: true });
  fs.writeFileSync(path.join(shim, 'biome'), '');
  const executable = path.join(biomeFolder, 'node_modules', fixtureBiomeBinary());
  fs.mkdirSync(path.dirname(executable), { recursive: true });
  try {
    fs.linkSync(process.execPath, executable);
  } catch {
    fs.copyFileSync(process.execPath, executable);
  }
  const fixture = path.join(shim, 'formatter.cjs');
  const previous = process.env.NODE_OPTIONS;
  process.env.NODE_OPTIONS = [previous, `--require="${fixture.replaceAll('\\', '/')}"`].filter(Boolean).join(' ');
  context.after(() => {
    if (previous === undefined) delete process.env.NODE_OPTIONS;
    else process.env.NODE_OPTIONS = previous;
  });
  fs.writeFileSync(path.join(biomeFolder, 'biome.json'), '{"formatter":{"enabled":true}}');
  fs.writeFileSync(
    fixture,
    [
      `if (require("node:path").resolve(process.argv0) !== ${JSON.stringify(executable)}) return;`,
      'try {',
      'const fs = require("node:fs");',
      'const args = process.argv.slice(1);',
      'fs.appendFileSync(require("node:path").join(__dirname, "calls.log"), args.includes("--reporter=json") ? "probe\\n" : "format\\n");',
      'if (args.includes("--reporter=json")) {',
      '  if (args.at(-1) === "slow.ts") {',
      '    fs.writeFileSync("probe.pid", String(process.pid));',
      '    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 10000);',
      '    fs.writeFileSync("probe-finished", "yes");',
      '  }',
      '  const skipped = args.at(-1).includes("ignored");',
      '  fs.writeFileSync(1, JSON.stringify({ command: "format", summary: { changed: Number(!skipped), unchanged: 0, skipped: Number(skipped) }, diagnostics: [] }));',
      '} else {',
      '  const input = fs.readFileSync(0, "utf8");',
      '  if (args.some(arg => arg.includes("invalid.ts"))) { fs.writeFileSync(1, "export const changed = ;\\n"); return; }',
      '  fs.writeFileSync(1, input.replace("untouched=1", "untouched = 1").replace("changed=2", "changed = 2").replace("upper=2;", "upper =\\n  2;"));',
      '}',
      '} finally { process.exit(0); }',
    ].join('\n'),
  );
  return path.join(shim, 'calls.log');
}

test('--no-format suppresses an explicitly allowed Biome in unified and per-checker fixes', (context) => {
  const root = temporaryDirectory(context, 'loadwise-biome-disabled-');
  const calls = installBiomeFixture(root, context);
  const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{"files":["slow.ts"]}');
  const file = path.join(root, 'slow.ts');
  for (const command of [
    ['fix', '--yes', 'performance'],
    ['perf', '--fix', '--yes'],
  ]) {
    fs.writeFileSync(file, example);
    const result = spawnSync(process.execPath, [bin, ...command, '--no-format'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_ALLOW_BIOME: '1' },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.notEqual(fs.readFileSync(file, 'utf8'), example);
    assert.equal(fs.existsSync(calls), false);
  }
});

test('loadwise fix comments and formats each applied fix by default; --no-comments and --no-format leave both out', (context) => {
  const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
  const directory = temporaryDirectory(context, 'loadwise-presentation-');
  const write = () => {
    fs.writeFileSync(path.join(directory, 'package.json'), '{}');
    fs.writeFileSync(path.join(directory, 'tsconfig.json'), '{"files":["slow.ts"]}');
    fs.writeFileSync(path.join(directory, 'slow.ts'), example);
  };
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, ...args], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
    });
  write();
  installPrettier(directory);
  const fixed = run('fix', '--yes', 'performance', '--json');
  assert.equal(fixed.status, 0, fixed.stderr);
  const source = fs.readFileSync(path.join(directory, 'slow.ts'), 'utf8');
  assert.ok(source.includes(indentedComment + '\n'));
  const membership = JSON.parse(fixed.stdout).applied.find((finding: Finding) => finding.ruleId === ruleId);
  const [change] = membership.fix.changes;
  assert.ok(change.after.startsWith(indentedComment + '\n'));
  assert.ok(source.includes(change.after), 'the reported hunk is the formatted text');
  assert.match(change.after, /orders\.filter\(\(order\) =>/, 'Prettier formatted the changed lines');
  assert.ok(source.includes(example.split('\n').at(-2) ?? ''), 'an untouched line is unchanged');
  const rescan = run('perf', '--json');
  assert.ok(!JSON.parse(rescan.stdout).findings.some((finding: Finding) => finding.ruleId === ruleId));
  write();
  const plain = run('fix', '--yes', 'performance', '--no-comments', '--no-format');
  assert.equal(plain.status, 0, plain.stderr);
  assert.match(
    plain.stdout,
    /^  slow\.ts:\d+  perf\/array-repeated-membership  #\w+\n {4}Why: A Set answers each membership test in constant time, where includes scanned the whole\s+array\.\n/m,
    'each applied fix says why it changed the code',
  );
  const plainSource = fs.readFileSync(path.join(directory, 'slow.ts'), 'utf8');
  assert.doesNotMatch(plainSource, /Loadwise/);
  assert.match(plainSource, /orders\.filter\(order =>/);
});

test('loadwise fix says why once for fixes of the same rule and keeps each fix note under its site', (context) => {
  const example = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
  const directory = temporaryDirectory(context, 'loadwise-grouped-');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), '{"files":["slow.ts"]}');
  fs.writeFileSync(
    path.join(directory, 'slow.ts'),
    example +
      '\nexport function blockedOrders(orders: Order[], request: { body: { blocked: number[] } }) {\n' +
      '  const blocked = request.body.blocked;\n' +
      '  return orders.filter(order => blocked.includes(order.customerId));\n}\n',
  );
  const result = spawnSync(process.execPath, [bin, 'fix', '--yes', 'performance', '--no-format'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(
    result.stdout,
    /^  perf\/array-repeated-membership  \(2 fixes\)\n {4}Why: A Set answers each membership test [^]*?\n {4}slow\.ts:6  #\w+\n {6}Note: .*`allowed`[^]*\n {4}slow\.ts:14  #\w+\n {6}Note: .*`blocked`/m,
  );
  assert.equal(result.stdout.match(/Why: A Set answers each membership test/g)?.length, 1);
});
