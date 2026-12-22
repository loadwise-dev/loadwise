import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

const root = packageRoot;
const defaultExport = 'default';

// Every list keyed by rule id that each new rule has to edit. Sorting them keeps parallel pull requests that add a
// rule from appending to the same tail and conflicting. Lists with a different key (the security `groups`) or with
// curated sections (fix-rationales.ts) are not here.
const sortedLists: Readonly<Record<string, readonly string[]>> = {
  'lib/shared/rules/accessibility/rule-ids.ts': ['knownRules', 'impactByRule', 'descriptionByRule'],
  'lib/shared/rules/maintainability/rule-ids.ts': ['knownRules', 'impactByRule', 'descriptionByRule'],
  'lib/shared/rules/performance/rule-ids.ts': [
    'sourceRules',
    'indexRules',
    'databaseRules',
    'impactByRule',
    'descriptionByRule',
  ],
  'lib/shared/rules/reliability/rule-ids.ts': [
    'sourceRules',
    'migrationRules',
    'contractRules',
    'polyglotRules',
    'impactByRule',
    'descriptionByRule',
  ],
  'lib/shared/rules/security/rule-ids.ts': ['movedRuleInfo', 'phase5Rules', 'impactByRule', 'polyglotRules'],
  'lib/shared/rules/security/auth-crypto/rule-ids.ts': [defaultExport],
  'lib/security/deps/rule-ids.ts': [defaultExport],
  'lib/shared/rules/security/exposure/rule-ids.ts': [defaultExport],
  'lib/shared/rules/security/files/rule-ids.ts': [defaultExport],
  'lib/shared/rules/security/injection/rule-ids.ts': [defaultExport],
  'lib/shared/rules/security/request-forgery/rule-ids.ts': [defaultExport],
  'lib/shared/rules/security/rule-descriptions.ts': ['descriptionByRule'],
  'lib/shared/rules/security/examples/auth-crypto.ts': ['examples'],
  'lib/shared/rules/security/examples/deps.ts': ['examples'],
  'lib/shared/rules/security/examples/exposure.ts': ['examples'],
  'lib/shared/rules/security/examples/files.ts': ['examples'],
  'lib/shared/rules/security/examples/injection.ts': ['examples'],
  'lib/shared/rules/security/examples/moved.ts': ['examples'],
  'lib/shared/rules/security/examples/request-forgery.ts': ['examples'],
  'lib/editor/accessibility-examples.ts': ['examples'],
  'lib/editor/reliability-examples.ts': ['examples'],
  'lib/editor/security-examples.ts': ['phase5Examples'],
  'lib/editor/performance-examples.ts': ['examples', 'polyglot', 'mongooseIndexExamples'],
  'lib/editor/standalone-performance-examples.ts': ['standaloneExamples'],
  'lib/maintainability/examples.ts': ['examples'],
};

function listLiteralOf(expression: ts.Expression): ts.ObjectLiteralExpression | ts.ArrayLiteralExpression | undefined {
  if (ts.isParenthesizedExpression(expression)) return listLiteralOf(expression.expression);
  if (ts.isObjectLiteralExpression(expression) || ts.isArrayLiteralExpression(expression)) return expression;
  // new Set([...]): the rule ids are the array handed to the constructor.
  if (ts.isNewExpression(expression) && expression.arguments?.length) return listLiteralOf(expression.arguments[0]);
  return undefined;
}

function idOf(element: ts.Node): string | undefined {
  if (ts.isStringLiteralLike(element)) return element.text;
  if (ts.isPropertyAssignment(element) && (ts.isStringLiteral(element.name) || ts.isIdentifier(element.name))) {
    return element.name.text;
  }
  return undefined;
}

function declaredLists(file: string): Map<string, string[]> {
  const sourceFile = ts.createSourceFile(file, fs.readFileSync(path.join(root, file), 'utf8'), ts.ScriptTarget.Latest);
  const lists = new Map<string, string[]>();
  const add = (name: string, expression: ts.Expression) => {
    const literal = listLiteralOf(expression);
    if (!literal) return;
    const elements = ts.isArrayLiteralExpression(literal) ? literal.elements : literal.properties;
    const ids = elements.map(idOf).filter((id) => id !== undefined);
    // A list built with a spread, such as the union of the groups, is not a keyed list.
    if (ids.length !== elements.length) return;
    lists.set(name, ids);
  };
  for (const statement of sourceFile.statements) {
    if (ts.isExportAssignment(statement)) add(defaultExport, statement.expression);
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.initializer)
        add(declaration.name.text, declaration.initializer);
    }
  }
  return lists;
}

function firstOutOfOrderIndex(ids: readonly string[]): number {
  return ids.findIndex((id, index) => index > 0 && id < ids[index - 1]);
}

function assertSorted(label: string, ids: readonly string[]): void {
  const index = firstOutOfOrderIndex(ids);
  assert.equal(
    index,
    -1,
    `${label}: "${ids[index]}" is out of order after "${ids[index - 1]}"; keep the list sorted by rule id`,
  );
}

test('every registry list keyed by rule id is sorted', () => {
  for (const [file, names] of Object.entries(sortedLists)) {
    const lists = declaredLists(file);
    for (const name of names) {
      const ids = lists.get(name);
      assert.ok(ids, `${file}: no list named ${name}`);
      assertSorted(`${file} ${name}`, ids);
    }
  }
});

// Registry files are found by name, so a new rule-ids, rule-descriptions or examples file anywhere in lib must be
// added to sortedLists above.
const registryFileName = /^(?:rule-ids|rule-descriptions|examples|[\w-]+-examples)\.c?ts$/;
// Registry-named files with no list keyed by rule id: these maps are keyed by language, and rules dispatch in code.
const unkeyedRegistryFiles = new Set(['lib/editor/maintainability-examples.ts']);

test('every rule registry file in lib is checked for order', () => {
  const registryFiles = fs
    .readdirSync(path.join(root, 'lib'), { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile() && /\.c?ts$/.test(entry.name) && !entry.name.endsWith('.d.ts'))
    .map((entry) => path.relative(root, path.join(entry.parentPath, entry.name)).split(path.sep).join('/'))
    .filter((file) => !file.split('/').includes('vendor'))
    .filter((file) => registryFileName.test(path.posix.basename(file)) || file.split('/').at(-2) === 'examples');
  assert.ok(registryFiles.length >= Object.keys(sortedLists).length, 'could not find the registry files');
  for (const file of registryFiles) {
    assert.ok(Object.hasOwn(sortedLists, file) || unkeyedRegistryFiles.has(file), `${file} is not checked for order`);
  }
});

test('the config schema lists rule ids in sorted order', () => {
  const schema: unknown = JSON.parse(fs.readFileSync(path.join(root, 'schema/loadwise.config.schema.json'), 'utf8'));
  const enums: string[][] = [];
  const collect = (node: unknown): void => {
    if (typeof node !== 'object' || node === null) return;
    if ('propertyNames' in node && typeof node.propertyNames === 'object' && node.propertyNames !== null) {
      const branches = 'anyOf' in node.propertyNames ? node.propertyNames.anyOf : undefined;
      if (Array.isArray(branches)) {
        for (const branch of branches) {
          if (Array.isArray(branch?.enum))
            enums.push(branch.enum.filter((name: unknown): name is string => typeof name === 'string'));
        }
      }
    }
    for (const child of Object.values(node)) collect(child);
  };
  collect(schema);
  assert.equal(enums.length, 2);
  for (const names of enums) assertSorted('schema/loadwise.config.schema.json built-in rule IDs', names);
});

test('the order check names the first id that is out of place', () => {
  assert.throws(() => assertSorted('list', ['a', 'c', 'b', 'a']), /"b" is out of order after "c"/);
  assert.doesNotThrow(() => assertSorted('list', ['a', 'b', 'c']));
});
