import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../shared/temp-project.js';

test('unsupported Vue templates report incomplete security coverage only with raw HTML tokens', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['app.ts'] }),
    'app.ts': 'export const preview = "example";',
    'Preview.vue': '<template lang="pug">div(v-html="preview")</template>',
    'Plain.vue': '<template lang="pug">p Preview</template>',
  });
  const bin = path.resolve('dist/bin/loadwise.js');
  for (const args of [['sec'], ['check', '--only', 'perf,sec']]) {
    const run = spawnSync(process.execPath, [bin, ...args, '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.equal(run.status, 2, run.stderr);
    const result = JSON.parse(run.stdout);
    const report = result.security ?? result;
    assert.equal(report.skippedFiles.length, 1);
    assert.equal(path.basename(report.skippedFiles[0].file), 'Preview.vue');
    assert.match(report.skippedFiles[0].reason, /lang="pug"/);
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
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const scan = () => {
    const run = spawnSync(process.execPath, [bin, 'sec', '--json'], { cwd: root, encoding: 'utf8', windowsHide: true });
    assert.ok(run.stdout, run.stderr);
    return JSON.parse(run.stdout);
  };
  const enabled = scan();
  assert.equal(enabled.scannedFiles, 2);
  assert.equal(enabled.skippedFiles?.length, 1);
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ rules: { 'template-raw-html-binding': 'off', 'template-javascript-url': 'off' } }),
  );
  const disabled = scan();
  assert.equal(disabled.scannedFiles, 0);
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
  for (const args of [['sec'], ['check', '--only', 'perf,sec']]) {
    const run = spawnSync(process.execPath, [bin, ...args, '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
    const combined = args[0] === 'check';
    assert.equal(run.status, combined ? 2 : 0, run.stderr);
    const output = JSON.parse(run.stdout);
    const report = combined ? output.security : output;
    assert.deepEqual(report.skippedFiles ?? [], []);
    if (combined) assert.match(output.performance.skippedFiles[0].reason, /lang="pug"/);
  }
});
