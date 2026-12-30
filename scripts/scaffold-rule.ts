import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import ts from 'typescript';
import { writeResolvedFileAtomic } from '../lib/shared/system/atomic-write.js';
import { impactLevels } from '../lib/shared/reporting/impact-levels.js';
import { escapeMdx, parsePage } from './rule-docs.js';
import { checkerPlans, scaffoldCheckers } from './scaffold-rule-checkers.js';
import type { CheckerPlan, RuleStarter, ScaffoldChecker } from './scaffold-rule-checkers.js';

const schemaFile = 'schema/loadwise.config.schema.json';
const idPattern = /^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$/;
const cwePattern = /^CWE-(\d{1,5})$/;
const cweDigits = 3;

interface Row {
  id: string;
  position: number;
}

function sortedOffset(source: ts.SourceFile, rows: readonly Row[], end: number, id: string, label: string): number {
  for (const [index, row] of rows.entries()) {
    if (row.id === id) throw new Error('Rule ID already exists: ' + id);
    if (index && rows[index - 1].id >= row.id) throw new Error(label + ' must be sorted before scaffolding.');
  }
  const next = rows.find((row) => row.id > id)?.position ?? end;
  const line = source.getLineAndCharacterOfPosition(next).line;
  const start = source.getLineStarts()[line];
  if (source.text.slice(start, next).trim()) throw new Error(label + ' must use one entry per line.');
  return start;
}

function parseRegistry(registryFile: string, original: string): ts.SourceFile {
  const source = ts.createSourceFile(registryFile, original, ts.ScriptTarget.Latest);
  if (source.parseDiagnostics?.length)
    throw new Error('Fix the syntax errors in ' + registryFile + ' before scaffolding.');
  return source;
}

function registryTable(source: ts.SourceFile, name: string) {
  const binding = source.statements
    .filter(ts.isVariableStatement)
    .flatMap((statement) => [...statement.declarationList.declarations])
    .find((declaration) => ts.isIdentifier(declaration.name) && declaration.name.text === name);
  const initializer = binding?.initializer;
  const list = initializer && ts.isNewExpression(initializer) ? initializer.arguments?.[0] : initializer;
  if (!list || (!ts.isObjectLiteralExpression(list) && !ts.isArrayLiteralExpression(list))) {
    throw new Error('Could not find registry list ' + name + ' in ' + source.fileName);
  }
  const rows: Row[] = [];
  const items = ts.isArrayLiteralExpression(list) ? list.elements : list.properties;
  for (const item of items) {
    const key = ts.isPropertyAssignment(item) ? item.name : item;
    if (!ts.isStringLiteral(key) && !ts.isIdentifier(key)) throw new Error('Unrecognized registry entry in ' + name);
    rows.push({ id: key.text, position: item.getStart(source) });
  }
  return { rows, end: list.end - 1, missingComma: items.hasTrailingComma ? undefined : items.at(-1)?.end };
}

function registryWithRule(
  original: string,
  registryFile: string,
  tables: CheckerPlan['tables'],
  rule: RuleStarter,
): string {
  const source = parseRegistry(registryFile, original);
  const newline = original.includes('\r\n') ? '\r\n' : '\n';
  const description = ts.factory.createStringLiteral(rule.description, !rule.description.includes("'"));
  const descriptionText = ts.createPrinter().printNode(ts.EmitHint.Expression, description, source);
  const edits = [];
  for (const { list: name, entry } of tables) {
    const text = entry(rule, descriptionText).replaceAll('\n', newline);
    const { rows, end, missingComma } = registryTable(source, name);
    const offset = sortedOffset(source, rows, end, rule.id, name);
    // Append the separator before any trailing comment on the previous last entry.
    if (missingComma !== undefined && missingComma < offset) edits.push({ offset: missingComma, text: ',' });
    edits.push({ offset, text: text + newline });
  }
  return edits
    .sort((left, right) => right.offset - left.offset)
    .reduce((text, edit) => text.slice(0, edit.offset) + edit.text + text.slice(edit.offset), original);
}

function schemaWithRule(text: string, id: string): string {
  JSON.parse(text);
  const newline = text.includes('\r\n') ? '\r\n' : '\n';
  let lists = 0;
  const patched = text.replaceAll(
    /("propertyNames":\s*\{\s*"anyOf":\s*\[\s*\{\s*"enum": \[)([\s\S]*?)(^[ \t]*\])/gm,
    (_match: string, header: string, contents: string, closing: string) => {
      const ids: unknown = JSON.parse('[' + contents + ']');
      if (!Array.isArray(ids) || !ids.every((value) => typeof value === 'string')) {
        throw new Error('Could not read rule IDs from ' + schemaFile);
      }
      if (ids.includes(id)) throw new Error('Rule ID already exists: ' + id);
      const indent = closing.slice(0, -1) + '  ';
      lists++;
      return (
        header +
        newline +
        [...ids, id]
          .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
          .map((key) => indent + JSON.stringify(key))
          .join(',' + newline) +
        newline +
        closing
      );
    },
  );
  if (lists !== 2) throw new Error('Could not find both rule ID lists in ' + schemaFile);
  return patched;
}

function canonicalPage(plan: CheckerPlan, rule: RuleStarter): string {
  return [
    '---',
    'id: ' + rule.id,
    'title: ' + rule.id,
    'description: ' + JSON.stringify(rule.description),
    'checker: ' + plan.name,
    'group: ' + JSON.stringify(plan.docsGroup),
    'impact: ' + rule.impact,
    'fixable: manual',
    '---',
    '',
    '## What it flags',
    '',
    escapeMdx(rule.description),
    '',
    '## ' + plan.reviewHeading,
    '',
    '{/* Add a failing example, its safe counterpart, and the evidence needed for this rule. */}',
    '',
  ].join('\n');
}

function withinRepository(root: string, relative: string): string {
  const filename = path.join(root, relative);
  const actualParent = fs.realpathSync(path.dirname(filename));
  const fromRoot = path.relative(root, actualParent);
  if (fromRoot === '..' || fromRoot.startsWith('..' + path.sep) || path.isAbsolute(fromRoot)) {
    throw new Error('Scaffold target must stay inside the repository: ' + relative);
  }
  return path.join(actualParent, path.basename(filename));
}

function placeholderTest(plan: CheckerPlan, id: string): string {
  if (plan.failingTestStub) {
    return [
      "import assert from 'node:assert/strict';",
      "import test from 'node:test';",
      '',
      "test('" + id + ": placeholder, replace with the positive and control tests', () => {",
      "  assert.fail('Write the tests for " + id + " before merging.');",
      '});',
      '',
    ].join('\n');
  }
  return [
    "import test from 'node:test';",
    '',
    "test.todo('" + id + ": reports the positive example at its source location');",
    "test.todo('" + id + ": leaves the matching control quiet');",
    '',
  ].join('\n');
}

function readMetadata(filename: string): string {
  const stats = fs.lstatSync(filename);
  if (!stats.isFile() || stats.nlink > 1) throw new Error('Expected an ordinary repository file: ' + filename);
  return fs.readFileSync(filename, 'utf8');
}

function registryUpdates(root: string, plan: CheckerPlan, rule: RuleStarter): [string, string, string][] {
  // Standalone rules can be absent from the config schema. Read sibling tables without executing the target checkout.
  for (const sibling of Object.values(checkerPlans)) {
    if (sibling === plan) continue;
    const relative = `lib/shared/rules/${sibling.name}/rule-ids.ts`;
    if (!fs.existsSync(path.join(root, relative))) continue;
    const source = parseRegistry(relative, readMetadata(withinRepository(root, relative)));
    if (registryTable(source, 'impactByRule').rows.some(({ id }) => id === rule.id))
      throw new Error('Rule ID already exists: ' + rule.id);
  }
  const tablesByFile = Map.groupBy(plan.tables, (table) => table.file);
  return [...tablesByFile].map(([relative, tables]) => {
    const filename = withinRepository(root, relative);
    const before = readMetadata(filename);
    return [filename, before, registryWithRule(before, relative, tables, rule)];
  });
}

// Returns the written files relative to the repository root. Every edit is computed before the first write.
function scaffoldRule(directory: string, checker: ScaffoldChecker, rule: RuleStarter): string[] {
  const { id, description } = rule;
  const plan = checkerPlans[checker];
  if (id.length > 80 || !idPattern.test(id)) throw new Error('--id must be lower-case hyphen-separated text.');
  if (!description.trim() || description.length > 240 || /[\r\n]/.test(description))
    throw new Error('--description must be a single line of at most 240 characters.');
  const root = fs.realpathSync(directory);
  const pageRelative = 'docs/rules/' + plan.name + '/' + id + '.md';
  const testRelative = 'test/' + plan.name + '/' + id + '.test.ts';
  const page = withinRepository(root, pageRelative);
  const test = withinRepository(root, testRelative);
  for (const output of [page, test]) {
    if (fs.lstatSync(output, { throwIfNoEntry: false })) throw new Error('Scaffold output already exists: ' + output);
  }
  const schema = withinRepository(root, schemaFile);
  const updates = registryUpdates(root, plan, rule);
  const schemaBefore = readMetadata(schema);
  updates.push([schema, schemaBefore, schemaWithRule(schemaBefore, id)]);
  const documentation = canonicalPage(plan, rule);
  parsePage(plan.name + '/' + id + '.md', documentation);

  writeScaffoldFiles(
    [
      [page, documentation],
      [test, placeholderTest(plan, id)],
    ],
    updates,
  );
  return [...updates.map(([filename]) => path.relative(root, filename)), pageRelative, testRelative].map((relative) =>
    relative.split(path.sep).join('/'),
  );
}

function createScaffoldOutput(filename: string, contents: string, rollback: (() => void)[]): void {
  const descriptor = fs.openSync(filename, 'wx');
  try {
    const created = fs.fstatSync(descriptor, { bigint: true });
    const expected = Buffer.from(contents);
    let written = false;
    rollback.push(() => {
      const current = fs.lstatSync(filename, { bigint: true, throwIfNoEntry: false });
      if (!current || current.dev !== created.dev || current.ino !== created.ino) return;
      if (current.size > BigInt(expected.length)) return;
      const actual = fs.readFileSync(filename);
      if ((written ? expected : expected.subarray(0, actual.length)).equals(actual)) fs.unlinkSync(filename);
    });
    fs.writeFileSync(descriptor, expected);
    written = true;
  } finally {
    fs.closeSync(descriptor);
  }
}

function replaceMetadata(filename: string, before: string, after: string): void {
  writeResolvedFileAtomic(filename, after, () => {
    if (readMetadata(filename) !== before) throw new Error('File changed during scaffolding: ' + filename);
  });
}

function writeScaffoldFiles(
  outputs: readonly [filename: string, contents: string][],
  updates: readonly [filename: string, before: string, after: string][],
): void {
  const completed: (() => void)[] = [];
  try {
    for (const [filename, contents] of outputs) {
      createScaffoldOutput(filename, contents, completed);
    }
    for (const [filename, before, after] of updates) {
      replaceMetadata(filename, before, after);
      completed.push(() => {
        if (readMetadata(filename) === after) replaceMetadata(filename, after, before);
      });
    }
  } catch (error) {
    const rollbackFailures: unknown[] = [];
    for (const restore of completed.reverse()) {
      try {
        restore();
      } catch (failure) {
        rollbackFailures.push(failure);
      }
    }
    if (rollbackFailures.length)
      throw new AggregateError([error, ...rollbackFailures], 'Scaffolding rollback was incomplete.');
    throw error;
  }
}

function parseChecker(value: string): ScaffoldChecker {
  const checker = scaffoldCheckers.find((name) => name === value);
  if (!checker) throw new Error('--checker must be one of ' + scaffoldCheckers.join(', ') + '.');
  return checker;
}

function parseCwe(checker: ScaffoldChecker, values: readonly string[]): string[] {
  if (checker !== 'sec') {
    if (values.length) throw new Error('--cwe applies only to --checker sec.');
    return [];
  }
  if (!values.length) throw new Error('Security rules need --cwe CWE-<number>.');
  return values.map((value) => {
    const match = cwePattern.exec(value);
    if (!match) throw new Error('--cwe must look like CWE-79, got ' + value + '.');
    return match[1].padStart(cweDigits, '0');
  });
}

export function main(args: readonly string[], cwd = process.cwd()): number {
  try {
    const { values } = parseArgs({
      args: [...args],
      options: {
        id: { type: 'string' },
        description: { type: 'string' },
        impact: { type: 'string', default: 'low' },
        checker: { type: 'string', default: 'maint' },
        cwe: { type: 'string', multiple: true, default: [] },
        help: { type: 'boolean' },
      },
    });
    if (values.help) {
      console.log(
        'Usage: node dist/scripts/scaffold-rule.js --id <id> --description <text> [--impact <low|medium|high|critical>]\n' +
          '  [--checker <' +
          scaffoldCheckers.join('|') +
          '>] (default maint) [--cwe CWE-<number>] (required for sec, repeatable)',
      );
      return 0;
    }
    const impact = impactLevels.find((level) => level === values.impact);
    if (!values.id || !values.description || !impact)
      throw new Error('Supply an ID, description, and valid impact. See --help.');
    const checker = parseChecker(values.checker);
    const cwe = parseCwe(checker, values.cwe);
    const written = scaffoldRule(cwd, checker, {
      id: values.id,
      description: values.description,
      impact,
      cwe,
    });
    console.log(
      [
        'Created ' + checkerPlans[checker].name + ' starter files for ' + values.id + ':',
        ...written.map((file) => '  ' + file),
        '',
        'Remaining manual steps:',
        ...checkerPlans[checker].manualSteps.map((step, index) => '  ' + (index + 1) + '. ' + step),
      ].join('\n'),
    );
    return 0;
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 2;
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
