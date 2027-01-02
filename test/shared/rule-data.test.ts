import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { pillarOfRule, rulesByPillar, pillarOrder } from '../../lib/shared/rule-registry.js';
import { readRuleData } from '../../lib/shared/rule-data.js';

type Table = Record<string, unknown>;

const policy = readRuleData<{
  defaultAdmittedRules: string[];
  reviewFirstRules: string[];
  secretRules: string[];
  dependencyRule: string;
  shownWhenConfirmed: Table;
  additionalConfirmation: Table;
  undismissableRules: string[];
}>('policy.json');

function exampleRuleIds(): string[] {
  const performance = readRuleData<Record<string, Table>>('examples/performance.json');
  const reliability = readRuleData<Record<string, Table>>('examples/reliability.json');
  const security = readRuleData<Record<string, Table>>('examples/security.json');
  const maintainability = readRuleData<Record<string, Table>>('examples/maintainability.json');
  return [
    performance.examples,
    performance.polyglot,
    performance.mongooseIndexExamples,
    performance.standalone,
    reliability.examples,
    reliability.polyglot,
    security.examples,
    security.polyglot,
    readRuleData<Table>('examples/accessibility.json'),
    maintainability.editor,
    maintainability.report,
  ].flatMap((table) => Object.keys(table));
}

// Rule ids are plain strings in the data, so the compiler no longer catches a misspelled one.
test('every rule id the rule data names is a registered rule', () => {
  const named = [
    ...policy.defaultAdmittedRules,
    ...policy.reviewFirstRules,
    ...policy.secretRules,
    policy.dependencyRule,
    ...Object.keys(policy.shownWhenConfirmed),
    ...Object.keys(policy.additionalConfirmation),
    ...policy.undismissableRules,
    ...exampleRuleIds(),
  ];
  assert.deepEqual(
    named.filter((ruleId) => pillarOfRule(ruleId) === undefined),
    [],
  );
});

test('every known rule has an impact and a description', () => {
  for (const pillar of pillarOrder) {
    const { knownRules, impactByRule, descriptionByRule } = rulesByPillar[pillar];
    for (const ruleId of knownRules) {
      assert.ok(Object.hasOwn(impactByRule, ruleId), `${pillar}: ${ruleId} has no impact`);
      assert.ok(Object.hasOwn(descriptionByRule, ruleId), `${pillar}: ${ruleId} has no description`);
    }
  }
});

const readers = [
  'lib/shared/rules/accessibility/rule-ids.ts',
  'lib/shared/rules/accessibility/wcag-criteria.ts',
  'lib/shared/rules/maintainability/rule-ids.ts',
  'lib/shared/rules/performance/rule-ids.ts',
  'lib/shared/rules/reliability/rule-ids.ts',
  'lib/shared/rules/security/rule-ids.ts',
  'lib/shared/rules/security/rule-descriptions.ts',
  'lib/shared/formats/security-cwe.ts',
  'lib/shared/review-first-rules.ts',
  'lib/shared/rule-registry.ts',
  'lib/editor/accessibility-examples.ts',
  'lib/editor/maintainability-examples.ts',
  'lib/editor/performance-examples.ts',
  'lib/editor/reliability-examples.ts',
  'lib/editor/security-examples.ts',
  'lib/editor/standalone-performance-examples.ts',
];

// A rule id written as a key or a list entry in a reader is a second copy of the data.
test('no TypeScript reader keeps its own copy of a rule table', () => {
  const tableEntry = /^\s*\[?\s*['"]?([a-z0-9]+(?:-[a-z0-9]+)+)['"]?\s*[,:]/gm;
  for (const file of readers) {
    const source = fs.readFileSync(path.join(packageRoot, file), 'utf8');
    const copied = [...source.matchAll(tableEntry)].map((match) => match[1]).filter((id) => pillarOfRule(id));
    assert.deepEqual(copied, [], `${file}: move these entries to engine/internal/ruledata`);
  }
});

test('nothing imports the tables the rule data replaced', () => {
  const replaced =
    /from '[./]+[\w/-]*(?:rules\/security\/examples\/|(?:auth-crypto|deps|exposure|files|injection|request-forgery)\/rule-ids)/;
  const importers = ['bin', 'lib', 'scripts']
    .flatMap((directory) => fs.readdirSync(path.join(packageRoot, directory), { recursive: true, withFileTypes: true }))
    .filter((entry) => entry.isFile() && /\.(?:ts|mjs)$/.test(entry.name))
    .map((entry) => path.join(entry.parentPath, entry.name))
    .filter((file) => replaced.test(fs.readFileSync(file, 'utf8')));
  assert.deepEqual(importers, []);
});
