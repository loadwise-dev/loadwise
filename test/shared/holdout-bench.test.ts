import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { pillarOfRule } from '../../lib/shared/rule-registry.js';
import { tempProject } from './temp-project.js';

function runHoldout(context: test.TestContext, incompleteSecurity = false, responseStatuses?: number[]) {
  const file = 'sample.ts';
  const text = 'const observed = true;\n';
  const digest = (input: string) => createHash('sha256').update(input).digest('hex');
  const manifest = JSON.stringify([
    {
      repository: 'owner/repository',
      commit: 'fixed-pin',
      path: file,
      file,
      sha256: digest(text),
      checks: [
        { rule: 'perf-rule', line: 1, anchor: 'const observed', expected: 1 },
        { rule: 'rel-rule', line: 1, anchor: 'const observed', expected: 1, checker: 'rel' },
        { rule: 'sec-rule', line: 1, anchor: 'const observed', expected: 1, checker: 'sec', purpose: 'regression' },
        { rule: 'a11y-rule', line: 1, anchor: 'const observed', expected: 1, checker: 'a11y' },
      ],
    },
    {
      repository: 'owner/repository',
      commit: 'fixed-pin',
      path: 'maint.ts',
      file: 'maint.ts',
      sha256: digest(text),
      checks: [
        { rule: 'maint-rule', line: 1, anchor: 'const observed', expected: 1, checker: 'maint', purpose: 'tuning' },
      ],
    },
  ]);
  const cacheBase = process.platform === 'win32' ? 'loadwise' : '.cache/loadwise';
  const root = tempProject(context, {
    'package.json': '{"type":"module"}',
    'dist/bench/holdout/runner.js': fs.readFileSync(packagePath('dist/bench/holdout/runner.js'), 'utf8'),
    'dist/lib/shared/package-root.js': fs.readFileSync(packagePath('dist/lib/shared/package-root.js'), 'utf8'),
    'bench/holdout/manifest.json': manifest,
    [`${cacheBase}/loadwise-heldout-upstream/${digest(manifest)}/${file}`]: text,
    [`${cacheBase}/loadwise-heldout-upstream/${digest(manifest)}/maint.ts`]: text,
    'dist/bin/loadwise.js': `
import fs from 'node:fs';
const [checker, target] = process.argv.slice(2);
const file = checker === 'maint' ? 'maint.ts' : target;
if (checker === 'maint' && (target !== '.' || fs.readdirSync(target).join() !== file)) process.exit(2);
const incomplete = checker === 'sec' && ${incompleteSecurity};
console.log(JSON.stringify({ scannedFiles: incomplete ? 0 : 1,
  skippedFiles: incomplete ? [{ file, reason: 'synthetic skip' }] : [],
  findings: [{ id: 'finding', ruleId: checker + '-rule', file, line: 1 }],
}));
if (incomplete) process.exitCode = 2;
`,
  });
  const args = [path.join(root, 'dist/bench/holdout/runner.js'), '--strict', '--json'];
  if (responseStatuses) {
    fs.unlinkSync(path.join(root, cacheBase, 'loadwise-heldout-upstream', digest(manifest), file));
    fs.writeFileSync(
      path.join(root, 'fetch.mjs'),
      `const statuses = ${JSON.stringify(responseStatuses)};
       globalThis.fetch = async () => {
         console.error('source request');
         return new Response(${JSON.stringify(text)}, { status: statuses.shift() ?? 500 });
       };`,
    );
    args.unshift('--import', './fetch.mjs');
    args.push('--fetch');
  }
  return spawnSync(process.execPath, args, {
    cwd: root,
    env: { ...process.env, HOME: root, TMPDIR: root, TEMP: root, TMP: root },
    encoding: 'utf8',
  });
}

test('an empty holdout cannot pass as zero successful checks', (context) => {
  const runner = 'dist/bench/holdout/runner.js';
  const root = tempProject(context, {
    'package.json': '{"type":"module"}',
    [runner]: fs.readFileSync(packagePath(runner), 'utf8'),
    'dist/lib/shared/package-root.js': fs.readFileSync(packagePath('dist/lib/shared/package-root.js'), 'utf8'),
    'bench/holdout/manifest.json': '[]',
  });
  const result = spawnSync(process.execPath, [path.join(root, runner), '--strict'], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 2);
  assert.match(result.stderr, /holdout manifest has no entries/i);
});

test('holdout downloads retry transient failures and stop immediately on missing sources', (context) => {
  const recovered = runHoldout(context, false, [503, 200]);
  assert.equal(recovered.status, 0, recovered.stderr);
  assert.equal(recovered.stderr.match(/source request/g)?.length, 2);
  const missing = runHoldout(context, false, [404]);
  assert.equal(missing.status, 2);
  assert.match(missing.stderr, /HTTP 404/);
  assert.equal(missing.stderr.match(/source request/g)?.length, 1);
});

test('the pinned holdout selects rules reported by each check’s selected checker', () => {
  const manifest: {
    file: string;
    checks?: { rule: string; checker?: 'perf' | 'rel' | 'sec' | 'maint' | 'a11y' }[];
  }[] = JSON.parse(fs.readFileSync(packagePath('bench/holdout/manifest.json'), 'utf8'));
  for (const entry of manifest) {
    for (const { rule, checker = 'perf' } of entry.checks ?? []) {
      const pillar = {
        perf: 'performance',
        rel: 'reliability',
        sec: 'security',
        maint: 'maintainability',
        a11y: 'accessibility',
      }[checker];
      assert.equal(pillarOfRule(rule), pillar, `${entry.file}: ${checker} does not report ${rule}`);
    }
  }
});

test('independent holdout checks use repositories outside the main corpus', () => {
  const corpus: { repos: { url: string }[] } = JSON.parse(
    fs.readFileSync(packagePath('bench/corpus/manifest.json'), 'utf8'),
  );
  const repositories = new Set(
    corpus.repos.map(({ url }) =>
      new URL(url).pathname
        .slice(1)
        .replace(/\.git$/, '')
        .toLowerCase(),
    ),
  );
  const manifest: { repository: string; checks?: { purpose?: string }[] }[] = JSON.parse(
    fs.readFileSync(packagePath('bench/holdout/manifest.json'), 'utf8'),
  );
  for (const { repository, checks } of manifest) {
    if (checks?.some(({ purpose = 'holdout' }) => purpose === 'holdout')) {
      assert.ok(!repositories.has(repository.toLowerCase()), `${repository} already belongs to the main corpus`);
    }
  }
});

test('holdout scans each reviewed checker', (context) => {
  const run = runHoldout(context);
  assert.equal(run.status, 0, run.stderr);
  const report = JSON.parse(run.stdout);
  assert.deepEqual(
    report.diagnostics.map(({ checker, verdict }: Record<string, string>) => [checker, verdict].join('/')).sort(),
    ['a11y/pass', 'maint/pass', 'perf/pass', 'rel/pass', 'sec/pass'],
  );
  assert.deepEqual(report.holdout, { checks: 3, passed: 3 });
});

test('holdout treats a partially scanned checker as incomplete', (context) => {
  const run = runHoldout(context, true);
  assert.equal(run.status, 2, run.stderr || run.stdout);
  const report = JSON.parse(run.stdout);
  assert.ok(
    report.coverage.some(
      ({ checker, coverage }: Record<string, string>) => checker === 'sec' && coverage === 'incomplete',
    ),
  );
  assert.ok(report.diagnostics.every(({ checker }: Record<string, string>) => checker !== 'sec'));
});
