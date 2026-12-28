import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

function perf(cwd: string, project: string) {
  return spawnSync(process.execPath, [bin, 'perf', '-p', project, '--json'], { cwd, encoding: 'utf8' });
}

test('configured Vue-only projects still inspect the markup selected by their scope', (context) => {
  const source = '<template><div v-for="row in rows"></div></template>';
  for (const config of [{ files: [] }, { compilerOptions: { allowJs: true }, include: ['src/**/*'] }]) {
    const root = optedInProject(context, { 'tsconfig.json': JSON.stringify(config), 'Page.vue': source });
    const result = perf(root, root);
    assert.equal(result.status, 1, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.deepEqual(
      report.findings.map(({ ruleId }: { ruleId: string }) => ruleId),
      ['vue-v-for-missing-key'],
    );
  }

  const excluded = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true }, include: ['src/**/*'] }),
    'loadwise.config.json': JSON.stringify({ ignore: ['Page.vue'] }),
    'Page.vue': source,
  });
  const nothing = perf(excluded, excluded);
  assert.equal(nothing.status, 2);
  assert.match(nothing.stderr, /No inputs were found/);

  const invalid = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { strict: 'invalid' }, files: [] }),
    'Page.vue': source,
  });
  const rejected = perf(invalid, invalid);
  assert.equal(rejected.status, 2);
  assert.match(rejected.stderr, /strict.*boolean/);
});

test('standalone and unified perf scan Svelte and HTML without a source config', (context) => {
  for (const [file, source, ruleId] of [
    ['Page.svelte', '{#each rows as row}<input value={row.name} />{/each}', 'svelte-each-missing-key'],
    ['index.html', '<html><head><script src="/fixture.js"></script></head></html>', 'frontend-render-blocking-script'],
  ]) {
    const root = optedInProject(context, { [file]: source });
    for (const args of [
      ['perf', '-p', '.'],
      ['check', '.', '--only', 'perf'],
      ['check', '.', '--only', 'perf,a11y'],
    ]) {
      const result = spawnSync(process.execPath, [bin, ...args, '--json'], {
        cwd: root,
        encoding: 'utf8',
      });
      assert.equal(result.status, 1, result.stderr);
      const output = JSON.parse(result.stdout);
      const report = args[0] === 'check' ? output.performance : output;
      assert.equal(report.scannedFiles, 1);
      assert.deepEqual(
        report.findings.map((finding: { ruleId: string }) => finding.ruleId),
        [ruleId],
      );
    }
  }
});

test('SvelteKit HTML shell detection and scanning resolve candidates under the project root', (context) => {
  const script = '<html><head><script src="/fixture.js"></script></head></html>';
  const unrelated = optedInProject(context, { 'src/README.md': '# Unrelated source folder' });
  const root = optedInProject(context, { 'app.html': script, 'src/app.html': script });
  const result = perf(path.join(unrelated, 'src'), root);
  assert.equal(result.status, 1, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.equal(report.findings[0].ruleId, 'frontend-render-blocking-script');
  assert.match(report.findings[0].file, /src\/app\.html$/);
});
