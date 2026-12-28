import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { mock } from 'node:test';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import { packagePath } from '../../lib/shared/package-root.js';
import { parsePage } from '../../scripts/rule-docs.js';
import { main as scaffoldMain } from '../../scripts/scaffold-rule.js';
import { checkerPlans, scaffoldCheckers } from '../../scripts/scaffold-rule-checkers.js';
import type { ScaffoldChecker } from '../../scripts/scaffold-rule-checkers.js';
import { tempDirectory } from './temp-project.js';

const schema = 'schema/loadwise.config.schema.json';
const ruleId = 'scaffold-sample-rule';
const description =
  'A sample rule description that is long enough to be wrapped by the formatter when it sits under a key.';
const securityCweArguments = ['--cwe', 'CWE-79', '--cwe', 'CWE-1004'];

function registryFilesOf(checker: ScaffoldChecker): string[] {
  return [...new Set(checkerPlans[checker].tables.map((table) => table.file))];
}

function fixture(context: TestContext, checker: ScaffoldChecker): string {
  const root = tempDirectory(context, 'loadwise-scaffold-checker-');
  const plan = checkerPlans[checker];
  for (const relative of [
    ...registryFilesOf(checker),
    schema,
    'docs/rules/' + plan.name + '/x',
    'test/' + plan.name + '/x',
  ]) {
    fs.mkdirSync(path.dirname(path.join(root, relative)), { recursive: true });
  }
  for (const relative of [...registryFilesOf(checker), schema])
    fs.copyFileSync(packagePath(relative), path.join(root, relative));
  return root;
}

function scaffoldArguments(checker: string, extraArguments: readonly string[], id: string): string[] {
  return ['--id', id, '--description', description, '--impact', 'high', '--checker', checker, ...extraArguments];
}

// In process, because every spawned script run would load TypeScript again.
function scaffold(root: string, checker: string, extraArguments: readonly string[], id = ruleId) {
  const stdout: string[] = [];
  const stderr: string[] = [];
  const log = mock.method(console, 'log', (...lines: unknown[]) => stdout.push(lines.join(' ')));
  const error = mock.method(console, 'error', (...lines: unknown[]) => stderr.push(lines.join(' ')));
  try {
    const status = scaffoldMain(scaffoldArguments(checker, extraArguments, id), root);
    return { status, stdout: stdout.join('\n'), stderr: stderr.join('\n') };
  } finally {
    log.mock.restore();
    error.mock.restore();
  }
}

test('the scaffold script run as a program creates the starter files', (context) => {
  const root = fixture(context, 'maint');
  const created = spawnSync(
    process.execPath,
    [packagePath('dist/scripts/scaffold-rule.js'), ...scaffoldArguments('maint', [], ruleId)],
    { cwd: root, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(created.status, 0, created.stderr);
  assert.ok(fs.existsSync(path.join(root, 'docs/rules/maintainability/' + ruleId + '.md')));
});

function extraArgumentsFor(checker: ScaffoldChecker): string[] {
  return checker === 'sec' ? securityCweArguments : [];
}

function keysOf(file: string, listName: string): string[] {
  const source = ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest);
  for (const statement of source.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || declaration.name.text !== listName) continue;
      let list = declaration.initializer;
      if (list && ts.isNewExpression(list)) list = list.arguments?.[0];
      if (list && ts.isArrayLiteralExpression(list))
        return list.elements.filter(ts.isStringLiteral).map((item) => item.text);
      if (list && ts.isObjectLiteralExpression(list))
        return list.properties.flatMap((item) =>
          ts.isPropertyAssignment(item) && ts.isStringLiteral(item.name) ? [item.name.text] : [],
        );
    }
  }
  throw new Error('No list ' + listName + ' in ' + file);
}

function snapshot(root: string, relatives: readonly string[]): string[] {
  return relatives.map((relative) => fs.readFileSync(path.join(root, relative), 'utf8'));
}

for (const checker of scaffoldCheckers) {
  const plan = checkerPlans[checker];
  const page = 'docs/rules/' + plan.name + '/' + ruleId + '.md';
  const placeholderTest = 'test/' + plan.name + '/' + ruleId + '.test.ts';

  test(
    'scaffolding a ' + plan.name + ' rule adds sorted registry entries, schema ids, a docs stub and a test stub',
    (context) => {
      const root = fixture(context, checker);
      const created = scaffold(root, checker, extraArgumentsFor(checker));
      assert.equal(created.status, 0, created.stderr);

      for (const table of plan.tables) {
        const keys = keysOf(path.join(root, table.file), table.list);
        assert.equal(keys.filter((key) => key === ruleId).length, 1, table.file + ' ' + table.list);
        assert.deepEqual(keys, [...keys].sort(), table.file + ' ' + table.list + ' stays sorted');
      }
      const schemaText = fs.readFileSync(path.join(root, schema), 'utf8');
      assert.equal([...schemaText.matchAll(/"scaffold-sample-rule"/g)].length, 2);

      const parsed = parsePage(plan.name + '/' + ruleId + '.md', fs.readFileSync(path.join(root, page), 'utf8'));
      assert.equal(parsed.checker, plan.name);
      assert.equal(parsed.group, plan.docsGroup);
      assert.equal(parsed.impact, 'high');
      assert.equal(parsed.description, description);

      const stub = fs.readFileSync(path.join(root, placeholderTest), 'utf8');
      assert.ok(stub.includes(ruleId));
      if (plan.failingTestStub) assert.match(stub, /assert\.fail\(/);

      assert.ok(created.stdout.includes(page) && created.stdout.includes(placeholderTest), created.stdout);
      for (const file of registryFilesOf(checker)) assert.ok(created.stdout.includes(file), file);
      assert.match(created.stdout, /Remaining manual steps:/);
      assert.match(created.stdout, /npm run docs:rules/);
    },
  );

  test('scaffolding a ' + plan.name + ' rule twice refuses the second run and writes nothing', (context) => {
    const root = fixture(context, checker);
    const edited = [...registryFilesOf(checker), schema, page, placeholderTest];
    assert.equal(scaffold(root, checker, extraArgumentsFor(checker)).status, 0);
    const afterFirstRun = snapshot(root, edited);
    const second = scaffold(root, checker, extraArgumentsFor(checker));
    assert.equal(second.status, 2, second.stderr);
    assert.match(second.stderr, /already exists/i);
    assert.deepEqual(snapshot(root, edited), afterFirstRun);
  });
}

test('scaffolding an accessibility rule adds an empty WCAG criteria entry and names it as a manual step', (context) => {
  const root = fixture(context, 'a11y');
  const created = scaffold(root, 'a11y', []);
  assert.equal(created.status, 0, created.stderr);
  const text = fs.readFileSync(path.join(root, 'lib/shared/rules/accessibility/wcag-criteria.ts'), 'utf8');
  assert.match(text, /'scaffold-sample-rule': \[\],/);
  assert.match(created.stdout, /WCAG success criteria/);
});

test('scaffolding writes the CWE entry zero-padded and sorted', (context) => {
  const root = fixture(context, 'sec');
  assert.equal(scaffold(root, 'sec', securityCweArguments).status, 0);
  const text = fs.readFileSync(path.join(root, 'lib/shared/formats/security-cwe.ts'), 'utf8');
  assert.match(text, /'scaffold-sample-rule': \['079', '1004'\],/);
});

test('scaffolding refuses bad CWE values, a missing CWE, and a CWE for another checker', (context) => {
  const root = fixture(context, 'sec');
  const before = snapshot(root, registryFilesOf('sec'));
  assert.match(scaffold(root, 'sec', []).stderr, /--cwe CWE-<number>/);
  assert.match(scaffold(root, 'sec', ['--cwe', '79']).stderr, /CWE-79/);
  assert.match(scaffold(root, 'sec', ['--cwe', 'CWE-abc']).stderr, /CWE-79/);
  assert.match(scaffold(root, 'perf', ['--cwe', 'CWE-79']).stderr, /only to --checker sec/);
  assert.match(scaffold(root, 'bogus', []).stderr, /--checker must be one of/);
  assert.deepEqual(snapshot(root, registryFilesOf('sec')), before);
});

test('scaffolding refuses an id that already exists in another checker and non-kebab ids', (context) => {
  const root = fixture(context, 'perf');
  const edited = [...registryFilesOf('perf'), schema];
  const before = snapshot(root, edited);
  for (const id of ['swallowed-error', 'zip-slip-extraction', 'a11y-img-missing-alt', 'Upper-Case', 'under_score']) {
    assert.equal(scaffold(root, 'perf', [], id).status, 2, id);
  }
  assert.deepEqual(snapshot(root, edited), before);
});

test('standalone ID collisions are checked in the target registry, independent of the host package', (context) => {
  const root = fixture(context, 'maint');
  const registry = path.join(root, 'lib/shared/rules/performance/rule-ids.ts');
  fs.mkdirSync(path.dirname(registry), { recursive: true });
  fs.writeFileSync(registry, "const impactByRule = { 'target-only-rule': 'low' };");
  const collision = scaffold(root, 'maint', [], 'target-only-rule');
  assert.equal(collision.status, 2);
  assert.match(collision.stderr, /Rule ID already exists: target-only-rule/);
  const allowed = scaffold(root, 'maint', [], 'pg-sequential-scan');
  assert.equal(allowed.status, 0, allowed.stderr);
});

test('scaffolding writes nothing when a registry list cannot be found', (context) => {
  const root = fixture(context, 'sec');
  const descriptions = path.join(root, 'lib/shared/rules/security/rule-descriptions.ts');
  fs.writeFileSync(descriptions, fs.readFileSync(descriptions, 'utf8').replace('descriptionByRule', 'renamedTable'));
  const edited = [...registryFilesOf('sec'), schema];
  const before = snapshot(root, edited);
  const refused = scaffold(root, 'sec', securityCweArguments);
  assert.equal(refused.status, 2, refused.stderr);
  assert.match(refused.stderr, /Could not find registry list descriptionByRule/);
  assert.deepEqual(snapshot(root, edited), before);
  assert.ok(!fs.existsSync(path.join(root, 'docs/rules/security/' + ruleId + '.md')));
  assert.ok(!fs.existsSync(path.join(root, 'test/security/' + ruleId + '.test.ts')));
});
