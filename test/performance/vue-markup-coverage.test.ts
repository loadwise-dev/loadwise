import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { mayHavePerfMarkup } from '../../lib/accessibility/frontend-detect.js';
import { scanMarkupFiles } from '../../lib/accessibility/markup-files.js';
import { checkCode } from '../../lib/performance/cli/cli-scan.js';
import {
  accessibilityCommand,
  performanceCommand,
  reliabilityCommand,
} from '../../lib/performance/analysis/source-pillars.js';
import { scanVueTracking } from '../../lib/performance/frontend/template-tracking.js';
import { attachSiteFixes, loadBuilders } from '../../lib/performance/site-fix.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

test('Vue inventory failure keeps the shared security report available', async (context) => {
  const root = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, types: [] }, files: ['index.ts'] }),
    'index.ts': 'export const version = 1;\n',
    'Component.vue': '<template><p>Example</p></template>',
  });
  execFileSync('git', ['init', '--quiet'], { cwd: root, windowsHide: true });
  execFileSync('git', ['-c', 'core.autocrlf=false', 'add', '.'], { cwd: root, windowsHide: true });
  const component = path.join(root, 'Component.vue');
  const lstat = fs.lstatSync;
  context.mock.method(fs, 'lstatSync', (...args: Parameters<typeof lstat>) => {
    if (args[0] === component) throw new Error('fixture cannot inspect Vue file');
    return lstat(...args);
  });
  const print = context.mock.method(console, 'log', () => undefined);
  context.mock.method(console, 'error', () => undefined);

  assert.equal(await checkCode(['-p', root, '--with', 'sec', '--json']), 2);
  const { performance, security } = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
  assert.equal(performance.code, 2);
  const performanceReport = JSON.parse(performance.stdout);
  assert.equal(performanceReport.scannedFiles, 1);
  assert.match(performanceReport.skippedFiles[0].reason, /fixture cannot inspect Vue file/);
  assert.equal(security.code, 2);
  const securityReport = JSON.parse(security.stdout);
  assert.equal(securityReport.scannedFiles, 1);
  assert.equal(path.basename(securityReport.skippedFiles[0].file), 'Component.vue');
  assert.match(securityReport.skippedFiles[0].reason, /could not be read during raw HTML template analysis/);
});

test('Vue reads both ordinary files and files at the size limit, and skips larger files', (context) => {
  const root = optedInProject(context, {
    'Small.vue': '<template/>',
    'Limit.vue': '<template/>',
    'Oversized.VUE': '<template/>',
  });
  const ordinary = path.join(root, 'Small.vue');
  const limit = path.join(root, 'Limit.vue');
  const oversized = path.join(root, 'Oversized.VUE');
  fs.truncateSync(limit, 1 << 20);
  fs.truncateSync(oversized, (1 << 20) + 1);
  const analyzed: string[] = [];
  const report = scanMarkupFiles({
    roots: [],
    explicitFiles: [ordinary, limit, oversized],
    analyze(file) {
      analyzed.push(path.basename(file));
      return { findings: [] };
    },
    checker: 'performance',
  });
  assert.deepEqual(analyzed, ['Small.vue', 'Limit.vue']);
  assert.equal(report.scannedFiles, 2);
  assert.equal(report.skippedFiles?.length, 1);
  assert.match(report.skippedFiles?.[0].file ?? '', /Oversized\.VUE$/);
  assert.match(report.skippedFiles?.[0].reason ?? '', /Vue source exceeds the 1 MiB size limit/);
});

test('the Svelte markup pass records errors from the checked component reader', (context) => {
  const root = optedInProject(context, { 'Page.svelte': '<p>Hello</p>' });
  const file = path.join(root, 'Page.svelte');
  const open = fs.openSync;
  context.mock.method(fs, 'openSync', (...args: Parameters<typeof open>) => {
    if (args[0] === file) throw new Error('fixture cannot inspect Svelte file');
    return open(...args);
  });
  const report = scanMarkupFiles({ roots: [], explicitFiles: [file], checker: 'performance' });
  assert.equal(report.scannedFiles, 0);
  assert.match(report.skippedFiles?.[0]?.reason ?? '', /fixture cannot inspect Svelte file/);
});

test('explicit markup limits Accessibility without dropping the configured shared Security scan', async (context) => {
  const root = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true, types: [] }, files: ['index.ts'] }),
    'index.ts': 'export const generateInviteCode = () => Math.random().toString(16).substring(2, 10);\n',
    Dockerfile: 'FROM node:latest\nUSER node\n',
    'Page.vue': '<template><p>Example</p></template>',
    'Other.vue': '<template><img src="preview.png" /></template>',
  });
  const print = context.mock.method(console, 'log', () => undefined);
  context.mock.method(console, 'error', () => undefined);
  const cwd = process.cwd();
  try {
    process.chdir(root);
    assert.equal(await checkCode(['Page.vue', '--with', 'sec', '--json'], undefined, {}, accessibilityCommand), 1);
    assert.equal(await checkCode(['Page.vue', '--with', 'sec', '--json']), 2);
  } finally {
    process.chdir(cwd);
  }
  const a11yReport = JSON.parse(String(print.mock.calls.at(-2)?.arguments[0]));
  const { accessibility, security } = a11yReport;
  assert.equal(accessibility.code, 0);
  assert.deepEqual(JSON.parse(accessibility.stdout).findings, []);
  assert.equal(security.code, 1);
  assert.deepEqual(
    JSON.parse(security.stdout)
      .findings.map(({ ruleId }: { ruleId: string }) => ruleId)
      .sort(),
    ['dockerfile-unpinned-base-image', 'insecure-random-for-secret'],
  );
  const perfReport = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
  assert.equal(perfReport.security.code, 2);
  const scopedSecurity = JSON.parse(perfReport.security.stdout);
  assert.deepEqual(scopedSecurity.findings, []);
  assert.match(scopedSecurity.skippedFiles[0].reason, /only explicit markup files/i);
});

for (const [primary, withCommands, configured] of [
  [performanceCommand, 'sec', false],
  [reliabilityCommand, 'perf,sec', true],
  [reliabilityCommand, 'a11y,sec', true],
  [accessibilityCommand, 'sec', false],
] as const) {
  test(`markup-only ${primary.command} with ${withCommands} accounts for omitted Security checks (${configured ? 'configured' : 'configless'})`, async (context) => {
    const root = optedInProject(context, {
      'Page.vue': '<template><p>Hello</p></template>',
      'index.ts': 'export const version = 1;\n',
      Dockerfile: 'FROM node:latest\nUSER node\n',
      ...(configured && {
        'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, files: ['index.ts'] }),
      }),
    });
    const print = context.mock.method(console, 'log', () => undefined);
    context.mock.method(console, 'error', () => undefined);
    const cwd = process.cwd();
    let code: number;
    try {
      process.chdir(root);
      code = await checkCode(['Page.vue', '--with', withCommands, '--json'], undefined, {}, primary);
    } finally {
      process.chdir(cwd);
    }
    const { security } = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
    assert.equal(security.code, 2);
    assert.equal(code, 2);
    const report = JSON.parse(security.stdout);
    assert.equal(report.scannedFiles, 0);
    assert.deepEqual(report.findings, []);
    assert.equal(report.skippedFiles?.length, 1);
    assert.match(report.skippedFiles[0].reason, /only explicit markup files/i);
  });
}

test('Security reports named source coverage and is omitted when not selected', async (context) => {
  const root = optedInProject(context, {
    'Page.vue': '<template><p>Hello</p></template>',
    'index.ts': 'export const version = 1;\n',
    Dockerfile: 'FROM node:latest\nUSER node\n',
  });
  const print = context.mock.method(console, 'log', () => undefined);
  context.mock.method(console, 'error', () => undefined);
  const cwd = process.cwd();
  try {
    process.chdir(root);
    assert.equal(await checkCode(['Page.vue', '--with', 'rel', '--json']), 0);
    assert.equal(await checkCode(['Page.vue', 'index.ts', '--with', 'sec', '--json']), 0);
  } finally {
    process.chdir(cwd);
  }
  assert.equal(JSON.parse(String(print.mock.calls.at(-2)?.arguments[0])).security, undefined);
  const { security } = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
  assert.equal(security.code, 0);
  const report = JSON.parse(security.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(report.findings, []);
  assert.equal(report.skippedFiles, undefined);
});

test('configured Vue-only projects still inspect the markup selected by their scope', async (context) => {
  const source = '<template><div v-for="row in rows"></div></template>';
  for (const config of [{ files: [] }, { compilerOptions: { allowJs: true }, include: ['src/**/*'] }]) {
    const root = optedInProject(context, { 'tsconfig.json': JSON.stringify(config), 'Page.vue': source });
    const print = context.mock.method(console, 'log', () => undefined);
    assert.equal(await checkCode(['-p', root, '--json']), 1);
    const report = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
    assert.equal(report.scannedFiles, 1);
    assert.deepEqual(
      report.findings.map(({ ruleId }: { ruleId: string }) => ruleId),
      ['vue-v-for-missing-key'],
    );
    print.mock.restore();
  }

  const excluded = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { allowJs: true }, include: ['src/**/*'] }),
    'loadwise.config.json': JSON.stringify({ ignore: ['Page.vue'] }),
    'Page.vue': source,
  });
  await assert.rejects(checkCode(['-p', excluded, '--json']), /No inputs were found/);

  const invalid = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { strict: 'invalid' }, files: [] }),
    'Page.vue': source,
  });
  await assert.rejects(checkCode(['-p', invalid, '--json']), /strict.*boolean/);
});

test('standalone and unified perf scan Svelte and HTML without a source config', (context) => {
  for (const [file, source, ruleId] of [
    ['Page.svelte', '{#each rows as row}<input value={row.name} />{/each}', 'svelte-each-missing-key'],
    ['index.html', '<html><head><script src="/fixture.js"></script></head></html>', 'frontend-render-blocking-script'],
  ]) {
    const root = optedInProject(context, { [file]: source });
    const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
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

test('SvelteKit HTML shell detection and scanning resolve candidates under the project root', async (context) => {
  const script = '<html><head><script src="/fixture.js"></script></head></html>';
  const unrelated = optedInProject(context, { 'src/README.md': '# Unrelated source folder' });
  const unrelatedSource = path.join(unrelated, 'src');
  const root = optedInProject(context, { 'app.html': script, 'src/app.html': script });
  const bare = optedInProject(context, { 'app.html': script });
  const cwd = process.cwd();
  const print = context.mock.method(console, 'log', () => undefined);
  try {
    process.chdir(unrelatedSource);
    assert.equal(await checkCode(['-p', root, '--json']), 1);
    const report = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
    assert.equal(report.scannedFiles, 1);
    assert.equal(report.findings[0].ruleId, 'frontend-render-blocking-script');
    assert.match(report.findings[0].file, /\/src\/app\.html$/);
    assert.equal(mayHavePerfMarkup(bare), false);
  } finally {
    process.chdir(cwd);
  }
});

test('Vue fix previews omit a file that has grown past the scan limit', async (context) => {
  const source = '<template><div v-for="row in rows" :id="row.id"></div></template>';
  const root = optedInProject(context, { 'Page.vue': source });
  const file = path.join(root, 'Page.vue');
  const { findings } = scanVueTracking(file, source);
  assert.equal(findings.length, 1);
  const unchanged = { ...findings[0] };
  const oversized = { ...findings[0] };
  await loadBuilders();
  attachSiteFixes([unchanged]);
  assert.ok(unchanged.fix);
  fs.truncateSync(file, (1 << 20) + 1);
  attachSiteFixes([oversized]);
  assert.equal(Boolean(oversized.fix), false);
});

test('a combined run gives the perf fix command only the Vue templates among its markup files', async (context) => {
  const root = optedInProject(context, {
    'Component.vue': '<template>\n<div v-for="(row, index) in rows" :id="row.uid">{{ row.text }}</div>\n</template>\n',
    'page.html': '<button></button>',
  });
  const print = context.mock.method(console, 'log', () => undefined);
  context.mock.method(console, 'error', () => undefined);
  const cwd = process.cwd();
  try {
    process.chdir(root);
    await checkCode(
      ['Component.vue', 'page.html', '--with', 'perf', '--include-contextual'],
      undefined,
      {},
      accessibilityCommand,
    );
  } finally {
    process.chdir(cwd);
  }
  const { performance } = JSON.parse(String(print.mock.calls.at(-1)?.arguments[0]));
  assert.match(performance.stdout, /npx loadwise perf --engine js Component\.vue --fix --only/);
  assert.doesNotMatch(performance.stdout, /page\.html/);
});
