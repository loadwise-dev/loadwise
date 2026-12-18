import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadConfig, loadSettings } from '../../lib/shared/config.js';
import { GlobPattern } from '../../lib/shared/system/glob.js';
import { createProjectCheckerReader } from '../../lib/editor/project-policy.js';
import { rubyModelEvidenceRule } from '../../lib/performance/polyglot.js';
import { javaDesModeEvidenceRule } from '../../lib/security/polyglot.js';
import { configuredRuleIds, pillarNames } from '../../lib/shared/reporting/pillar-rules.js';
import type { Finding } from '../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { JsonFileMap } from '../types/project-files.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';
import { showReviewFirst } from './show-review-first.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';

showUnprovenRulesInChildren();

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['**/*.ts'] });
const perfRules = ['array-repeated-membership', 'array-repeated-find', 'reduce-copy-accumulator'];
const placement = { placement: [{ suffix: '.ts', under: ['lib'] }] };
const localRuleId = 'project-example--no-legacy';
const rulePackName = 'config/team.loadwise-rules.json';

function project(context: TestContext, files: JsonFileMap) {
  const root = tempDirectory(context, 'loadwise-config-');
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), typeof text === 'string' ? text : JSON.stringify(text));
  }
  return root;
}

function loadwise(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...showReviewFirst([...args])], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('explicit config inheritance preserves each policy base and selects the nearest settings', async (context) => {
  const root = project(context, {
    '.git/HEAD': 'ref: refs/heads/main\n',
    'policy/shared.jsonc': `{ // Shared by packages
      "checkers": ["maint"],
      "ignore": ["../apps/web/ignored/**"],
      "rules": { "large-class": { "level": "warn", "options": { "maxMethods": 3 } } },
      "overrides": [{ "files": ["../apps/web/src/**"], "rules": { "array-repeated-find": "off" } }],
      "rulePacks": ["team.loadwise-rules.json"]
    }`,
    'policy/team.loadwise-rules.json': {
      version: 1,
      namespace: 'example',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    },
    'apps/web/loadwise.config.json': {
      extends: '../../policy/shared.jsonc',
      ignore: ['private/**'],
      rules: {
        'large-class': { level: 'error', options: { maxLines: 50 } },
        'array-repeated-find': 'warn',
        [localRuleId]: 'error',
      },
      overrides: [{ files: ['legacy/**'], rules: { [localRuleId]: 'off' } }],
    },
  });
  const web = path.join(root, 'apps', 'web');
  const settings = loadSettings({ directory: web });
  assert.deepEqual(settings.checkers, ['maint']);
  assert.deepEqual(settings.ruleOptions('large-class'), { maxMethods: 3, maxLines: 50 });
  assert.equal(settings.isIgnored?.(web, 'ignored/generated.ts'), true);
  assert.equal(settings.isIgnored?.(web, 'private/generated.ts'), true);
  assert.equal(settings.isIgnored?.(web, 'src/generated.ts'), false);
  assert.equal(settings.isRuleEnabled('array-repeated-find', web, 'src/index.ts'), true);
  assert.equal(settings.isRuleEnabled(localRuleId, web, 'legacy/index.ts'), false);
  assert.equal(settings.declarativeRules?.[0].ruleId, localRuleId);
  assert.deepEqual(await createProjectCheckerReader(web)(new AbortController().signal), ['maint']);

  fs.copyFileSync(path.join(root, 'policy/team.loadwise-rules.json'), path.join(web, 'duplicate.loadwise-rules.json'));
  fs.writeFileSync(
    path.join(web, 'loadwise.config.json'),
    JSON.stringify({
      extends: '../../policy/shared.jsonc',
      rulePacks: ['duplicate.loadwise-rules.json'],
    }),
  );
  assert.throws(() => loadSettings({ directory: web }), /duplicate inherited rule ID/);
});

test('explicit config inheritance refuses destinations it cannot safely resolve', async (context) => {
  const root = project(context, {
    'policy/one.json': { extends: 'two.json' },
    'policy/two.json': { extends: './one.json' },
    'policy/remote.json': { extends: 'https://example.invalid/policy.json' },
    'policy/missing.json': { extends: './not-present.json' },
    'app/loadwise.config.json': { extends: '../policy/simple.json' },
    'policy/simple.json': { checkers: ['sec'] },
  });
  const settings = (filename: string) =>
    loadSettings({ directory: root, explicit: path.join(root, 'policy', filename) });
  assert.throws(() => settings('one.json'), /Circular config inheritance/);
  assert.throws(() => settings('remote.json'), /relative local configuration file/);
  assert.throws(() => settings('missing.json'), /Cannot find config file .*not-present/);
  const workspace = path.join(root, 'app');
  const read = createProjectCheckerReader(workspace);
  assert.deepEqual(loadConfig({ directory: workspace })?.config.checkers, ['sec']);
  assert.throws(() => loadConfig({ directory: workspace, editorDirectory: workspace }), /outside the editor project/);
  await assert.rejects(read(new AbortController().signal), /outside the editor project/);
  fs.mkdirSync(path.join(root, '.git'));
  assert.deepEqual(loadConfig({ directory: workspace, editorDirectory: workspace })?.config.checkers, ['sec']);
  const parent = path.join(root, 'policy', 'simple.json');
  fs.writeFileSync(parent, ' '.repeat(256 * 1024) + '{"checkers":["sec"]}');
  assert.throws(() => loadConfig({ directory: workspace, editorDirectory: workspace }), /exceeds the limit of 256 KiB/);
  await assert.rejects(read(new AbortController().signal), /exceeds the limit of 256 KiB/);
});

test('empty staged scopes validate ignored project rules against the covering config', async (context) => {
  const root = project(context, {
    'package.json': {},
    'tsconfig.json': tsconfig,
    'loadwise.config.json': { rulePacks: [rulePackName] },
    [rulePackName]: {
      version: 1,
      namespace: 'example',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    },
    'src/index.ts': 'export {};',
    'plain/package.json': {},
  });
  const init = spawnSync('git', ['init', '--quiet'], { cwd: root, encoding: 'utf8' });
  assert.equal(init.status, 0, init.stderr);
  const { checkCode } = await import('../../lib/performance/cli/cli-scan.js');
  const { main: checkSecurity } = await import('../../lib/security/cli.js');
  context.mock.method(console, 'log', () => {});
  for (const check of [checkCode, checkSecurity]) {
    const args = ['--staged', '--ignore', localRuleId, '-p'];
    assert.equal(await check([...args, path.join(root, 'src')]), 0);
    const configless = path.join(root, 'plain');
    await assert.rejects(check([...args, configless]), /Unknown source rule/);
    assert.equal(await check([...args, configless, '--loadwise-config', path.join(root, 'loadwise.config.json')]), 0);
  }
});

test('project rule packs produce stable unified, SARIF and baseline findings', (context) => {
  const root = project(context, {
    'package.json': {},
    'loadwise.config.json': { rulePacks: [rulePackName] },
    [rulePackName]: {
      version: 1,
      namespace: 'example',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    },
    'main.ts': "import 'legacy';\nimport 'ordinary';\nexport {};",
  });
  const args = ['check', '--only', 'maint'];
  const initial = loadwise(root, ...args, '--json');
  assert.equal(initial.code, 0, initial.stderr);
  const findings: Finding[] = JSON.parse(initial.stdout).maintainability.findings;
  const custom = findings.filter(({ ruleId }) => ruleId === localRuleId);
  assert.equal(custom.length, 1);
  assert.equal(custom[0].file, 'main.ts');
  assert.equal(custom[0].line, 1);
  assert.equal(custom[0].level, 'warn');
  assert.equal(custom[0].impactLevel, 'low');
  assert.ok(custom[0].id);

  const sarif = loadwise(root, ...args, '--format', 'sarif');
  assert.equal(sarif.code, 0, sarif.stderr);
  const sarifResults = JSON.parse(sarif.stdout).runs[0].results;
  assert.ok(sarifResults.some((result: { ruleId: string }) => result.ruleId === localRuleId));

  const written = loadwise(root, ...args, '--write-baseline', '--json');
  assert.equal(written.code, 0, written.stderr);
  const repeated = loadwise(root, ...args, '--baseline', '--json');
  assert.equal(repeated.code, 0, repeated.stderr);
  assert.deepEqual(JSON.parse(repeated.stdout).maintainability.findings, []);
});

test('explicit JSONC loads project rule packs alongside nested policy', (context) => {
  const maintainability = { boundaries: [{ from: 'src', disallow: ['legacy'] }] };
  const root = project(context, {
    'loadwise.config.json': { checkers: ['perf'] },
    'selected.jsonc':
      '/* Project policy */\n' +
      JSON.stringify({
        checkers: ['maint'],
        rulePacks: [rulePackName],
        rules: { [localRuleId]: 'warn' },
        maintainability,
      }),
    [rulePackName]: {
      version: 1,
      namespace: 'example',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    },
  });
  const settings = loadSettings({ directory: root, explicit: path.join(root, 'selected.jsonc') });
  assert.deepEqual(settings.checkers, ['maint']);
  assert.deepEqual(settings.maintainability, maintainability);
  assert.deepEqual(
    settings.declarativeRules?.map(({ ruleId }) => ruleId),
    [localRuleId],
  );
});

test('unified checks apply project rule levels, file overrides and CLI ignores', (context) => {
  const settings = {
    rulePacks: [rulePackName],
    rules: { [localRuleId]: 'error' },
    overrides: [{ files: ['migration/**'], rules: { [localRuleId]: 'off' } }],
  };
  const root = project(context, {
    'package.json': {},
    'loadwise.config.json': settings,
    [rulePackName]: {
      version: 1,
      namespace: 'example',
      rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
    },
    'migration/old.ts': "import 'legacy';",
    'src/active.ts': "import 'legacy';",
  });
  const args = ['check', '--only', 'maint', '--json', '--ignore', 'unreferenced-file'];
  const checked = loadwise(root, ...args);
  assert.equal(checked.code, 1, checked.stderr);
  const report: { maintainability: { findings: Finding[] } } = JSON.parse(checked.stdout);
  const custom = report.maintainability.findings.filter(({ ruleId }) => ruleId === localRuleId);
  assert.deepEqual(
    custom.map(({ file, level }) => [file, level]),
    [['src/active.ts', 'error']],
  );

  const ignored = loadwise(root, ...args, '--ignore', localRuleId);
  assert.equal(ignored.code, 0, ignored.stderr);
  const ignoredReport: typeof report = JSON.parse(ignored.stdout);
  assert.ok(ignoredReport.maintainability.findings.every(({ ruleId }) => ruleId !== localRuleId));

  const unknownId = 'project-example--typo';
  const unknown = loadwise(root, ...args, '--ignore', unknownId);
  assert.equal(unknown.code, 2);
  assert.match(unknown.stderr, /Unknown rule id: project-example--typo/);
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ ...settings, overrides: [{ files: ['migration/**'], rules: { [unknownId]: 'off' } }] }),
  );
  assert.throws(() => loadSettings({ directory: root }), /unknown rule id "project-example--typo" in overrides/);
});

test('project rule packs reject invalid syntax, colliding IDs, and paths outside the config', (context) => {
  const rule = { id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' };
  const root = project(context, {
    'loadwise.config.json': { rulePacks: [rulePackName] },
    [rulePackName]: { version: 1, namespace: 'example', rules: [{ ...rule, kind: 'executable-plugin' }] },
  });
  assert.throws(() => loadSettings({ directory: root }), /unsupported rule kind/i);
  fs.writeFileSync(path.join(root, rulePackName), '{"version": 1,');
  assert.throws(() => loadSettings({ directory: root }), /invalid JSON rule pack/i);
  fs.writeFileSync(
    path.join(root, rulePackName),
    JSON.stringify({ version: 1, namespace: 'example', rules: [rule, rule] }),
  );
  assert.throws(() => loadSettings({ directory: root }), /duplicate rule id/i);
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ rulePacks: ['../outside.loadwise-rules.json'] }),
  );
  assert.throws(() => loadSettings({ directory: root }), /within the config directory/i);
  const outside = tempDirectory(context, 'loadwise-outside-rule-pack-');
  const basename = 'team.loadwise-rules.json';
  fs.writeFileSync(path.join(outside, basename), JSON.stringify({ version: 1, namespace: 'example', rules: [rule] }));
  fs.symlinkSync(outside, path.join(root, 'linked'), 'junction');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rulePacks: ['linked/' + basename] }));
  assert.throws(() => loadSettings({ directory: root }), /within the config directory/i);
});

test('CLI project policy rejects a file that differs from the checked pack', (context) => {
  const pack = {
    version: 1,
    namespace: 'example',
    rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the current library.' }],
  };
  const root = project(context, {
    'loadwise.config.json': { rulePacks: [rulePackName] },
    [rulePackName]: pack,
    'other.json': pack,
  });
  const filename = fs.realpathSync(path.join(root, rulePackName));
  const open = fs.openSync;
  context.mock.method(fs, 'openSync', (...[file, ...options]: Parameters<typeof open>) =>
    open(file === filename ? path.join(root, 'other.json') : file, ...options),
  );
  assert.throws(() => loadSettings({ directory: root }), /rule pack changed while opening/i);
});

function perfRun(root: string, ...args: string[]) {
  const run = loadwise(root, 'perf', '-p', 'tsconfig.json', '--json', ...args);
  const findings = run.stdout ? JSON.parse(run.stdout).findings : [];
  return { ...run, findings, ruleIds: findings.map((finding: Finding) => finding.ruleId) };
}

// The fixtures are lone modules nothing imports, which unreferenced-file would report in every
// test.
const skipUnreferenced = ['--ignore', 'unreferenced-file'];

function maintFindings(root: string, ...args: string[]) {
  return JSON.parse(loadwise(root, 'maint', '.', '--json', ...skipUnreferenced, ...args).stdout).findings;
}

// Findings in the tests are relative to the config's folder, as they are for a checker run from the
// project root.
function applySettings(context: TestContext, config: object, findings: Finding[], ignore?: readonly string[]) {
  const directory = project(context, { 'loadwise.config.json': config });
  return loadSettings({ directory, ignore }).apply(findings, directory);
}

function findingsIn(...files: string[]): Finding[] {
  return files.map((file) => ({ file, ruleId: 'pg-query-in-loop', message: 'slow' }));
}

test('rules off drops a rule, warn keeps it without failing, error keeps it', (context) => {
  const base = { 'tsconfig.json': tsconfig, 'a.ts': slowSource };
  const off = project(context, { ...base, 'loadwise.config.json': { rules: { [perfRules[0]]: 'off' } } });
  assert.deepEqual(perfRun(off).ruleIds, perfRules.slice(1));

  const allWarn = Object.fromEntries(perfRules.map((id) => [id, 'warn']));
  const warnAll = project(context, { ...base, 'loadwise.config.json': { rules: allWarn } });
  const warned = perfRun(warnAll);
  assert.equal(warned.code, 0, warned.stderr);
  assert.equal(warned.ruleIds.length, 3);
  assert.match(loadwise(warnAll, 'perf', '-p', 'tsconfig.json').stdout, /3 finding\(s\) are warnings/);

  const objectForm = project(context, {
    ...base,
    'loadwise.config.json': { rules: { [perfRules[0]]: { level: 'off' } } },
  });
  assert.equal(perfRun(objectForm).ruleIds.includes(perfRules[0]), false);
});

test('error counts under --fail-on contract while plain findings do not', (context) => {
  const base = { 'tsconfig.json': tsconfig, 'a.ts': slowSource };
  const ordinary = perfRun(project(context, base), '--fail-on', 'contract');
  assert.equal(ordinary.code, 0, ordinary.stderr);
  const promoted = project(context, { ...base, 'loadwise.config.json': { rules: { [perfRules[1]]: 'error' } } });
  const enforced = perfRun(promoted, '--fail-on', 'contract');
  assert.equal(enforced.code, 1, enforced.stderr);
});

test('ignore excludes paths from every checker and overrides change rules for matching files', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'src/a.ts': slowSource,
    'generated/b.ts': slowSource,
    'src/legacy/c.ts': slowSource,
    'loadwise.config.json': {
      ignore: ['generated/**'],
      overrides: [{ files: ['src/legacy/**'], rules: { [perfRules[0]]: 'off' } }],
    },
  });
  const { findings } = perfRun(root);
  const idsIn = (file: string) =>
    findings.filter((finding: Finding) => finding.file === file).map((finding: Finding) => finding.ruleId);
  assert.equal(
    findings.some((finding: Finding) => finding.file?.startsWith('generated/')),
    false,
  );
  assert.deepEqual(idsIn('src/a.ts'), perfRules);
  assert.deepEqual(idsIn('src/legacy/c.ts'), perfRules.slice(1));
});

test('the ignore globs match folders, star, double star, question marks and braces', (context) => {
  const config = { ignore: ['generated', 'src/*.gen.ts', 'tools/**/x?.ts', 'lib/{a,b}/**'] };
  const kept = findingsIn('src/main.ts', 'src/deep/main.gen.ts', 'tools/x12.ts', 'lib/c/z.ts');
  const dropped = findingsIn('generated/a.ts', 'src/main.gen.ts', 'tools/x1.ts', 'tools/a/b/xy.ts', 'lib/a/z.ts');
  assert.deepEqual(applySettings(context, config, [...kept, ...dropped]), kept);
});

test('later overrides win and --ignore beats the config', (context) => {
  const config = {
    rules: { 'pg-query-in-loop': 'warn' },
    overrides: [
      { files: ['src/**'], rules: { 'pg-query-in-loop': 'error' } },
      { files: ['src/skip/**'], rules: { 'pg-query-in-loop': 'off' } },
    ],
  };
  const findings: Finding[] = [
    ...findingsIn('other.ts', 'src/a.ts', 'src/skip/b.ts'),
    { file: 'src/a.ts', ruleId: 'prisma-query-in-loop', message: 'slow' },
  ];
  const applied = applySettings(context, config, findings, ['prisma-query-in-loop']);
  assert.deepEqual(
    applied.map(({ file, level }) => [file, level]),
    [
      ['other.ts', 'warn'],
      ['src/a.ts', 'error'],
    ],
  );
});

test('check uses the config checkers unless --only or --skip is given', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': 'export const one = 1;\n',
    'loadwise.config.json': { checkers: ['maint'] },
  });
  assert.match(
    loadwise(root).stdout,
    /^Checkers: maint\n\n== Maintainability ==\nMaintainability: 1 source file, 0 findings, 0 contract findings\./m,
  );
  assert.match(loadwise(root, '--only', 'perf').stdout, /^Checkers: perf\n\n== Performance ==/m);
  const skipped = loadwise(root, '--skip', 'maint').stdout;
  assert.match(skipped, /^Checkers: perf, rel, sec, a11y\n\n== Performance ==/m);
  assert.match(skipped, /0 findings\.\n\n== Reliability ==/);
  assert.doesNotMatch(skipped, /Maintainability/);
});

test('check --ignore reaches only the checker that owns the rule', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  const run = loadwise(root, 'check', '--ignore', 'array-repeated-find', '--ignore', 'folder-boundary', '--json');
  assert.equal(run.code, 1, run.stderr);
  const ids = JSON.parse(run.stdout).performance.findings.map((finding: Finding) => finding.ruleId);
  assert.deepEqual(ids, ['array-repeated-membership', 'reduce-copy-accumulator']);
});

test('--config names another file and a missing one exits 2', (context) => {
  const root = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource, 'other.json': { ignore: ['a.ts'] } });
  const run = loadwise(root, 'check', '--config', 'other.json', '--only', 'perf');
  assert.equal(run.code, 0, run.stderr);
  const missing = loadwise(root, 'check', '--config', 'nope.json');
  assert.equal(missing.code, 2);
  assert.match(missing.stderr, /Cannot find config file .*nope\.json/);
});

test('the performance section supplies the query policy and ignores unreferenced policy files', (context) => {
  const policy = { parallelReads: [{ from: '@app/reads', exports: ['fetchUser', 'fetchPosts'] }] };
  const source = [
    "import { fetchUser, fetchPosts } from '@app/reads';",
    'export async function load(id: string) {',
    '  const user = await fetchUser(id);',
    '  const posts = await fetchPosts(id);',
    '  return { user, posts };',
    '}',
    '',
  ].join('\n');
  const readsTsconfig = JSON.stringify({
    compilerOptions: {
      strict: true,
      module: 'esnext',
      moduleResolution: 'bundler',
      paths: { '@app/reads': ['./reads.ts'] },
    },
    include: ['**/*.ts'],
  });
  const reads = [
    'export async function fetchUser(id: string) { return { id }; }',
    'export async function fetchPosts(id: string) { return [id]; }',
    '',
  ].join('\n');
  const files = { 'tsconfig.json': readsTsconfig, 'reads.ts': reads, 'a.ts': source };
  const sectionIds = perfRun(project(context, { ...files, 'loadwise.config.json': { performance: policy } })).ruleIds;
  assert.ok(sectionIds.length > 0, 'the policy section produces a finding');
  assert.deepEqual(perfRun(project(context, { ...files, 'policy.json': policy })).ruleIds, []);

  const broken = project(context, { ...files, 'loadwise.config.json': { performance: { nope: 1 } } });
  assert.match(perfRun(broken).stderr, /Cannot load the "performance" section/);
});

test('the maintainability section supplies the policy and --config still wins', (context) => {
  const files = { 'src/a.ts': 'export const one = 1;\n', 'other/b.ts': 'export const two = 2;\n' };
  const sectioned = project(context, { ...files, 'loadwise.config.json': { maintainability: placement } });
  const sectionFindings = maintFindings(sectioned);
  assert.ok(sectionFindings.some((finding: Finding) => finding.ruleId === 'file-placement'));

  const both = project(context, {
    ...files,
    'policy.json': placement,
    'loadwise.config.json': { maintainability: { exclude: ['src'] } },
  });
  assert.deepEqual(maintFindings(both), []);
  assert.equal(maintFindings(both, '--config', 'policy.json').length, sectionFindings.length);
});

test('maint applies off, warn and --ignore to its findings', (context) => {
  const files = { 'src/a.ts': 'export const one = 1;\n', 'loadwise.config.json': { maintainability: placement } };
  assert.equal(loadwise(project(context, files), 'maint', '.', ...skipUnreferenced).code, 1);
  const warn = project(context, {
    ...files,
    'loadwise.config.json': { maintainability: placement, rules: { 'file-placement': 'warn' } },
  });
  const warned = loadwise(warn, 'maint', '.', ...skipUnreferenced);
  assert.equal(warned.code, 0, warned.stderr);
  assert.match(warned.stdout, /1 finding\(s\) are warnings/);
  const off = project(context, {
    ...files,
    'loadwise.config.json': { maintainability: placement, rules: { 'file-placement': 'off' } },
  });
  assert.match(loadwise(off, 'maint', '.', ...skipUnreferenced).stdout, /0 finding\(s\)/);
  const ignored = loadwise(project(context, files), 'maint', '.', '--ignore', 'file-placement', ...skipUnreferenced);
  assert.match(ignored.stdout, /0 finding\(s\)/);
});

test('invalid configuration exits 2 and names every bad key', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'a.ts': 'export const one = 1;\n',
    'loadwise.config.json': {
      colour: true,
      checkers: ['perf', 'lint'],
      ignore: [''],
      rules: { 'no-such-rule': 'off', 'pg-query-in-loop': 'loud', 'prisma-query-in-loop': { level: 'warn', depth: 2 } },
      overrides: [{ files: [], rules: {}, extra: 1 }],
      performance: [],
    },
  });
  const mentions = [
    '"colour"',
    '"lint"',
    'ignore must',
    '"no-such-rule"',
    'pg-query-in-loop needs a level',
    '"depth"',
    'overrides[0].files',
    '"extra"',
    'performance must',
  ];
  for (const args of [['check'], ['perf', '-p', 'tsconfig.json'], ['maint', '.']]) {
    const run = loadwise(root, ...args);
    assert.equal(run.code, 2, args.join(' '));
    for (const text of mentions)
      assert.ok(run.stderr.includes(text), `${args[0]} stderr mentions ${text}: ${run.stderr}`);
  }
  const broken = project(context, { 'loadwise.config.json': '{nope' });
  assert.match(loadwise(broken, 'check').stderr, /Invalid JSON in .*loadwise\.config\.json/);
  assert.equal(loadwise(project(context, { 'loadwise.config.json': '[]' }), 'check').code, 2);
  const unknownIgnore = loadwise(project(context, {}), 'check', '--ignore', 'no-such-rule');
  assert.equal(unknownIgnore.code, 2);
  assert.match(unknownIgnore.stderr, /Unknown rule id: no-such-rule/);
});

test('the shipped schema lists exactly the configurable rule ids and config keys', () => {
  const schemaFile = packagePath('schema/loadwise.config.schema.json');
  const schema = JSON.parse(fs.readFileSync(schemaFile, 'utf8'));
  const ruleIds = [...configuredRuleIds()].sort();
  for (const rules of [schema.properties.rules, schema.properties.overrides.items.properties.rules]) {
    const [builtIn, projectRule] = rules.propertyNames.anyOf;
    assert.deepEqual([...builtIn.enum].sort(), ruleIds);
    const projectPattern = new RegExp(projectRule.pattern);
    assert.match(localRuleId, projectPattern);
    assert.doesNotMatch('made-up-rule', projectPattern);
  }
  assert.deepEqual(schema.properties.checkers.items.enum, [...pillarNames]);
  assert.deepEqual(Object.keys(schema.properties).sort(), [
    '$schema',
    'accessibility',
    'checkers',
    'extends',
    'ignore',
    'maintainability',
    'overrides',
    'performance',
    'rulePacks',
    'rules',
    'security',
    'showUnprovenRules',
  ]);
});

test('the bundled standalone polyglot rules are configurable', () => {
  const configurable = configuredRuleIds();
  for (const pillar of ['performance', 'reliability', 'security']) {
    const directory = packagePath('polyglot', pillar, 'rules');
    for (const name of fs.readdirSync(directory).filter((entry) => entry.endsWith('.yml'))) {
      const rules = fs.readFileSync(path.join(directory, name), 'utf8');
      for (const [, id] of rules.matchAll(/^id:[ \t]+([\w-]+)[ \t]*\r?$/gm)) {
        if (id.startsWith('polyglot-parse-error-') || id === javaDesModeEvidenceRule || id === rubyModelEvidenceRule)
          continue;
        assert.ok(configurable.has(id), `${pillar}/${name} rule ${id} is missing from config`);
      }
    }
  }
});

test('the config schema enforces per-rule option keys matching ruleOptionSchemas', async () => {
  const { ruleOptionSchemas } = await import('../../lib/shared/config.js');
  const schemaFile = packagePath('schema/loadwise.config.schema.json');
  const schema = JSON.parse(fs.readFileSync(schemaFile, 'utf8'));

  for (const target of [schema.properties.rules, schema.properties.overrides.items.properties.rules]) {
    for (const [ruleId, spec] of Object.entries(ruleOptionSchemas)) {
      const ruleSchema = target.properties?.[ruleId];
      assert.ok(ruleSchema, `missing schema for ${ruleId}`);
      const objBranch = ruleSchema.oneOf[1];
      assert.deepEqual(Object.keys(objBranch.properties.options.properties).sort(), Object.keys(spec).sort());
      assert.equal(objBranch.properties.options.additionalProperties, false);
      if (ruleId === 'stray-console') {
        const allowed = objBranch.properties.options.properties.allowedMethods;
        assert.equal(allowed.type, 'array');
        assert.equal(allowed.items.type, 'string');
        assert.deepEqual(allowed.items.enum, spec.allowedMethods.values);
      }
    }
    // Optionless rules use additionalProperties, which must reject `options`.
    const optionlessObj = target.additionalProperties.oneOf[1];
    assert.equal('options' in optionlessObj.properties, false);
    assert.equal(optionlessObj.additionalProperties, false);
  }
});

test('console method allowances are deduplicated before resolving file policies', (context) => {
  const repeatedErrors = Array.from({ length: 4096 }, () => 'error');
  const directory = project(context, {
    'loadwise.config.json': {
      rules: { 'stray-console': { level: 'warn', options: { allowedMethods: [...repeatedErrors, 'warn'] } } },
      overrides: [
        {
          files: ['debug/**'],
          rules: { 'stray-console': { level: 'warn', options: { allowedMethods: ['debug', 'debug'] } } },
        },
        { files: ['strict/**'], rules: { 'stray-console': { level: 'warn', options: { allowedMethods: [] } } } },
      ],
    },
  });
  const settings = loadSettings({ directory });
  const methods = (file: string) => settings.ruleOptions('stray-console', file)?.allowedMethods;
  assert.deepEqual(methods('src/worker.ts'), ['error', 'warn']);
  assert.deepEqual(methods('debug/worker.ts'), ['debug']);
  assert.deepEqual(methods('strict/worker.ts'), []);
});

test('rule option lookup skips override globs for unrelated or optionless settings', (context) => {
  const directory = project(context, {
    'loadwise.config.json': {
      rules: { 'large-module': { level: 'warn', options: { maxLines: 200 } } },
      overrides: [
        { files: ['src/**'], rules: { 'stray-console': 'warn' } },
        { files: ['src/**'], rules: { 'long-parameter-list': { level: 'warn', options: { maxParams: 3 } } } },
        { files: ['src/**'], rules: { 'large-module': { level: 'warn', options: { maxLines: 100 } } } },
        { files: ['src/service.ts'], rules: { 'large-module': { level: 'warn', options: { maxLines: 80 } } } },
      ],
    },
  });
  const settings = loadSettings({ directory });
  const file = 'src/service.ts';
  const matches = context.mock.method(GlobPattern.prototype, 'test');
  const consoleOptions = settings.ruleOptions('stray-console', file);
  const consoleGlobs = matches.mock.callCount();
  const moduleOptions = settings.ruleOptions('large-module', file);
  const moduleGlobs = matches.mock.callCount() - consoleGlobs;
  matches.mock.restore();

  assert.equal(consoleOptions, undefined);
  assert.equal(consoleGlobs, 0);
  assert.deepEqual(moduleOptions, { maxLines: 80 });
  assert.equal(moduleGlobs, 2);
  const [finding] = settings.apply([{ ruleId: 'stray-console', file, message: 'Fixture' }], directory);
  assert.equal(finding.level, 'warn');
});

const duplicatedBody = `{
  const cleaned = input.trim();
  if (!cleaned || cleaned.length > 20) return fallback;
  const pieces = cleaned.split("-");
  return pieces.map(piece => piece.toLowerCase()).join("_");
}`;
const duplicatedFunction = (name: string) =>
  `export function ${name}(input: string, fallback: string) ${duplicatedBody}\n`;

test('maint leaves ignored files out of discovery, so they are not counted or compared', (context) => {
  const files = {
    'src/a.ts': duplicatedFunction('one'),
    'copy/b.ts': duplicatedFunction('two'),
    'src/c.ts': 'export const three = 3;\n',
  };
  const plain = JSON.parse(loadwise(project(context, files), 'maint', '.', '--json', ...skipUnreferenced).stdout);
  assert.ok(plain.findings.some((finding: Finding) => finding.ruleId === 'duplicate-implementation'));
  const ignored = project(context, { ...files, 'loadwise.config.json': { ignore: ['copy/**'] } });
  const report = JSON.parse(loadwise(ignored, 'maint', '.', '--json', ...skipUnreferenced).stdout);
  assert.deepEqual(report.findings, []);
  assert.equal(report.scannedFiles, plain.scannedFiles - 1);
});

test('perf leaves ignored files out of the scan, so they are not counted', (context) => {
  const base = { 'tsconfig.json': tsconfig, 'src/a.ts': slowSource, 'generated/b.ts': slowSource };
  const plain = JSON.parse(perfRun(project(context, base)).stdout);
  const ignored = project(context, { ...base, 'loadwise.config.json': { ignore: ['generated'] } });
  const report = JSON.parse(perfRun(ignored).stdout);
  assert.equal(report.scannedFiles, plain.scannedFiles - 1);
  assert.equal(
    report.findings.some((finding: Finding) => finding.file?.startsWith('generated/')),
    false,
  );
});

test('perf notes when the ignore globs leave no files to check', (context) => {
  const root = project(context, {
    'tsconfig.json': tsconfig,
    'src/a.ts': slowSource,
    'loadwise.config.json': { ignore: ['src'] },
  });
  const run = perfRun(root);
  assert.equal(run.code, 0, run.stderr);
  assert.deepEqual(run.findings, []);
  assert.match(
    run.stderr,
    /every source file matches "ignore" in .*loadwise\.config\.json; no files were left to check/,
  );
});

test('a repeated key in the config exits 2, including inside the performance section', (context) => {
  const text = '{"performance":{"parallelReads":[],"parallelReads":[]}}';
  const run = loadwise(project(context, { 'loadwise.config.json': text }), 'check');
  assert.equal(run.code, 2);
  assert.match(run.stderr, /Duplicate config key/);
});

test('ignore globs match a file scanned through a symlinked subdirectory by the name it was given', (context) => {
  const root = project(context, { 'loadwise.config.json': { ignore: ['alias/**'] }, 'actual/file.ts': '' });
  try {
    fs.symlinkSync(path.join(root, 'actual'), path.join(root, 'alias'), 'junction');
  } catch (error) {
    if (error instanceof Error && 'code' in error && error.code === 'EPERM')
      return context.skip('symlink creation is not permitted');
    throw error;
  }
  const settings = loadSettings({ directory: root });
  assert.equal(settings.isIgnored?.(root, 'alias/file.ts'), true);
  assert.equal(settings.isIgnored?.(root, 'actual/file.ts'), false);
  const findings: Finding[] = [{ ruleId: 'x', message: 'm', file: 'alias/file.ts' }];
  assert.deepEqual(settings.apply(findings, root), []);
});
