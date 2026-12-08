import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';

import { assertUniqueMarkers, inventoryChanges, markersInSource } from '../../bench/detection/runner.js';
import { inventoryFile, readBaseline, readManifest } from '../../bench/detection/sources.js';
import { tempDirectory } from './temp-project.js';

const locations = (project: string, file: string, source: string) =>
  markersInSource(project, file, source).map(({ kind, ruleId, line }) => `${kind} ${ruleId}:${line}`);

test('detection markers count only inside comments', () => {
  const source = [
    "const label = '// expect: sync-fs-in-handler';",
    'const note = `clean-next: sync-fs-in-handler`;',
    'fs.readFileSync(file); // expect: sync-fs-in-handler',
    '/* clean-next: sync-fs-in-handler */',
    'fs.existsSync(file);',
  ].join('\n');

  assert.deepEqual(locations('demo', 'handler.ts', source), [
    'expect sync-fs-in-handler:3',
    'clean sync-fs-in-handler:5',
  ]);
});

test('detection markers in JSX text are not cases, but JSX comments are', () => {
  const source = [
    'export const View = () => (',
    '  <div>',
    '    expect: jsx-rule',
    '    {/* expect-next: jsx-rule */}',
    '    <img src="a.png" />',
    '  </div>',
    ');',
  ].join('\n');

  assert.deepEqual(locations('demo', 'view.tsx', source), ['expect jsx-rule:5']);
});

test('detection markers in Vue files come from template and script comments only', () => {
  const source = [
    '<template>',
    '  <li v-for="order in orders" v-if="order.paid">expect: vue-rule</li>',
    '  <!-- expect: vue-rule -->',
    '</template>',
    '<script setup lang="ts">',
    "const label = '<!-- clean: vue-rule -->';",
    'orders.value.filter(isPaid); // clean: vue-rule',
    '</script>',
  ].join('\n');

  assert.deepEqual(locations('demo', 'OrderList.vue', source), ['expect vue-rule:3', 'clean vue-rule:7']);
});

test('Vue attributes, interpolations, raw-text elements, style blocks and TSX text hold no markers', () => {
  const source = [
    '<!-- A <script> mentioned in a header comment. expect: vue-rule -->',
    '<template>',
    '  <li title="<!-- expect: vue-rule -->">{{ "<!-- expect: vue-rule -->" }}</li>',
    '  <textarea><!-- expect: vue-rule --></textarea>',
    '  <template v-for="order in orders"><li>{{ order.id }}</li></template>',
    '  <!-- clean: vue-rule -->',
    '</template>',
    '<script setup lang="tsx">',
    'const view = <p>// expect: vue-rule</p>; // clean: vue-rule',
    '</script>',
    '<style>',
    '/* expect: vue-rule */ <!-- expect: vue-rule -->',
    '</style>',
  ].join('\n');

  assert.deepEqual(locations('demo', 'OrderList.vue', source), [
    'expect vue-rule:1',
    'clean vue-rule:6',
    'clean vue-rule:9',
  ]);
});

test('Vue end tags need a real boundary, --!> closes a comment and lang is read from its own attribute', () => {
  const source = [
    '<template>',
    '  <!-- expect: vue-rule --!>',
    '  <p>text</template.not-an-end-tag> more</p>',
    '  <!-- clean: vue-rule -->',
    '</template>',
    `<script data-note=" lang='tsx'" lang="ts">`,
    'const total = <number>value; // clean: vue-rule',
    '</script:not-an-end-tag>',
    '// expect: vue-rule',
    '</script>',
  ].join('\n');

  assert.deepEqual(locations('demo', 'OrderList.vue', source), [
    'expect vue-rule:2',
    'clean vue-rule:4',
    'clean vue-rule:7',
    'expect vue-rule:9',
  ]);
});

test('an unsupported Vue script language fails instead of dropping markers', () => {
  assert.throws(
    () => markersInSource('demo', 'OrderList.vue', '<script lang="coffee">\n# expect: vue-rule\n</script>'),
    /Cannot read markers from OrderList\.vue: unsupported lang="coffee"\./,
  );
  assert.throws(
    () => markersInSource('demo', 'OrderList.vue', '<template lang="pug">\n//- expect: vue-rule\n</template>'),
    /Cannot read markers from OrderList\.vue: unsupported lang="pug"\./,
  );
});

test('an unterminated Vue comment fails instead of dropping markers', () => {
  assert.throws(
    () => markersInSource('demo', 'OrderList.vue', '<template>\n  <!-- expect: vue-rule\n</template>'),
    /Cannot read markers from OrderList\.vue: unterminated HTML comment\./,
  );
});

test('a duplicate detection marker for the same rule and location is rejected', () => {
  const source = ['// expect-next: sync-fs-in-handler', 'fs.readFileSync(file); // expect: sync-fs-in-handler'].join(
    '\n',
  );

  assert.throws(
    () => assertUniqueMarkers(markersInSource('demo', 'handler.ts', source)),
    /Duplicate marker for sync-fs-in-handler demo\/handler\.ts:2\./,
  );
  assert.doesNotThrow(() =>
    assertUniqueMarkers(markersInSource('demo', 'handler.ts', '// expect-next: rule-a expect-next: rule-b\nwork();')),
  );
});

const writeJson = (file: string, value: unknown) => {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify(value));
};
const rule = (ruleId: string) => ({ ruleId, pillar: 'sec', projects: [`detection-${ruleId}`] });
const cases = (expect: string[], clean: string[] = []) => ({ expect, clean });

test('detection manifests merge manifest.d fragments after the shared files, in sorted name order', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-manifest-');
  writeJson(path.join(directory, 'manifest.json'), { rules: [rule('perf-rule')] });
  writeJson(path.join(directory, 'manifest-sec.json'), { rules: [rule('sec-rule')] });
  writeJson(path.join(directory, 'manifest.d', 'zod-coverage.json'), { rules: [rule('zod-rule')] });
  writeJson(path.join(directory, 'manifest.d', 'cors-coverage.json'), {
    description: 'CORS',
    rules: [rule('cors-rule')],
  });

  assert.deepEqual(
    readManifest(directory).map(({ ruleId }) => ruleId),
    ['sec-rule', 'perf-rule', 'cors-rule', 'zod-rule'],
  );
});

test('a detection rule listed in two manifest files is rejected', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-manifest-');
  writeJson(path.join(directory, 'manifest-sec.json'), { rules: [rule('sec-rule')] });
  writeJson(path.join(directory, 'manifest.d', 'more-sec.json'), { rules: [rule('sec-rule')] });

  assert.throws(
    () => readManifest(directory),
    /Detection rule sec-rule is defined in both .*manifest-sec\.json and .*more-sec\.json\./,
  );
});

test('known-failures.d fragments add failures and inventory, and the inventory check reads them', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-baseline-');
  const sharedFile = path.join(directory, 'known-failures.json');
  const fragment = path.join(directory, 'known-failures.d', 'cors-coverage.json');
  writeJson(sharedFile, { failures: [], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });
  writeJson(fragment, {
    failures: ['MISS cors-rule c/a.ts:2'],
    inventory: { 'cors-rule': cases(['c/a.ts:2'], ['c/a.ts:5']) },
  });

  const baseline = readBaseline(sharedFile);
  assert.deepEqual([...baseline.failures], ['MISS cors-rule c/a.ts:2']);
  assert.deepEqual(Object.keys(baseline.inventory), ['perf-rule', 'cors-rule']);
  const result = (
    ruleId: string,
    expect: string[],
    clean: string[] = [],
  ): Parameters<typeof inventoryChanges>[0][number] => ({
    ruleId,
    pillar: 'sec',
    highImpact: false,
    expected: expect.length,
    hits: expect.length,
    missed: [],
    negatives: clean.length,
    falsePositives: [],
    cases: cases(expect, clean),
  });
  assert.deepEqual(
    inventoryChanges(
      [result('perf-rule', ['p/a.ts:1']), result('cors-rule', ['c/a.ts:2'], ['c/a.ts:5'])],
      baseline.inventory,
      true,
    ),
    [],
  );
  assert.deepEqual(inventoryChanges([result('cors-rule', ['c/a.ts:2'])], baseline.inventory, false), [
    'INVENTORY cors-rule: baseline clean case c/a.ts:5 is gone.',
  ]);
  assert.equal(inventoryFile(baseline, 'cors-rule'), fragment);
  assert.equal(inventoryFile(baseline, 'perf-rule'), sharedFile);
  assert.equal(
    inventoryFile(baseline, 'new-rule'),
    `a new fragment ${path.join(directory, 'known-failures.d', '<change>.json')}`,
  );
});

test('a missing known-failures.d directory adds nothing', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-baseline-');
  const sharedFile = path.join(directory, 'known-failures.json');
  writeJson(sharedFile, { failures: ['FP perf-rule p/a.ts:3'], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });

  assert.deepEqual([...readBaseline(sharedFile).failures], ['FP perf-rule p/a.ts:3']);
});

test('a rule inventory or known failure defined in two known-failures files is rejected', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-baseline-');
  const sharedFile = path.join(directory, 'known-failures.json');
  writeJson(sharedFile, { failures: ['MISS perf-rule p/a.ts:1'], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });
  writeJson(path.join(directory, 'known-failures.d', 'a.json'), {
    failures: [],
    inventory: { 'perf-rule': cases([]) },
  });
  assert.throws(
    () => readBaseline(sharedFile),
    /The inventory of perf-rule is defined in both .*known-failures\.json and .*a\.json\./,
  );

  writeJson(path.join(directory, 'known-failures.d', 'a.json'), {
    failures: ['MISS perf-rule p/a.ts:1'],
    inventory: {},
  });
  assert.throws(() => readBaseline(sharedFile), /Known failure "MISS perf-rule p\/a\.ts:1" is defined in both/);
});
