import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';

import {
  assertUniqueMarkers,
  detectionExitCode,
  inventoryChanges,
  markersInSource,
  parseArgs,
  pillarFindings,
  ratio,
} from '../../bench/detection/runner.js';
import { inventoryFile, readBaseline, readManifest } from '../../bench/detection/sources.js';
import { TEMPLATE_MARKER_EXTENSION } from '../../bench/detection/template-markers.js';
import { tempDirectory } from './temp-project.js';

test('detection metrics distinguish missing evidence from zero and perfect scores', () => {
  assert.equal(ratio(0, 0), null);
  assert.equal(ratio(0, 3), 0);
  assert.equal(ratio(3, 3), 1);
});

const locations = (project: string, file: string, source: string) =>
  markersInSource(project, file, source).map(({ kind, ruleId, line }) => `${kind} ${ruleId}:${line}`);

test('a full detection run fails on a known failure that now passes, a --rule run does not', () => {
  const fixed = ['MISS rule-x proj/a.ts:12'];
  const full = parseArgs(['--expected', 'baseline.json']);
  const filtered = parseArgs(['--rule', 'rule-x']);
  assert.equal(detectionExitCode([], [], fixed, full), 1);
  assert.equal(detectionExitCode([], [], fixed, filtered), 0);
  assert.equal(detectionExitCode([], [], [], full), 0);
  assert.equal(detectionExitCode(['FP rule-y proj/b.ts:3'], [], [], filtered), 1);
});

test('detection rejects skipped counts and files even when source counts match', () => {
  const findings = (skippedFiles?: number | unknown[]) =>
    pillarFindings('advisory-adm-zip-slip', 'perf', { performance: { scannedFiles: 1, skippedFiles, findings: [] } });
  for (const skipped of [1, [{ file: 'other.ts' }]]) {
    assert.throws(() => findings(skipped), /checker reported skipped files/);
  }
  for (const complete of [0, [], undefined]) assert.deepEqual(findings(complete), []);
});

test('detection checks incomplete coverage only for the requested checker', () => {
  const performance = { scannedFiles: 1, findings: [] };
  const incomplete = { status: 'incomplete', reason: 'no-source-config' } as const;
  const project = 'advisory-adm-zip-slip';
  assert.throws(
    () => pillarFindings(project, 'perf', { performance, _coverage: { performance: incomplete } }),
    /incomplete scan.*perf.*coverage/i,
  );
  assert.deepEqual(pillarFindings(project, 'perf', { performance, _coverage: { reliability: incomplete } }), []);
});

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

test('server template markers count only inside the engine comments', () => {
  const rule = 'template-raw-html-binding';
  assert.deepEqual(locations('demo', 'views/a.ejs', `<%- a %> <%# expect: ${rule} %>\n<p>clean: ${rule}</p>`), [
    `expect ${rule}:1`,
  ]);
  assert.deepEqual(locations('demo', 'views/a.hbs', `{{{a}}} {{!-- expect: ${rule} --}}\n{{t "clean: ${rule}"}}`), [
    `expect ${rule}:1`,
  ]);
  assert.deepEqual(locations('demo', 'views/a.njk', `{# clean-next: ${rule} #}\n{{ a }} expect: ${rule}`), [
    `clean ${rule}:2`,
  ]);
  assert.deepEqual(locations('demo', 'views/a.pug', `//- expect-next: ${rule}\np!= a\np //- clean: ${rule}`), [
    `expect ${rule}:2`,
  ]);
});

test('Handlebars benchmark markers skip escaped tags, quoted arguments and raw blocks', () => {
  const source = [
    '{{link "}} {{! expect: wrong-rule }}"}}',
    String.raw`\{{! clean: wrong-rule }}`,
    '{{{{literal}}}}{{!-- expect: wrong-rule --}}{{{{/literal}}}}',
    '{{~!-- expect-next: real-rule --~}}',
    '{{page}}',
  ].join('\n');
  assert.deepEqual(locations('demo', 'views/a.handlebars', source), ['expect real-rule:5']);
});

test('Nunjucks benchmark markers skip quoted tags and literal blocks', () => {
  const source = [
    '{{ label("}} {# expect: wrong-rule #}") }}',
    "{% set label = '%} {# clean: wrong-rule #}' %}",
    '{% raw %}{# expect: wrong-rule #}{% endraw %}',
    '{# clean-next: real-rule #}',
    '{{ page }}',
  ].join('\n');
  assert.deepEqual(locations('demo', 'views/a.njk', source), ['clean real-rule:5']);
});

test('benchmark marker discovery accepts mixed-case template extensions', () => {
  for (const [file, marker] of [
    ['views/a.EJS', '<%# expect: real-rule %>'],
    ['views/a.HbS', '{{! expect: real-rule }}'],
    ['views/a.NJK', '{# expect: real-rule #}'],
    ['views/a.PuG', '//- expect: real-rule'],
  ]) {
    assert.match(file, TEMPLATE_MARKER_EXTENSION);
    assert.deepEqual(locations('demo', file, marker), ['expect real-rule:1']);
  }
});

test('Pug benchmark fixtures keep literal-block marker lines in their existing grammar', () => {
  const source = 'script.\n  //- expect-next: real-rule\n  label = "case";\n  label = "//- clean: ignored";';
  assert.deepEqual(locations('demo', 'views/a.pug', source), ['expect real-rule:3']);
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
const rule = (ruleId: string, projects = [`detection-${ruleId}`], extra = {}) => ({
  ruleId,
  pillar: 'sec',
  projects,
  ...extra,
});
const cases = (expect: string[], clean: string[] = []) => ({ expect, clean });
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

test('detection manifests merge manifest.d fragments after the shared files, in sorted name order', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-manifest-');
  writeJson(path.join(directory, 'manifest.json'), { rules: [rule('perf-rule')] });
  writeJson(path.join(directory, 'manifest-sec.json'), { rules: [rule('sec-rule', ['a'], { highImpact: true })] });
  writeJson(path.join(directory, 'manifest.d', 'zod-coverage.json'), { rules: [rule('zod-rule')] });
  writeJson(path.join(directory, 'manifest.d', 'cors-coverage.json'), {
    description: 'CORS',
    rules: [rule('cors-rule'), rule('sec-rule', ['b'])],
  });

  assert.deepEqual(readManifest(directory), [
    rule('sec-rule', ['a', 'b'], { highImpact: true }),
    rule('perf-rule'),
    rule('cors-rule'),
    rule('zod-rule'),
  ]);
});

test('a manifest fragment may only add new projects to a rule with the same pillar and impact', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-manifest-');
  writeJson(path.join(directory, 'manifest-sec.json'), { rules: [rule('sec-rule', ['a'], { highImpact: true })] });
  const fragment = path.join(directory, 'manifest.d', 'more-sec.json');

  writeJson(fragment, { rules: [rule('sec-rule', ['b', 'a'])] });
  assert.throws(
    () => readManifest(directory),
    /Project a of detection rule sec-rule is defined in both .*manifest-sec\.json and .*more-sec\.json\./,
  );
  writeJson(fragment, { rules: [rule('sec-rule', ['b'], { highImpact: false })] });
  assert.throws(
    () => readManifest(directory),
    /Detection rule sec-rule in .*more-sec\.json differs in pillar or highImpact from .*manifest-sec\.json\./,
  );
  writeJson(fragment, { rules: [rule('sec-rule', ['b'], { pillar: 'rel' })] });
  assert.throws(() => readManifest(directory), /differs in pillar or highImpact/);
});

test('known-failures.d fragments add rules, extend existing inventories and the inventory check reads them', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-baseline-');
  const sharedFile = path.join(directory, 'known-failures.json');
  const fragment = path.join(directory, 'known-failures.d', 'cors-coverage.json');
  writeJson(sharedFile, { failures: ['FP perf-rule p/a.ts:3'], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });
  writeJson(fragment, {
    failures: ['MISS cors-rule c/a.ts:2'],
    inventory: { 'cors-rule': cases(['c/a.ts:2'], ['c/a.ts:5']), 'perf-rule': cases(['p/b.ts:1'], ['p/b.ts:4']) },
  });

  const baseline = readBaseline(sharedFile);
  assert.deepEqual([...baseline.failures], ['FP perf-rule p/a.ts:3', 'MISS cors-rule c/a.ts:2']);
  assert.deepEqual(baseline.inventory, {
    'perf-rule': cases(['p/a.ts:1', 'p/b.ts:1'], ['p/b.ts:4']),
    'cors-rule': cases(['c/a.ts:2'], ['c/a.ts:5']),
  });
  assert.equal(baseline.failureSources.get('MISS cors-rule c/a.ts:2'), fragment);
  assert.deepEqual(
    inventoryChanges(
      [result('perf-rule', ['p/a.ts:1', 'p/b.ts:1'], ['p/b.ts:4']), result('cors-rule', ['c/a.ts:2'], ['c/a.ts:5'])],
      baseline.inventory,
      true,
    ),
    [],
  );

  const changes = inventoryChanges(
    [result('perf-rule', ['p/b.ts:1', 'p/c.ts:1'], ['p/b.ts:4']), result('new-rule', ['n/a.ts:1'])],
    baseline.inventory,
    true,
  );
  const newFragment = `a fragment ${path.join(directory, 'known-failures.d', '<change>.json')}`;
  assert.deepEqual(
    changes.map((change) => [change.message, inventoryFile(baseline, change)]),
    [
      ['INVENTORY perf-rule: expect case p/c.ts:1 is not in the baseline.', newFragment],
      ['INVENTORY perf-rule: baseline expect case p/a.ts:1 is gone.', sharedFile],
      ['INVENTORY new-rule: not in the baseline inventory.', newFragment],
      ['INVENTORY cors-rule: in the baseline inventory but in no manifest.', fragment],
    ],
  );
  assert.equal(inventoryFile(baseline, { ruleId: 'perf-rule' }), `${sharedFile} and ${fragment}`);
  assert.equal(inventoryFile(baseline, { ruleId: 'perf-rule', location: 'p/b.ts:4' }), fragment);
});

test('a missing known-failures.d directory adds nothing', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-baseline-');
  const sharedFile = path.join(directory, 'known-failures.json');
  writeJson(sharedFile, { failures: ['FP perf-rule p/a.ts:3'], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });

  assert.deepEqual([...readBaseline(sharedFile).failures], ['FP perf-rule p/a.ts:3']);
});

test('an inventory case or known failure listed twice across known-failures files is rejected', (context) => {
  const directory = tempDirectory(context, 'loadwise-detection-baseline-');
  const sharedFile = path.join(directory, 'known-failures.json');
  const fragment = path.join(directory, 'known-failures.d', 'a.json');
  writeJson(sharedFile, { failures: ['MISS perf-rule p/a.ts:1'], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });

  writeJson(fragment, { failures: [], inventory: { 'perf-rule': cases(['p/a.ts:1']) } });
  assert.throws(
    () => readBaseline(sharedFile),
    /Inventory case p\/a\.ts:1 of perf-rule is defined in both .*known-failures\.json and .*a\.json\./,
  );
  writeJson(fragment, { failures: [], inventory: { 'perf-rule': cases([], ['p/a.ts:1']) } });
  assert.throws(() => readBaseline(sharedFile), /Inventory case p\/a\.ts:1 of perf-rule is defined in both/);
  writeJson(fragment, { failures: ['MISS perf-rule p/a.ts:1'], inventory: {} });
  assert.throws(() => readBaseline(sharedFile), /Known failure "MISS perf-rule p\/a\.ts:1" is defined in both/);
});

test('template marker discovery rejects an incomplete tag scan with the fixture location', () => {
  const files = {
    'views/page.hbs': [
      '{{! clean: template-raw-html-binding }}',
      '{{helper "unfinished',
      '{{! expect: template-raw-html-binding }}',
    ],
    'views/page.njk': [
      '{# clean: template-raw-html-binding #}',
      '{% set name = "unfinished',
      '{# expect: template-raw-html-binding #}',
    ],
  };
  for (const [file, lines] of Object.entries(files)) {
    assert.throws(() => markersInSource('templates', file, lines.join('\n')), {
      message: `templates/${file}:2: Unclosed or unsupported template tag while reading detection markers.`,
    });
  }
});
