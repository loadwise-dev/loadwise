// Vue and Svelte `<script>` blocks reach the source rules through virtual scripts whose offsets match the component,
// so findings report component lines and columns and carry no automatic fix.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempProject } from '../temp-project.js';
import {
  ComponentScripts,
  extractComponentScript,
  isInComponentScript,
  recordSkippedComponent,
  toComponentFinding,
  usesComponentFramework,
} from '../../../lib/shared/analysis/component-scripts.js';
import { attachSiteFixes, loadBuilders } from '../../../lib/performance/site-fix.js';
import { createDeclarationPathReader } from '../../../lib/shared/analysis/declaration-path.js';
import type { Finding } from '../../../lib/shared/types.js';

const analyze =
  process.env.PERF_CHECK_TEST_NATIVE === '1'
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;

const config = JSON.stringify({
  compilerOptions: { target: 'ES2022', lib: ['ES2022', 'DOM', 'DOM.Iterable'], strict: false, types: [] },
  include: ['**/*.ts', '**/*.vue', '**/*.svelte'],
});

// The native engine lists components only for projects that depend on a component framework.
const manifest = JSON.stringify({ private: true, dependencies: { svelte: '^5.0.0', vue: '^3.5.0' } });

test('virtual component readers use the same path casing policy as root selection', (context) => {
  const root = tempProject(context, { 'Card.vue': '<script>const value = 1;</script>' });
  const component = path.join(root, 'Card.vue');
  const insensitive = new ComponentScripts([], (filename) => filename.toLowerCase());
  const sensitive = new ComponentScripts([], (filename) => filename);
  for (const scripts of [insensitive, sensitive]) {
    const { roots } = scripts.select(
      [component],
      () => true,
      () => true,
    );
    const [script] = roots;
    assert.match(scripts.read(script) ?? '', /const value = 1;/);
    const alternate = script.replace('Card.vue', 'card.vue');
    assert.equal(scripts.read(alternate), scripts === insensitive ? scripts.read(script) : undefined);
  }
});

const thrashing = `function equalize(cards: HTMLElement[]): void {
  for (const card of cards) {
    const height = card.offsetHeight;
    card.style.minHeight = \`\${height + 16}px\`;
  }
}`;

const vueGrid = `<template>
  <div v-for="card in cards" :key="card">{{ card }}</div>
</template>

<script setup lang="ts">
${thrashing}
</script>
`;

const svelteGrid = `<script module>
  export const gap = 16;
</script>

<script lang="ts">
  let { cards } = $props();
${thrashing}
</script>

<svelte:head><script src="https://example.test/analytics.js"></script></svelte:head>
<ul>{#each cards as card}<li>{card}</li>{/each}</ul>
`;

function scan(context: TestContext, files: Record<string, string>) {
  const root = tempProject(context, { 'tsconfig.json': config, 'package.json': manifest, ...files });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  const located = (finding: Finding) =>
    `${path.relative(root, path.resolve(finding.file ?? '')).replaceAll('\\', '/')}:${finding.line}:${finding.column}`;
  return { root, output, located };
}

test('blanking keeps every script offset and drops markup, external and foreign-language scripts', () => {
  const vue = `<template><p>{{ a }}</p></template>\r\n<script>\nexport default { name: 'A' };\n</script>\n<script setup lang="ts">\nconst a = 1;\n</script>\n<script src="./x.js"></script>\n<script type="text/x-template">const no = 1;</script>`;
  const extracted = extractComponentScript('A.vue', vue);
  assert.ok(extracted);
  assert.equal(extracted.extension, '.ts');
  // The empty export after the component text makes the script a module without moving any offset.
  assert.equal(extracted.text.slice(vue.length), '\nexport {};\n');
  const blanked = extracted.text.slice(0, vue.length);
  for (const code of ["export default { name: 'A' };", 'const a = 1;']) {
    assert.equal(blanked.indexOf(code), vue.indexOf(code));
  }
  assert.ok(!blanked.includes('const no'));
  assert.ok(!blanked.includes('template'));
  assert.equal(blanked.split('\n').length, vue.split('\n').length);
  assert.ok(blanked.includes('\r\n'));

  const svelte = extractComponentScript('Grid.svelte', svelteGrid);
  assert.ok(svelte);
  assert.ok(svelte.text.includes('export const gap = 16;'));
  assert.ok(svelte.text.includes('let { cards } = $props();'));
  assert.ok(!svelte.text.includes('analytics'));
  assert.equal(
    extractComponentScript('B.vue', '<script setup lang="tsx">\nconst a = <p />;\n</script>')?.extension,
    '.tsx',
  );
  assert.equal(extractComponentScript('C.vue', '<template><p /></template>'), undefined);
  assert.equal(extractComponentScript('D.vue', '<script lang="coffee">\na = 1\n</script>'), undefined);
});

test('a commented duplicate script cannot take the active script offsets', () => {
  const body = 'const count = 1;';
  const block = '<script>' + body + '</script>';
  const source = '<!-- ' + block + ' -->\r\n' + block;
  for (const file of ['Page.vue', 'Page.svelte']) {
    const extracted = extractComponentScript(file, source);
    assert.equal(extracted?.text.indexOf(body), source.lastIndexOf(body));
    assert.equal(isInComponentScript(file, source, source.indexOf(body)), false);
    assert.equal(isInComponentScript(file, source, source.lastIndexOf(body)), true);
  }
});

test('a script position is told apart from a template position', () => {
  assert.equal(isInComponentScript('Grid.vue', vueGrid, vueGrid.indexOf('card.offsetHeight')), true);
  assert.equal(isInComponentScript('Grid.vue', vueGrid, vueGrid.indexOf('v-for')), false);
  assert.equal(isInComponentScript('grid.ts', thrashing, 0), false);
});

test('component findings move to the component and lose any fix', () => {
  const finding: Finding = {
    ruleId: 'dom-layout-thrashing',
    message: 'm',
    file: '/app/Grid.vue.loadwise-script.ts',
    fix: { changes: [] },
    trace: [{ file: '/app/Grid.vue.loadwise-script.ts', line: 3, text: 'x' }],
  };
  toComponentFinding(finding, '/app/Grid.vue.loadwise-script.ts');
  assert.equal(finding.file, '/app/Grid.vue');
  assert.equal(finding.fix, undefined);
  assert.equal(finding.trace?.[0].file, '/app/Grid.vue');
  const plain: Finding = {
    ruleId: 'x',
    message: 'm',
    file: '/app/grid.ts',
    fix: { changes: [] },
    trace: [{ file: '/app/Grid.vue.loadwise-script.ts', line: 4, text: 'y' }],
    related: [null, { file: '/app/Row.svelte.loadwise-script.tsx', line: 7 }, { file: '/app/grid.ts' }],
  };
  toComponentFinding(plain, '/app/grid.ts');
  assert.ok(plain.fix);
  assert.equal(plain.trace?.[0].file, '/app/Grid.vue');
  assert.deepEqual(plain.related, [null, { file: '/app/Row.svelte', line: 7 }, { file: '/app/grid.ts' }]);
});

test('Vue and Svelte script findings report the component line and column', (context) => {
  const { output, located } = scan(context, { 'Grid.vue': vueGrid, 'Grid.svelte': svelteGrid, 'grid.ts': thrashing });
  const found = output.findings.filter(({ ruleId }) => ruleId === 'dom-layout-thrashing').map(located);
  const vueLine = vueGrid.split('\n').findIndex((line) => line.includes('card.offsetHeight')) + 1;
  const svelteLine = svelteGrid.split('\n').findIndex((line) => line.includes('card.offsetHeight')) + 1;
  const column = '    const height = '.length + 1;
  assert.deepEqual(found.sort(), [
    `Grid.svelte:${svelteLine}:${column}`,
    `Grid.vue:${vueLine}:${column}`,
    `grid.ts:3:${column}`,
  ]);
  // The markup pass counts components, so the source pass counts only grid.ts.
  assert.equal(output.scannedFiles, 1);
});

test('a component outside the config, or whose script does not parse, adds no findings', (context) => {
  const outside = JSON.stringify({ ...JSON.parse(config), include: ['**/*.ts', 'src/**/*.vue'] });
  const { output, located } = scan(context, {
    'src/Broken.vue': '<template><p /></template>\n<script setup lang="ts">\nconst = ;\n</script>\n',
    'src/Grid.vue': vueGrid,
    'other/Grid.vue': vueGrid,
    'tsconfig.json': outside,
    'main.ts': 'export {};',
  });
  assert.deepEqual(
    output.findings.map(located).map((location) => location.split(':')[0]),
    ['src/Grid.vue'],
  );
  assert.deepEqual(
    output.skippedFiles?.map(({ file }) => path.basename(file)),
    ['Broken.vue'],
  );
});

test('malformed component scripts keep the component location and syntax hints', (context) => {
  const { output } = scan(context, {
    'Binding.vue': '<script setup lang="ts">\nconst { return } = input;\n</script>',
    'Unclosed.svelte': '<script lang="ts">\nfunction read() {\n</script>',
    'main.ts': 'export {};',
  });
  const reasons = new Map(output.skippedFiles?.map(({ file, reason }) => [path.basename(file), reason]));
  assert.equal(reasons.size, 2);
  assert.match(reasons.get('Binding.vue') ?? '', /Binding\.vue\(2,16\).*TS1005.*reserved property name/);
  assert.match(reasons.get('Unclosed.svelte') ?? '', /TS1005.*opening delimiter at 2:17/);
});

test('a component script finding gets no automatic fix while the same code in a module does', async (context) => {
  const lookup = `interface Customer { id: string; name: string }
interface Order { customerId: string }
function names(visible: Order[], customers: Customer[]) {
  return visible.map((order) => customers.find((customer) => customer.id === order.customerId)?.name);
}
`;
  const { output } = scan(context, {
    'Lookup.vue': `<template><p /></template>\n<script setup lang="ts">\n${lookup}names([], []);\n</script>\n`,
    'lookup.ts': `${lookup}export { names };\n`,
  });
  const repeated = output.findings.filter(({ ruleId }) => ruleId === 'array-repeated-find');
  assert.deepEqual(repeated.map(({ file }) => path.basename(file ?? '')).sort(), ['Lookup.vue', 'lookup.ts']);
  await loadBuilders();
  attachSiteFixes(repeated);
  const fixed = Object.fromEntries(
    repeated.map((finding) => [path.basename(finding.file ?? ''), Boolean(finding.fix)]),
  );
  assert.deepEqual(fixed, { 'Lookup.vue': false, 'lookup.ts': true });
});

test('declaration paths name the code of a component script', (context) => {
  const root = tempProject(context, { 'Grid.vue': vueGrid });
  const file = path.join(root, 'Grid.vue');
  const line = vueGrid.split('\n').findIndex((text) => text.includes('card.offsetHeight')) + 1;
  const read = createDeclarationPathReader(new Map([[file, new Set([line, 2])]]));
  assert.deepEqual(read(file, line), ['equalize']);
  assert.deepEqual(read(file, 2), []);
  assert.ok(fs.existsSync(file));
});

test('Nuxt auto-imported onMounted counts as Vue, a local function of that name does not', (context) => {
  const nuxtFiles = {
    'node_modules/vue/package.json': '{"name":"vue","types":"index.d.ts"}',
    'node_modules/vue/index.d.ts': 'export declare function onMounted(callback: () => void): void;',
    '.nuxt/types/imports.d.ts':
      "export {};\ndeclare global {\n  const onMounted: typeof import('vue')['onMounted'];\n}\n",
  };
  const nuxtConfig = JSON.stringify({ ...JSON.parse(config), include: ['**/*.ts', '**/*.vue', '.nuxt/types/*.d.ts'] });
  const leak = `onMounted(() => {\n  window.addEventListener('resize', () => {});\n});\n`;
  const { output, located } = scan(context, {
    ...nuxtFiles,
    'tsconfig.json': nuxtConfig,
    'AutoImported.vue': `<script setup lang="ts">\n${leak}</script>\n`,
    'Explicit.vue': `<script setup lang="ts">\nimport { onMounted } from '#imports';\n${leak}</script>\n`,
    'Local.vue': `<script setup lang="ts">\nfunction onMounted(callback: () => void) { callback(); }\n${leak}</script>\n`,
  });
  const found = output.findings.filter(({ ruleId }) => ruleId === 'vue-watch-missing-cleanup').map(located);
  assert.deepEqual(found.map((location) => location.split(':')[0]).sort(), ['AutoImported.vue', 'Explicit.vue']);
});

test('a config that includes only components checks them instead of failing on no inputs', (context) => {
  const { output, located } = scan(context, {
    'tsconfig.json': JSON.stringify({ ...JSON.parse(config), include: ['**/*.vue'] }),
    'Grid.vue': vueGrid,
  });
  assert.deepEqual(
    output.findings
      .filter(({ ruleId }) => ruleId === 'dom-layout-thrashing')
      .map((finding) => located(finding).split(':')[0]),
    ['Grid.vue'],
  );
});

// The native engine leaves unresolved-package notes to the JS engine, for components and modules alike.
const jsEngineOnly = { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' && 'checks the JS engine' };

test('a component importing a package that is not installed is noted', jsEngineOnly, (context) => {
  const notes: string[] = [];
  context.mock.method(console, 'error', (message: unknown) => notes.push(String(message)));
  scan(context, {
    'Chart.vue': `<script setup lang="ts">\nimport { Pool } from 'pg';\nnew Pool();\n</script>\n`,
  });
  assert.ok(
    notes.some((note) => note.includes('pg is imported but not installed')),
    notes.join('\n'),
  );
});

test('a framework counts from optionalDependencies, and an oversized manifest counts as none', (context) => {
  const optional = tempProject(context, {
    'package.json': JSON.stringify({ optionalDependencies: { vue: '^3.5.0' } }),
  });
  assert.equal(usesComponentFramework(optional), true);
  const padding = ' '.repeat(1 << 20);
  const oversized = tempProject(context, { 'package.json': `{"dependencies":{"vue":"^3.5.0"}}${padding}` });
  assert.equal(usesComponentFramework(oversized, new Map([[path.dirname(oversized), false]])), false);
});

test('a skipped component note shows control characters in its name as placeholders', (context) => {
  const notes: string[] = [];
  context.mock.method(console, 'error', (message: unknown) => notes.push(String(message)));
  const skipped: { file: string; reason: string }[] = [];
  const escape = '\u001b';
  recordSkippedComponent(skipped, path.resolve(`Evil${escape}]0;owned.vue`), 'cannot parse');
  assert.equal(notes.length, 1);
  assert.ok(!notes[0].includes(escape), notes[0]);
  // The skipped-file list keeps the exact name for JSON output.
  assert.ok(skipped[0].file.includes(escape));
});
