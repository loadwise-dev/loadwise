import { previewDiff } from '../../../lib/shared/fix/fix-terminal.js';
import assert from 'node:assert/strict';
import childProcess, { spawnSync } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { applyChangesToText } from '../../../lib/editor/apply-fix.js';
import { applyEdits, hunksFor, lineStartsOf, normalize } from '../../../lib/shared/fix/fix-hunks.js';
import { isRecord } from '../../../lib/shared/system/is-record.js';
import { introducedSyntaxError } from '../../../lib/shared/fix/fix-safety.js';
import { formatBiome, projectBiome } from '../../../lib/shared/fix/fix-presentation-biome.js';
import { formatRanges } from '../../../lib/shared/fix/fix-presentation-prettier.js';
import { labelledLines } from '../../../lib/shared/fix/fix-terminal.js';
import {
  createWriteTracker,
  dropConflictingComments,
  formatUpdates,
  missingPrettierNote,
  rememberCommentRow,
  whyComment,
  withoutWhyComment,
} from '../../../lib/shared/fix/fix-presentation.js';
import { withWhyComment } from '../../../lib/shared/fix/site-fix-syntax.js';
import type { Finding, FixChange, LoadedFile, TextEdit } from '../../../lib/shared/types.js';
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
const hunkJoinDistance = 3;

function entryFor(text: string, filename = 'site.ts') {
  return {
    filename,
    absolute: path.resolve(filename),
    text,
    lineStarts: lineStartsOf(text),
    sourceFile: ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS),
    scriptKind: ts.ScriptKind.TS,
  };
}

// Replaces the first `find` after `after` with `replace`.
function replaceEdit(text: string, find: string, replace: string, after = '') {
  const start = text.indexOf(find, after ? text.indexOf(after) : 0);
  return { start, end: start + find.length, text: replace };
}

// The text after the fix, with or without its why-comment, for an edit at the finding.
function commented(text: string, edit: TextEdit, findingText = text.slice(edit.start, edit.end)) {
  const entry = entryFor(text);
  const result = withWhyComment({ ruleId, entry, edits: [edit], findingOffset: text.indexOf(findingText) });
  assert.ok(result.edits);
  return { ...result, text: applyEdits(text, result.edits) };
}

// Builds a fix the way the site-fix modules do.
function buildFix(entry: LoadedFile, edits: TextEdit[], findingOffset: number) {
  const result = withWhyComment({ ruleId, entry, edits, findingOffset });
  assert.ok(result.edits);
  const changes = hunksFor(entry, result.edits, hunkJoinDistance).map((hunk) => ({
    ...hunk,
    before: normalize(hunk.before),
    after: normalize(hunk.after),
  }));
  const fix = { changes };
  if (result.comment) {
    assert.ok(result.row !== undefined);
    rememberCommentRow(fix, entry.filename, result.row);
  }
  return fix;
}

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

// Runs `action` and returns what it printed to stderr.
function capturingErrors<Result>(action: () => Result) {
  const savedError = console.error;
  const errors: string[] = [];
  console.error = (message: string) => errors.push(message);
  try {
    return { result: action(), errors };
  } finally {
    console.error = savedError;
  }
}

test('the why-comment is the rule description, cut to its first sentence', () => {
  assert.equal(whyComment(ruleId), comment);
  assert.equal(whyComment('not-a-rule'), undefined);
});

test('the why-comment starts after the byte order mark in both raw edits and rendered hunks', () => {
  const text = '\uFEFFconst hit = ids.includes(1);';
  const edit = replaceEdit(text, 'ids.includes(1)', 'new Set(ids).has(1)');
  const expected = '\uFEFF' + comment + '\nconst hit = new Set(ids).has(1);';
  assert.equal(commented(text, edit).text, expected);
  assert.equal(buildFix(entryFor(text), [edit], edit.start).changes[0].after, expected);
});

test('the why-comment wraps at 80 columns, and removing it keeps a project comment matching one of its lines', () => {
  for (const line of comment.split('\n')) assert.ok(line.length <= 80, line);
  const before = '  // constant time, where includes scanned the whole array.\n  const hit = ids.includes(1);';
  const after =
    indentedComment +
    '\n  // constant time, where includes scanned the whole array.\n  const hit = new Set(ids).has(1);';
  const fix = { changes: [{ file: 'site.ts', line: 1, before, after }] };
  assert.equal(
    withoutWhyComment(fix, ruleId).changes[0].after,
    '  // constant time, where includes scanned the whole array.\n  const hit = new Set(ids).has(1);',
  );
});

test('a long note wraps under its label', () => {
  const note = 'word '.repeat(40).trim();
  const lines = labelledLines('Note', note);
  assert.ok(lines.length > 1);
  assert.ok(lines.every((line) => line.length <= 100));
  assert.ok(lines[0].startsWith('  Note: word'));
  assert.ok(lines.slice(1).every((line) => line.startsWith(' '.repeat('  Note: '.length) + 'word')));
  assert.deepEqual(lines.join(' ').split(/\s+/).filter(Boolean), ['Note:', ...note.split(' ')]);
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

test('the why-comment goes on its own line above the statement holding the fixed site', () => {
  const text = ['function find(ids: number[]) {', '  const hit = ids.includes(1);', '  return hit;', '}', ''].join(
    '\n',
  );
  const result = commented(text, replaceEdit(text, 'ids.includes(1)', 'new Set(ids).has(1)'));
  assert.equal(
    result.text,
    [
      'function find(ids: number[]) {',
      indentedComment,
      '  const hit = new Set(ids).has(1);',
      '  return hit;',
      '}',
      '',
    ].join('\n'),
  );
});

test('a decorated member takes the why-comment above its decorators', () => {
  const text = ['class Controller {', '  @Get()', '  find(id: string) {}', '}', ''].join('\n');
  const result = commented(text, replaceEdit(text, 'id: string', '{ id }: { id: string }'));
  assert.equal(
    result.text,
    ['class Controller {', indentedComment, '  @Get()', '  find({ id }: { id: string }) {}', '}', ''].join('\n'),
  );
});

test('no why-comment inside a template, after code on the same line, or in a catch block', () => {
  const template = ['const html = `${[1].map((value) => {', '  return value;', '})}`;', ''].join('\n');
  const inTemplate = commented(template, replaceEdit(template, 'value;', 'value + 1;'));
  assert.equal(inTemplate.comment, undefined);
  assert.doesNotMatch(inTemplate.text, /Loadwise/);
  const sameLine = 'if (ready) { run(ids.includes(1)); }\n';
  assert.equal(commented(sameLine, replaceEdit(sameLine, 'ids.includes(1)', 'set.has(1)')).comment, undefined);
  const inCatch = 'try {\n  load();\n} catch {\n  report(ids.includes(1));\n}\n';
  assert.equal(commented(inCatch, replaceEdit(inCatch, 'ids.includes(1)', 'set.has(1)')).comment, undefined);
});

test('the why-comment is added once, and a review directive or JSDoc above the statement stays attached', () => {
  const already = ['function find(ids: number[]) {', indentedComment, '  const hit = ids.includes(1);', '}', ''].join(
    '\n',
  );
  const repeated = commented(already, replaceEdit(already, 'ids.includes(1)', 'set.has(1)'));
  assert.equal(repeated.comment, undefined);
  assert.equal(repeated.text.split(indentedComment).length, 2);
  const reviewed = [
    'function find(ids: number[]) {',
    '  // loadwise-reviewed other-rule -- checked',
    '  /** The hit. */',
    '  const hit = ids.includes(1);',
    '}',
    '',
  ].join('\n');
  assert.equal(
    commented(reviewed, replaceEdit(reviewed, 'ids.includes(1)', 'set.has(1)')).text,
    [
      'function find(ids: number[]) {',
      indentedComment,
      '  // loadwise-reviewed other-rule -- checked',
      '  /** The hit. */',
      '  const hit = set.has(1);',
      '}',
      '',
    ].join('\n'),
  );
  // The comment is not a review directive, so a rescan still reports the site.
  assert.doesNotMatch(comment, /^\/\/\s+loadwise-reviewed\b/);
});

test('code inserted at the statement, such as a helper, takes the why-comment above it', () => {
  const text = ['const hit = ids.includes(1);', ''].join('\n');
  const helper = 'const set = new Set(ids);\n';
  const result = withWhyComment({
    ruleId,
    entry: entryFor(text),
    edits: [{ start: 0, end: 0, text: helper }, replaceEdit(text, 'ids.includes(1)', 'set.has(1)')],
    findingOffset: text.indexOf('ids'),
  });
  assert.ok(result.edits);
  assert.equal(applyEdits(text, result.edits), comment + '\n' + helper + 'const hit = set.has(1);\n');
});

test('two fixes anchored on one statement share a single why-comment and apply together', () => {
  const text = [
    'function find(ids: number[]) {',
    '  const hit =',
    '    ids.includes(1) ||',
    '    ids.includes(2);',
    '}',
    '',
  ].join('\n');
  const entry = entryFor(text);
  const findings = [1, 2].map((value): FixableFinding => {
    const edit = replaceEdit(text, `ids.includes(${value})`, `set.has(${value})`);
    return { ruleId, message: ruleId, fix: buildFix(entry, [edit], edit.start) };
  });
  assert.ok(findings.every((finding) => finding.fix.changes.some((change) => change.after.includes(indentedComment))));
  dropConflictingComments(findings);
  // Both keep the same comment-only change, so applying them together writes the comment once.
  const commentChanges = findings.map((finding) =>
    JSON.stringify(finding.fix.changes.filter((change) => change.after.includes(indentedComment))),
  );
  assert.equal(commentChanges[0], commentChanges[1]);
  // `loadwise fix` writes a change shared by several fixes once.
  const shared = new Map(
    findings.flatMap((finding) => finding.fix.changes).map((change) => [JSON.stringify(change), change]),
  );
  const applied = applyChangesToText(text, [...shared.values()], { exactLocation: true });
  assert.equal(
    applied.text,
    [
      'function find(ids: number[]) {',
      indentedComment,
      '  const hit =',
      '    set.has(1) ||',
      '    set.has(2);',
      '}',
      '',
    ].join('\n'),
  );
});

test('--no-comments gives exactly the hunks built without the comment', () => {
  const text = [
    'function find(ids: number[]) {',
    '  const hit = check(',
    '    a,',
    '    ids.includes(1),',
    '  );',
    '}',
    '',
  ].join('\n');
  const entry = entryFor(text);
  const edit = replaceEdit(text, 'ids.includes(1)', 'set.has(1)');
  const withComment = buildFix(entry, [edit], edit.start);
  assert.equal(withComment.changes.length, 2, 'the comment row is outside the code hunk');
  const plain = hunksFor(entry, [edit], hunkJoinDistance).map((hunk) => ({ ...hunk, after: normalize(hunk.after) }));
  assert.deepEqual(withoutWhyComment(withComment, ruleId).changes, plain);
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

const unformatted = [
  'const   untouched = {a:1};',
  'function run() {',
  '  const value = 1;',
  '  const   alsoUntouched=2;',
  '}',
  '',
].join('\n');
const applied = unformatted.replace(
  'const value = 1;',
  '// Loadwise note\n  const value = someLongFunctionName(argumentNumberOne, argumentNumberTwo, argumentNumberThree, four);',
);

function formatApplied(context: TestContext, prettier: boolean) {
  const directory = temporaryDirectory(context, 'loadwise-format-');
  if (prettier) installPrettier(directory);
  const file = path.join(directory, 'run.ts');
  return {
    file,
    formatted: formatUpdates(path.dirname(file), [
      { file, before: unformatted, after: applied, hunks: [{ key: 'value', row: 2, removed: 1, added: 2 }] },
    ]),
  };
}

test('Prettier formats only the changed lines and the reported hunk shows the formatted text', (context) => {
  const { result, errors } = capturingErrors(() => formatApplied(context, true));
  const text = result.formatted.texts.get(result.file);
  assert.deepEqual(errors, []);
  assert.ok(text);
  const lines = text.split('\n');
  assert.equal(lines[0], 'const   untouched = {a:1};');
  assert.ok(lines.includes('  const   alsoUntouched=2;'));
  assert.match(text, /const value = someLongFunctionName\(\n {4}argumentNumberOne,\n/);
  const hunk = result.formatted.hunks.get('value');
  assert.ok(hunk);
  assert.equal(hunk.line, 3);
  assert.equal(hunk.before, '  const value = 1;');
  assert.equal(
    text
      .split('\n')
      .slice(2, 2 + hunk.after.split('\n').length)
      .join('\n'),
    hunk.after,
  );
});

test('without Prettier in the project the applied text stays as written, with one note', (context) => {
  const { result, errors } = capturingErrors(() => formatApplied(context, false));
  assert.equal(result.formatted.texts.size, 0);
  assert.deepEqual(errors, [missingPrettierNote]);
});

test('Biome selection follows the physical project boundary through linked ancestors', (context) => {
  const outer = temporaryDirectory(context, 'loadwise-biome-alias-');
  const root = path.join(outer, 'physical', 'project');
  const binary = path.join(root, 'node_modules', '@biomejs', 'biome', 'bin', 'biome');
  fs.mkdirSync(path.dirname(binary), { recursive: true });
  fs.writeFileSync(binary, '');
  fs.writeFileSync(path.join(root, 'biome.json'), '{}');
  fs.mkdirSync(path.join(root, 'src'));
  const alias = path.join(outer, 'alias');
  fs.symlinkSync(path.dirname(root), alias, 'junction');
  const linkedRoot = path.join(alias, 'project');
  assert.deepEqual(projectBiome(path.join(root, 'src'), linkedRoot), { cwd: root, root, binary });
  assert.deepEqual(projectBiome(path.join(linkedRoot, 'src'), root), { cwd: root, root, binary });
  const outside = path.join(outer, 'unrelated');
  fs.mkdirSync(outside);
  fs.symlinkSync(outside, path.join(root, 'outside'), 'junction');
  assert.equal(projectBiome(path.join(root, 'outside'), root), undefined);
});

test('formatter preference follows the closest installation independently of config depth', (context) => {
  const root = temporaryDirectory(context, 'loadwise-formatter-selection-');
  const app = path.join(root, 'packages', 'app');
  const source = path.join(app, 'src');
  fs.mkdirSync(source, { recursive: true });
  const installBiome = (directory: string) => {
    const binary = path.join(directory, 'node_modules', '@biomejs', 'biome', 'bin', 'biome');
    fs.mkdirSync(path.dirname(binary), { recursive: true });
    fs.writeFileSync(binary, '');
    return binary;
  };
  const rootBinary = installBiome(root);
  fs.writeFileSync(path.join(source, 'biome.jsonc'), '{}');
  assert.deepEqual(projectBiome(source, root), { cwd: source, binary: rootBinary, root });
  assert.equal(projectBiome(source, app), undefined);
  installPrettier(root);
  assert.equal(projectBiome(source, root), undefined);
  fs.unlinkSync(path.join(source, 'biome.jsonc'));
  fs.writeFileSync(path.join(root, 'biome.json'), '{}');
  const appBinary = installBiome(app);
  assert.deepEqual(projectBiome(source, root), { cwd: root, binary: appBinary, root });
  assert.equal(projectBiome(source, app), undefined);
  installPrettier(app);
  assert.equal(projectBiome(source, root), undefined);
});

function setBiomePermission(context: TestContext, enabled: boolean) {
  const previous = process.env.LOADWISE_ALLOW_BIOME;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_ALLOW_BIOME;
    else process.env.LOADWISE_ALLOW_BIOME = previous;
  });
  if (enabled) process.env.LOADWISE_ALLOW_BIOME = '1';
  else delete process.env.LOADWISE_ALLOW_BIOME;
}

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

test('Biome only probes native executables whose resolved location is within the formatting root', (context) => {
  const parent = temporaryDirectory(context, 'loadwise-biome-resolved-root-');
  const calls = installBiomeFixture(parent, context);
  const root = path.join(parent, 'workspace');
  const launcher = path.join(root, 'node_modules', '@biomejs', 'biome', 'bin', 'biome');
  fs.mkdirSync(path.dirname(launcher), { recursive: true });
  fs.writeFileSync(launcher, '');
  fs.writeFileSync(path.join(root, 'biome.json'), '{}');
  const file = path.join(root, 'eligible.ts');
  const text = 'const changed=2;\n';
  fs.writeFileSync(file, text);
  const selection = projectBiome(root, root);
  assert.ok(selection);
  const input = { file, text, ranges: [{ start: 0, end: 1 }] };
  const assertSkipped = () => {
    assert.deepEqual(formatBiome(selection, input, Infinity), { file, steps: [text] });
    assert.equal(fs.existsSync(calls), false);
  };
  // Node can resolve an optional platform package from an ancestor of the formatting root.
  assertSkipped();
  // A project-local package directory can also link to that same external installation.
  const platformDirectory = path.dirname(fixtureBiomeBinary());
  fs.symlinkSync(
    path.join(parent, 'node_modules', platformDirectory),
    path.join(root, 'node_modules', platformDirectory),
    'junction',
  );
  assertSkipped();
});

test('a spent Biome budget leaves the Prettier worker available to its files', (context) => {
  setBiomePermission(context, true);
  const root = temporaryDirectory(context, 'loadwise-formatter-budgets-');
  const biomeFolder = path.join(root, 'biome-project');
  const prettierFolder = path.join(root, 'prettier-project');
  const calls = installBiomeFixture(biomeFolder, context);
  installPrettier(prettierFolder);
  const inputs = [biomeFolder, prettierFolder].map((folder) => {
    const file = path.join(folder, 'eligible.ts');
    const text = 'const changed=2;\n';
    fs.writeFileSync(file, text);
    return { file, text, ranges: [{ start: 0, end: 1 }] };
  });
  let clockReads = 0;
  context.mock.method(performance, 'now', () => (clockReads++ === 0 ? 0 : 121_000));
  const results = formatRanges(packagePath('dist/lib/shared/fix/fix-presentation.js'), root, inputs);
  assert.equal(fs.existsSync(calls), false);
  assert.deepEqual(results?.get(inputs[0].file)?.steps, [inputs[0].text]);
  assert.deepEqual(results?.get(inputs[1].file)?.steps, ['const changed = 2;\n']);
});

test('a custom Biome executable leaves the fix unchanged without probing the packaged binary', (context) => {
  const root = temporaryDirectory(context, 'loadwise-biome-override-');
  const calls = installBiomeFixture(root, context);
  const file = path.join(root, 'override.ts');
  const text = 'const answer=42;\n';
  fs.writeFileSync(file, text);
  const previous = process.env.BIOME_BINARY;
  process.env.BIOME_BINARY = process.execPath;
  try {
    const input = { file, text, ranges: [{ start: 0, end: 1 }] };
    const project = projectBiome(root, root);
    assert.ok(project);
    assert.deepEqual(formatBiome(project, input, Infinity), { file, steps: [text] });
    assert.equal(fs.existsSync(calls), false);
  } finally {
    if (previous === undefined) delete process.env.BIOME_BINARY;
    else process.env.BIOME_BINARY = previous;
  }
});

test('the Biome deadline skips unstarted work and reaps a running probe before returning', (context) => {
  const root = temporaryDirectory(context, 'loadwise-biome-deadline-');
  const calls = installBiomeFixture(root, context);
  const project = projectBiome(root, root);
  assert.ok(project);
  const file = path.join(root, 'slow.ts');
  const text = 'const answer = 42;\n';
  fs.writeFileSync(file, text);
  const input = { file, text, ranges: [{ start: 0, end: 1 }] };
  const unchanged = { file, steps: [text] };
  assert.deepEqual(formatBiome(project, input, performance.now()), unchanged);
  assert.equal(fs.existsSync(calls), false);
  // The fixture binary is a fresh copy or link of node. Its first start (including an antivirus scan of the new
  // file) can outlast the deadline under parallel load and kill the probe before it records its pid, so start it
  // once, without the fixture preload, before timing it. The deadline stays below the 5 s per-file probe cap, so
  // the deadline, not that cap, reaps the probe.
  const warmEnvironment = { ...process.env };
  delete warmEnvironment.NODE_OPTIONS;
  const executable = path.join(root, 'node_modules', fixtureBiomeBinary());
  assert.equal(spawnSync(executable, ['-e', ''], { env: warmEnvironment, windowsHide: true }).status, 0);
  assert.deepEqual(formatBiome(project, input, performance.now() + 4000), unchanged);
  const pid = Number(fs.readFileSync(path.join(root, 'probe.pid'), 'utf8'));
  assert.throws(() => process.kill(pid, 0), { code: 'ESRCH' });
  assert.equal(fs.existsSync(path.join(root, 'probe-finished')), false);
  assert.equal(fs.readFileSync(calls, 'utf8'), 'probe\n');
});

test('Biome gets no probe before opt-in and keeps the inherited Prettier default', (context) => {
  setBiomePermission(context, false);
  const root = temporaryDirectory(context, 'loadwise-biome-permission-');
  const app = path.join(root, 'app');
  const calls = installBiomeFixture(app, context);
  const before = 'const upper = 1;\n';
  const after = 'const upper=2;\n';
  const format = (filename: string) => {
    const file = path.join(app, filename);
    fs.writeFileSync(file, before);
    return formatUpdates(root, [
      { file, before, after, hunks: [{ key: 'upper', row: 0, removed: 1, added: 1 }] },
    ]).texts.get(file);
  };
  capturingErrors(() => format('ignored.ts'));
  assert.equal(fs.existsSync(calls), false);
  installPrettier(root);
  assert.equal(format('eligible.ts'), 'const upper = 2;\n');
  assert.equal(fs.existsSync(calls), false);
  process.env.LOADWISE_ALLOW_BIOME = '1';
  assert.equal(format('ignored.ts'), undefined);
  assert.equal(fs.readFileSync(calls, 'utf8'), 'probe\n');
  assert.equal(format('eligible.ts'), 'const upper =\n  2;\n');
  assert.equal(fs.readFileSync(calls, 'utf8'), 'probe\nprobe\nformat\n');
});

test('Biome formatting respects package config, ignored files, unrelated rows and syntax', (context) => {
  setBiomePermission(context, true);
  const root = temporaryDirectory(context, 'loadwise-formatters-');
  const biomeFolder = path.join(root, 'biome package');
  const prettierFolder = path.join(root, 'prettier');
  installBiomeFixture(biomeFolder, context);
  fs.mkdirSync(prettierFolder);
  installPrettier(prettierFolder);
  const changed = 'export const changed = 1;\n';
  const updates = ['eligible.ts', 'ignored.ts', 'unsafe.ts', 'invalid.ts'].map((name) => {
    const file = path.join(biomeFolder, name);
    const prefix = name === 'unsafe.ts' ? 'const untouched=1;\n' : '';
    const before = prefix + changed;
    const after = prefix + 'export const changed=2;\n';
    fs.writeFileSync(file, before);
    return { file, before, after, hunks: [{ key: name, row: Number(Boolean(prefix)), removed: 1, added: 1 }] };
  });
  const prettierFile = path.join(prettierFolder, 'with-prettier.ts');
  const result = formatUpdates(root, [
    ...updates,
    {
      file: prettierFile,
      before: changed,
      after: 'export const changed=2;\n',
      hunks: [{ key: 'prettier', row: 0, removed: 1, added: 1 }],
    },
  ]);
  assert.equal(result.texts.get(updates[0].file), 'export const changed = 2;\n');
  assert.equal(result.texts.has(updates[1].file), false);
  assert.equal(result.texts.has(updates[2].file), false);
  assert.equal(result.texts.has(updates[3].file), false);
  assert.equal(result.texts.get(prettierFile), 'export const changed = 2;\n');
  assert.equal(result.hunks.get('eligible.ts')?.after, 'export const changed = 2;');
  assert.equal(fs.readFileSync(updates[0].file, 'utf8'), changed);
  const invalid = updates[3];
  fs.writeFileSync(invalid.file, invalid.after);
  const recorded = { file: invalid.file, line: 1, before: invalid.before.trimEnd(), after: invalid.after.trimEnd() };
  const tracker = createWriteTracker();
  tracker.recordWrites([{ ...recorded, owner: recorded }]);
  tracker.format(root);
  assert.equal(fs.readFileSync(invalid.file, 'utf8'), invalid.after);
});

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

test('whole-file Biome formatting preserves each fix owner when only the upper change gains a row', (context) => {
  setBiomePermission(context, true);
  const root = temporaryDirectory(context, 'loadwise-biome-owners-');
  installBiomeFixture(root, context);
  const file = path.join(root, 'owners.ts');
  const upper = { file, line: 1, before: 'const upper = 1;', after: 'const upper=2;' };
  const lower = { file, line: 3, before: 'const lower = 1;', after: 'const lower = 2;' };
  const between = 'const middle = 3;';
  const before = [upper.before, between, lower.before, ''].join('\n');
  const after = [upper.after, between, lower.after, ''].join('\n');
  const formattedUpper = 'const upper =\n  2;';
  fs.writeFileSync(file, before);
  const hunks = [upper, lower].map((change) => ({ key: change.before, row: change.line - 1, added: 1, removed: 1 }));
  const result = formatUpdates(root, [{ file, before, after, hunks }]);
  assert.equal(result.hunks.get(upper.before)?.after, formattedUpper);
  assert.equal(result.hunks.get(lower.before)?.after, lower.after);
  assert.equal(result.hunks.get(lower.before)?.line, lower.line);
  fs.writeFileSync(file, after);
  const tracker = createWriteTracker();
  tracker.recordWrites([upper, lower].map((owner) => ({ ...owner, owner })));
  tracker.format(root);
  assert.equal(fs.readFileSync(file, 'utf8'), [formattedUpper, between, lower.after, ''].join('\n'));
  assert.equal(upper.after, formattedUpper);
  assert.equal(lower.after, 'const lower = 2;');
});

test('Biome keeps fix-only text when a formatter hunk crosses adjacent owners', (context) => {
  setBiomePermission(context, true);
  const root = temporaryDirectory(context, 'loadwise-biome-adjacent-');
  installBiomeFixture(root, context);
  const file = path.join(root, 'adjacent.ts');
  const before = 'const upper = 1;\nconst changed = 1;\n';
  const after = 'const upper=2;\nconst changed=2;\n';
  fs.writeFileSync(file, before);
  const hunks = ['upper', 'lower'].map((key, row) => ({ key, row, added: 1, removed: 1 }));
  const result = formatUpdates(root, [{ file, before, after, hunks }]);
  assert.equal(result.texts.has(file), false);
  assert.equal(result.hunks.size, 0);
});

test('a later fix from the same scan moves past the rows an earlier write added', () => {
  const tracker = createWriteTracker();
  const file = path.resolve('tracked.ts');
  const written: FixChange = { file, line: 2, before: 'a', after: 'comment\na' };
  tracker.recordWrites([{ ...written, owner: written }]);
  const fix = { changes: [{ file: 'tracked.ts', line: 5, before: 'b', after: 'c' }] };
  assert.equal(tracker.rebase(fix, (name) => path.resolve(name)).changes[0].line, 6);
  assert.equal(tracker.rebase({ changes: [{ ...fix.changes[0], line: 1 }] }, path.resolve).changes[0].line, 1);
});

test('tracked formatting refuses new syntax errors, changed links and edits during rename retries', (context) => {
  const root = temporaryDirectory(context, 'loadwise-tracked-target-');
  const outside = temporaryDirectory(context, 'loadwise-tracked-other-');
  const text = 'const value=2;';
  const formatted = 'const value = 2;';
  const tracked = (directory: string, name: string) => {
    const file = path.join(directory, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, text);
    return { file, line: 1, before: 'const value=1;', after: text };
  };
  const invalid = tracked(root, 'invalid.ts');
  const moved = tracked(root, 'src/moved.ts');
  const linked = tracked(root, 'linked.ts');
  const retry = tracked(root, 'retry.ts');
  const unrelated = tracked(outside, 'outside.ts');
  const redirected = tracked(outside, 'moved.ts');
  const owners = [invalid, moved, linked, retry, unrelated];
  const tracker = createWriteTracker();
  tracker.recordWrites(owners.map((owner) => ({ ...owner, owner })));
  const rename = fs.renameSync;
  const formatter = context.mock.method(childProcess, 'spawnSync', () => {
    rename(path.join(root, 'src'), path.join(root, 'original'));
    fs.symlinkSync(outside, path.join(root, 'src'), 'junction');
    fs.linkSync(linked.file, path.join(outside, 'alias.ts'));
    const results = owners.map(({ file }) => ({ file, steps: [file === invalid.file ? 'const =' : formatted] }));
    return { stdout: JSON.stringify({ results }) };
  });
  let edited = false;
  const replace = context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === retry.file && !edited) {
      edited = true;
      fs.writeFileSync(to, 'const userEdit = true;');
      throw Object.assign(new Error('busy'), { code: 'EBUSY' });
    }
    rename(from, to);
  });
  syncBuiltinESMExports();
  try {
    tracker.format(root);
  } finally {
    formatter.mock.restore();
    replace.mock.restore();
    syncBuiltinESMExports();
  }
  assert.equal(fs.readFileSync(retry.file, 'utf8'), 'const userEdit = true;');
  for (const owner of [invalid, redirected, linked, unrelated]) assert.equal(fs.readFileSync(owner.file, 'utf8'), text);
  for (const owner of owners) assert.equal(owner.after, text);
});

test('the per-checker --fix records the text formatting left for each written change', (context) => {
  const directory = temporaryDirectory(context, 'loadwise-tracked-');
  installPrettier(directory);
  const file = path.join(directory, 'run.ts');
  fs.writeFileSync(file, applied);
  const recorded = {
    file: 'run.ts',
    line: 3,
    before: '  const value = 1;',
    after: applied.split('\n').slice(2, 4).join('\n'),
  };
  const tracker = createWriteTracker();
  tracker.recordWrites([{ ...recorded, file, owner: recorded }]);
  tracker.format(directory);
  const rows = fs.readFileSync(file, 'utf8').split('\n');
  assert.match(recorded.after, /^ {2}\/\/ Loadwise note\n {2}const value = someLongFunctionName\(\n/);
  assert.equal(rows.slice(2, 2 + recorded.after.split('\n').length).join('\n'), recorded.after);
  assert.equal(rows[0], 'const   untouched = {a:1};');
  assert.ok(rows.includes('  const   alsoUntouched=2;'), 'a statement next to the change is unchanged');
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

test('a call Prettier collapses onto one line keeps a single closing parenthesis', (context) => {
  const directory = temporaryDirectory(context, 'loadwise-collapse-');
  installPrettier(directory);
  fs.writeFileSync(path.join(directory, '.prettierrc'), '{"singleQuote":true,"printWidth":120}');
  const file = path.join(directory, 'controller.ts');
  const before = [
    'export class LocationsController {',
    '  update(id: number, dto: object, request: object, user: { id: number }) {',
    '    return this.locationsService.update(',
    '      id,',
    '      dto,',
    '      this.detectLanguage(request),',
    '      user.id,',
    '    );',
    '  }',
    '}',
    '',
  ].join('\n');
  const after = before.replace('this.detectLanguage(request)', 'detectLanguage(request)');
  const { result } = capturingErrors(() =>
    formatUpdates(directory, [{ file, before, after, hunks: [{ key: 'call', row: 5, removed: 1, added: 1 }] }]),
  );
  const text = result.texts.get(file) ?? after;
  assert.equal(introducedSyntaxError(file, before, text), undefined, text);
  assert.equal(text.match(/\);/g)?.length, 1, text);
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

test('preview diff shows line numbers and skips unchanged rows between edits', () => {
  assert.deepEqual(
    [...previewDiff('first\nsame\nlast\n', 'one\ntwo\nsame\nend')],
    ['@@ -1,1 +1,2 @@', '-first', '+one', '+two', '@@ -3,1 +4,1 @@', '-last', '+end', '\\ No newline at end of file'],
  );
  assert.deepEqual([...previewDiff('', 'new\n')], ['@@ -0,0 +1,1 @@', '+new']);
  assert.deepEqual([...previewDiff('old\n', '')], ['@@ -1,1 +0,0 @@', '-old']);
});
