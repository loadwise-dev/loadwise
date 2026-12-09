import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { scanProjectFiles } from '../../lib/security/files/index.js';
import { checkComponentMarkup } from '../../lib/security/files/component-markup.js';
import { tempProject } from '../shared/temp-project.js';

test('Vue and Svelte report actual raw template sinks without changing interpolation or sanitizer behavior', (context) => {
  const root = tempProject(context, {
    'Preview.vue': [
      "<script setup>import Purify from 'dompurify';</script>",
      '<template>',
      '  <div v-html="preview"></div>',
      '  <div v-html="Purify.sanitize(preview)"></div>',
      '  <div v-html="\'static notice\'"></div>',
      '  <div v-pre><span v-html="ignored"></span></div>',
      '  <div>{{ preview }}</div>',
      '  <!-- <div v-html="comment"></div> -->',
      '</template>',
    ].join('\n'),
    'Preview.svelte': [
      "<script>import Purify from 'dompurify';</script>",
      '<div>{@html preview}</div>',
      '<div>{@html Purify.sanitize(preview)}</div>',
      '<div>{@html "static notice"}</div>',
      '<div>{preview}</div>',
      '<!-- {@html comment} -->',
    ].join('\n'),
  });
  const report = scanProjectFiles([root]);
  const findings = report.findings.filter(({ ruleId }) => ruleId === 'template-raw-html-binding');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [2, 3],
  );
  assert.ok(findings.every(({ contextualReason, fix }) => contextualReason && !fix));
});

test('Vue Options API imports are module-local, while script setup exposes imports to the template', (context) => {
  const root = tempProject(context, {
    'Options.vue': [
      "<script>import Purify from 'dompurify';",
      'export default { data: () => ({ Purify: { sanitize: () => "preview" } }) };',
      '</script>',
      '<template><div v-html="Purify.sanitize(preview)"></div></template>',
    ].join('\n'),
    'Setup.vue': [
      "<script setup>import Purify from 'dompurify';</script>",
      '<template><div v-html="Purify.sanitize(preview)"></div></template>',
    ].join('\n'),
  });
  const report = scanProjectFiles([root]);
  assert.deepEqual(
    report.findings
      .filter(({ ruleId }) => ruleId === 'template-raw-html-binding')
      .map(({ file }) => path.basename(file ?? '')),
    ['Options.vue'],
  );
});

test('unsupported Vue templates report incomplete security coverage only with raw HTML tokens', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['app.ts'] }),
    'app.ts': 'export const preview = "example";',
    'Preview.vue': '<template lang="pug">div(v-html="preview")</template>',
    'Plain.vue': '<template lang="pug">p Preview</template>',
  });
  const bin = path.resolve('dist/bin/loadwise.js');
  for (const args of [['sec'], ['perf', '--with', 'sec']]) {
    const run = spawnSync(process.execPath, [bin, ...args, '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.equal(run.status, 2, run.stderr);
    const result = JSON.parse(run.stdout);
    if (result.security) assert.equal(result.security.code, 2);
    const report = result.security ? JSON.parse(result.security.stdout) : result;
    assert.equal(report.skippedFiles.length, 1);
    assert.equal(path.basename(report.skippedFiles[0].file), 'Preview.vue');
    assert.match(report.skippedFiles[0].reason, /lang="pug"/);
  }
});
test('template sanitizer bindings remain visible outside actual loop and slot scopes', (context) => {
  const root = tempProject(context, {
    'Preview.vue': [
      "<script setup>import Purify from 'dompurify';</script>",
      '<template>',
      '  <div v-for="item  in   items" v-html="Purify.sanitize(item)"></div>',
      '  <div v-for="Purify  of   items"><span v-html="Purify.sanitize(preview)"></span></div>',
      '  <Panel v-slot="{ item: Purify }"><span v-html="Purify.sanitize(preview)"></span></Panel>',
      '  <div v-html="Purify.sanitize(preview)"></div>',
      '  <div v-html="&quot;static notice&quot;"></div>',
      '  <div v-html="&#34;another notice&#x22;"></div>',
      '</template>',
    ].join('\n'),
    'Preview.svelte': [
      "<script>import Purify from 'dompurify';</script>",
      '{#each items as item (item.id)}{@html Purify.sanitize(item)}{/each}',
      '{#each (items as Preview[]) as Purify (key(Purify))}{@html Purify.sanitize(preview)}{:else}{@html Purify.sanitize(preview)}{/each}',
      '<Panel let:Purify>{@html Purify.sanitize(preview)}</Panel>',
      '<div>{@html Purify.sanitize(preview)}</div>',
      String.raw`{#each items as item (/\) as Purify (x)/.test(item))}{@html Purify.sanitize(item)}{/each}`,
    ].join('\n'),
  });
  const findings = scanProjectFiles([root]).findings.filter(({ ruleId }) => ruleId === 'template-raw-html-binding');
  assert.deepEqual(
    findings.map(({ file, line }) => [path.basename(file ?? ''), line]),
    [
      ['Preview.svelte', 3],
      ['Preview.svelte', 4],
      ['Preview.vue', 4],
      ['Preview.vue', 5],
    ],
  );
});

test('incomplete component coverage does not classify bindings against a partial import list', () => {
  const binding = '{@html Purify.sanitize(preview)}';
  const script = "<script>import Purify from 'dompurify';</script>";
  const branch = '{#if true}\n';
  const endBranch = '{/if}\n';
  const complete = checkComponentMarkup('Preview.svelte', `${binding}${branch}${endBranch}${script}`);
  assert.deepEqual(complete, { findings: [] });

  const depthBeyondLimit = 501;
  const nested = `${branch.repeat(depthBeyondLimit)}${endBranch.repeat(depthBeyondLimit)}`;
  const incomplete = checkComponentMarkup('Preview.svelte', `${binding}${nested}${script}`);
  assert.match(incomplete.skipReason ?? '', /processing budget/i);
  assert.deepEqual(incomplete.findings, []);
});

test('excessive element nesting leaves component coverage incomplete', () => {
  const depthBeyondLimit = 501;
  const nested = (markup: string) => '<div>\n'.repeat(depthBeyondLimit) + markup + '</div>\n'.repeat(depthBeyondLimit);
  for (const [file, markup] of [
    ['Preview.vue', `<template>${nested('<span v-html="notice"></span>')}</template>`],
    ['Preview.svelte', nested('<span>{@html notice}</span>')],
  ]) {
    const incomplete = checkComponentMarkup(file, markup);
    assert.match(incomplete.skipReason ?? '', /element nesting limit/i);
    assert.deepEqual(incomplete.findings, []);
  }
});

test('tracked components without other file checks are admitted only when a template rule is enabled', (context) => {
  const root = tempProject(context, {
    'Preview.vue': '<template lang="pug">div(v-html="preview")</template>',
    'Snippet.svelte': '<p>Preview</p>',
  });
  for (const args of [
    ['init', '--quiet'],
    ['add', 'Preview.vue', 'Snippet.svelte'],
  ]) {
    const run = spawnSync('git', ['-C', root, ...args], { encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
  }
  const disabled = scanProjectFiles([root], { shouldCheckMarkup: () => false, shouldCheckUrlBindings: () => false });
  assert.equal(disabled.scannedFiles, 0);
  assert.deepEqual(disabled.skippedFiles ?? [], []);
  const enabled = scanProjectFiles([root, root]);
  assert.equal(enabled.scannedFiles, 2);
  assert.equal(enabled.skippedFiles?.length, 1);
});

test('oversized components are reported when a component template check is enabled', (context) => {
  const oneMiB = 1 << 20;
  const largeText = ' '.repeat(oneMiB + 1);
  const root = tempProject(
    context,
    {
      'Large.vue': largeText,
      'Large.svelte': 'é'.repeat((oneMiB >> 1) + 1),
      'Large.html': largeText,
      'Small.vue': '<template><p>Preview</p></template>',
    },
    { isolate: false },
  );
  const enabled = scanProjectFiles([root, root]);
  assert.equal(enabled.scannedFiles, 1);
  assert.deepEqual(enabled.skippedFiles?.map(({ file }) => path.basename(file)).sort(), ['Large.svelte', 'Large.vue']);
  assert.ok(enabled.skippedFiles?.every(({ reason }) => reason.includes('1 MiB')));

  const disabled = scanProjectFiles([root], { shouldCheckMarkup: () => false, shouldCheckUrlBindings: () => false });
  assert.deepEqual(disabled.skippedFiles ?? [], []);
});

test('disabled raw HTML rule leaves unsupported template coverage out of direct and combined security reports', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['app.ts'] }),
    'app.ts': 'export const preview = "example";',
    'Preview.vue': '<template lang="pug">div(v-html="preview")</template>',
    'loadwise.config.json': JSON.stringify({
      overrides: [{ files: ['Preview.vue'], rules: { 'template-raw-html-binding': 'off' } }],
    }),
  });
  const bin = path.resolve('dist/bin/loadwise.js');
  for (const args of [['sec'], ['perf', '--with', 'sec']]) {
    const run = spawnSync(process.execPath, [bin, ...args, '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
    const combined = args[0] === 'perf';
    assert.equal(run.status, combined ? 2 : 0, run.stderr);
    const output = JSON.parse(run.stdout);
    const report = combined ? JSON.parse(output.security.stdout) : output;
    assert.deepEqual(report.skippedFiles ?? [], []);
    if (combined) {
      assert.equal(output.security.code, 0);
      assert.equal(output.performance.code, 2);
      const performance = JSON.parse(output.performance.stdout);
      assert.match(performance.skippedFiles[0].reason, /lang="pug"/);
    }
  }
});
