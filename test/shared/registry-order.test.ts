import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { isRecord } from '../../lib/shared/system/is-record.js';

const root = packageRoot;
const data = 'engine/internal/ruledata/';

// Every list keyed by rule id that each new rule has to edit, as paths into the rule data files. Sorting them keeps
// parallel pull requests that add a rule from appending to the same tail and conflicting. Lists with a different key
// (the security `groups`) or with curated sections (fix-rationales.ts) are not here.
const sortedLists: Readonly<Record<string, readonly string[]>> = {
  'rules/accessibility.json': ['knownRules', 'impactByRule', 'descriptionByRule', 'wcagCriteriaByRule'],
  'rules/maintainability.json': ['knownRules', 'impactByRule', 'descriptionByRule'],
  'rules/performance.json': ['sourceRules', 'indexRules', 'databaseRules', 'impactByRule', 'descriptionByRule'],
  'rules/reliability.json': [
    'sourceRules',
    'migrationRules',
    'contractRules',
    'polyglotRules',
    'impactByRule',
    'descriptionByRule',
  ],
  'rules/security.json': [
    'movedRuleInfo',
    'groups.injection',
    'groups.request-forgery',
    'groups.auth-crypto',
    'groups.exposure',
    'groups.deps',
    'groups.files',
    'groups.phase5',
    'impactByRule',
    'polyglotRules',
    'descriptionByRule',
  ],
  'examples/accessibility.json': [''],
  'examples/performance.json': ['examples', 'polyglot', 'mongooseIndexExamples', 'standalone'],
  'examples/reliability.json': ['examples', 'polyglot'],
};

function idsAt(file: string, listPath: string): string[] {
  let value: unknown = JSON.parse(fs.readFileSync(path.join(root, data, file), 'utf8'));
  for (const key of listPath.split('.').filter(Boolean)) value = isRecord(value) ? value[key] : undefined;
  assert.ok(typeof value === 'object' && value !== null, `${file}: no list named ${listPath}`);
  return Array.isArray(value) ? value.map(String) : Object.keys(value);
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
  for (const [file, listPaths] of Object.entries(sortedLists)) {
    for (const listPath of listPaths) assertSorted(`${file} ${listPath}`, idsAt(file, listPath));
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
