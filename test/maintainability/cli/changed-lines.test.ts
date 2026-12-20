import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { pathToFileURL } from 'node:url';
import { spawnSync } from 'node:child_process';
import { filterToChangedLines, readChangedRanges } from '../../../lib/maintainability/cli/changed-lines.js';
import { parseChangedRanges } from '../../../lib/shared/changed-lines.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import type { TestContext } from 'node:test';
import type { AstGrepPostinstall } from '../../types/polyglot-report.js';
import { parseReport } from '../../types/cli-report.js';
import type { Finding } from '../../../lib/shared/types.js';
import { loadPolicy } from '../../../lib/maintainability/project.js';
import { scanChangedFiles } from '../../../lib/maintainability/scan-changed.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const deepFunction = [
  'function label(values, mode) {',
  '  if (!values.length) {',
  '    return "none";',
  '  } else {',
  '    let text = "";',
  '    for (const value of values) {',
  '      if (mode === "loud") {',
  '        text += "?";',
  '        if (value > 0) text += "!";',
  '      }',
  '      text += ".";',
  '    }',
  '    return text;',
  '  }',
  '}',
  'function plain() {',
  '  return 1;',
  '}',
  'module.exports = { label, plain };',
].join('\n');

function git(root: string, ...args: string[]) {
  const result = spawnSync('git', ['-C', root, '-c', 'user.name=t', '-c', 'user.email=t@t', ...args], {
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  return result.stdout;
}

function tempRepo(context: TestContext) {
  const root = tempDirectory(context, 'maintainability-changed-');
  git(root, 'init', '-q');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction + '\n');
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'base');
  return root;
}

function run(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, 'maint', ...args], { cwd: root, encoding: 'utf8' });
}

test('parses added files, modified ranges and renames, and ignores deletions', () => {
  const diff = [
    'diff --git a/new.js b/new.js',
    'new file mode 100644',
    '--- /dev/null',
    '+++ b/new.js',
    '@@ -0,0 +1,3 @@',
    '+a',
    'diff --git a/old.js b/renamed.js',
    'similarity index 90%',
    'rename from old.js',
    'rename to renamed.js',
    '--- a/old.js',
    '+++ b/renamed.js',
    '@@ -2 +2 @@',
    '--- looks like a header but is a removed line',
    '+x',
    '@@ -10,2 +10,0 @@',
    '-gone',
    '-gone',
    '@@ -20,0 +21,2 @@',
    '+y',
    '+z',
  ].join('\n');
  const changes = parseChangedRanges(diff);
  assert.deepEqual(changes.get('new.js'), [[1, Infinity]]);
  assert.deepEqual(changes.get('renamed.js'), [
    [2, 2],
    [21, 22],
  ]);
  assert.equal(changes.has('old.js'), false);
});

test('keeps a function finding when a change falls inside the function, not on its anchor line', () => {
  const functionFinding: Finding = {
    file: 'a.js',
    line: 9,
    rangeStartLine: 1,
    rangeEndLine: 15,
    ruleId: 'deep-control-flow',
    message: 'deep',
  };
  const lineFinding: Finding = { file: 'a.js', line: 17, ruleId: 'query-mutates-state', message: 'query' };
  const findings = [functionFinding, lineFinding];
  assert.deepEqual(filterToChangedLines(findings, new Map([['a.js', [[3, 3]]]])), [functionFinding]);
  assert.deepEqual(filterToChangedLines(findings, new Map([['a.js', [[16, 18]]]])), [lineFinding]);
  assert.deepEqual(filterToChangedLines(findings, new Map([['a.js', [[40, 41]]]])), []);
  assert.deepEqual(filterToChangedLines(findings, new Map([['b.js', [[1, Infinity]]]])), []);
});

test('--staged reports a function finding for an edit inside it and exits 1', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('"none"', '"empty"') + '\n');
  git(root, 'add', 'app.js');
  const result = run(root, '--staged', '.');
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /^app\.js:\d+ \[deep-control-flow #[0-9a-f]+\]/m);
  assert.match(result.stdout, /^ {2}fix: {5}npx loadwise maint --staged --fix --only [0-9a-f]+$/m);
  assert.match(result.stdout, /^ {2}dismiss: \/\/ loadwise-reviewed deep-control-flow -- <reason>$/m);
  assert.match(result.stdout, /^1 new finding\(s\) in changed lines\. Apply fixes, then `git add`/m);
});

test('a function-level finding cannot expand a scoped edit to the rest of its function', (context) => {
  const root = tempRepo(context);
  const file = path.join(root, 'app.js');
  const edited = deepFunction.replace('"none"', '"empty"') + '\n';
  fs.writeFileSync(file, edited);
  git(root, 'add', 'app.js');
  for (const selection of [['--staged'], ['--changed-since', 'HEAD']]) {
    const scan = run(root, ...selection, '--json');
    const [finding] = parseReport(scan.stdout).findings;
    assert.equal(finding?.ruleId, 'deep-control-flow');
    assert.ok(finding.id && finding.fix);
    const targeted = run(root, ...selection, '--fix', '--only', finding.id, '--json');
    assert.equal(targeted.status, 2, targeted.stdout + targeted.stderr);
    assert.match(JSON.parse(targeted.stdout).failed[0].reason, /outside.*changed lines/);
    const unified = spawnSync(process.execPath, [bin, 'fix', '--only', 'maint', ...selection, '--id', finding.id], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(unified.status, 2, unified.stdout + unified.stderr);
    assert.match(unified.stderr, /outside.*changed lines/);
    assert.doesNotMatch(unified.stderr, /Unexpected Loadwise error|crash report/i);
    const automatic = run(root, ...selection, '--fix', '--yes');
    assert.equal(automatic.status, 2, automatic.stdout + automatic.stderr);
    assert.equal(fs.readFileSync(file, 'utf8'), edited);
    assert.equal(git(root, 'show', ':app.js'), edited);
  }
});

test('a staged maint fix defers a partially staged file and accepts a fully staged replacement', (context) => {
  const root = tempRepo(context);
  const file = path.join(root, 'new.js');
  const source = deepFunction + '\n';
  fs.writeFileSync(file, source);
  git(root, 'add', 'new.js');
  const [finding] = parseReport(run(root, '--staged', '--json').stdout).findings;
  assert.ok(finding?.id && finding.fix);
  const args = ['--staged', '--fix', '--only', finding.id, '--json'];
  const partial = source + '// pending\n';
  fs.writeFileSync(file, partial);
  const rejected = run(root, ...args);
  assert.equal(rejected.status, 2, rejected.stdout + rejected.stderr);
  assert.match(JSON.parse(rejected.stdout).failed[0].reason, /unstaged edits/);
  assert.equal(fs.readFileSync(file, 'utf8'), partial);
  fs.writeFileSync(file, source);
  const accepted = run(root, ...args);
  assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
  assert.deepEqual(JSON.parse(accepted.stdout).applied, [finding.id]);
  assert.notEqual(fs.readFileSync(file, 'utf8'), source);
  assert.equal(git(root, 'show', ':new.js'), source);
});

test('--staged ignores an edit outside the flagged function and prints nothing', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('return 1', 'return 2') + '\n');
  git(root, 'add', 'app.js');
  const result = run(root, '--staged', '.');
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(result.stdout, '');
});

test('printed fix commands retain the scan directory, custom config and changed range', (context) => {
  const root = tempRepo(context);
  const directory = 'service api';
  fs.mkdirSync(path.join(root, directory));
  fs.writeFileSync(path.join(root, directory, 'app.js'), deepFunction + '\n');
  fs.writeFileSync(path.join(root, 'scan config.json'), '{}');
  git(root, 'add', directory);
  const inputs = [directory, '--loadwise-config', 'scan config.json'];
  const scoped = run(root, ...inputs, '--changed-since', 'HEAD');
  assert.equal(scoped.status, 1, scoped.stderr);
  const fix = scoped.stdout.match(
    /^ {2}fix: {5}npx loadwise maint 'service api' --loadwise-config 'scan config\.json' --changed-since HEAD --fix --only ([0-9a-f]+)$/m,
  );
  assert.ok(fix, scoped.stdout);
  assert.match(
    run(root, ...inputs).stdout,
    /^Fix all: npx loadwise maint 'service api' --loadwise-config 'scan config\.json' --fix --only /m,
  );
  const applied = run(root, ...inputs, '--changed-since', 'HEAD', '--fix', '--only', fix[1], '--json');
  assert.equal(applied.status, 0, applied.stderr);
  assert.deepEqual(JSON.parse(applied.stdout).applied, [fix[1]]);
});

test('full and changed maintainability fixes retain an explicit Go engine', (context) => {
  const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
  if (!process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary)) return context.skip('Go engine is not built');
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('"none"', '"empty"') + '\n');
  const full = run(root, '--engine', 'go', '--fail-on', 'all');
  assert.equal(full.status, 1, full.stderr);
  assert.match(full.stdout, /^Fix all: npx loadwise maint --engine go --fix --only [0-9a-f]+$/m);
  const changed = run(root, '--engine=go', '--changed-since', 'HEAD');
  assert.equal(changed.status, 1, changed.stderr);
  assert.match(
    changed.stdout,
    /^ {2}fix: {5}npx loadwise maint --engine go --changed-since HEAD --fix --only [0-9a-f]+$/m,
  );
});

test('--changed-since compares the working tree with a ref and supports --json', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('"none"', '"empty"') + '\n');
  const result = run(root, '--changed-since', 'HEAD', '--json', '.');
  assert.equal(result.status, 1, result.stdout + result.stderr);
  const report = parseReport(result.stdout);
  assert.deepEqual(
    report.findings.map((finding: Finding) => finding.ruleId),
    ['deep-control-flow'],
  );
  assert.equal(run(root, '--changed-since', '--bad', '.').status, 2);
});

test('the fast path returns before TypeScript loads', (context) => {
  const root = tempRepo(context);
  const guard = path.join(root, 'no-typescript.mjs');
  fs.writeFileSync(
    guard,
    [
      "import { registerHooks } from 'node:module';",
      'registerHooks({',
      '  resolve(specifier, context, nextResolve) {',
      "    if (specifier === 'typescript') throw new Error('typescript loaded');",
      '    return nextResolve(specifier, context);',
      '  },',
      '});',
    ].join('\n'),
  );
  const result = spawnSync(process.execPath, ['--import', pathToFileURL(guard).href, bin, 'maint', '--staged', '.'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, '');
  const empty = run(root, '--staged', '--json');
  assert.equal(empty.status, 0, empty.stderr);
  assert.deepEqual(JSON.parse(empty.stdout), {
    mode: 'source',
    scannedFiles: 0,
    findings: [],
    contractFindingCount: 0,
  });
  const sarif = run(root, '--staged', '--format', 'sarif');
  assert.equal(sarif.status, 0, sarif.stderr);
  assert.deepEqual(JSON.parse(sarif.stdout).runs[0].results, []);
  assert.equal(run(root, '--staged', '--fix', '--only', 'missing').status, 2);
});

test('a newly added file counts every line as changed', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'added.js'), deepFunction.replace('label', 'other') + '\n');
  const untracked = run(root, '--changed-since', 'HEAD', '--json');
  assert.equal(untracked.status, 1, untracked.stderr);
  assert.ok(JSON.parse(untracked.stdout).findings.some((finding: Finding) => finding.file === 'added.js'));
  assert.equal(run(root, '--staged', '.').stdout, '');
  git(root, 'add', 'added.js');
  const result = run(root, '--staged', '.');
  assert.equal(result.status, 1, result.stdout);
  assert.match(result.stdout, /^added\.js:/m);
  assert.doesNotMatch(result.stdout, /^app\.js:/m);
});

test('changed mode scans a staged Python file and skips unchanged and ignored sources', async (context) => {
  try {
    const postinstall: AstGrepPostinstall = await import('@ast-grep/cli/postinstall.js');
    if (!postinstall.resolveBinaryPath()) return context.skip('Optional parser unavailable');
  } catch (error) {
    if (
      error instanceof Error &&
      'code' in error &&
      (error.code === 'MODULE_NOT_FOUND' || error.code === 'ERR_MODULE_NOT_FOUND')
    )
      return context.skip('Optional parser unavailable');
    throw error;
  }
  const root = tempRepo(context);
  const nested = [
    'def run(ok):',
    '    if ok:',
    '        if ok:',
    '            if ok:',
    '                if ok:',
    '                    pass',
    '',
  ].join('\n');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{"ignore":["ignored.py"]}');
  fs.writeFileSync(path.join(root, 'ignored.py'), 'def @@@:\n');
  fs.writeFileSync(path.join(root, 'changed.py'), nested);
  git(root, 'add', 'changed.py', 'ignored.py');
  for (const flags of [['--staged'], ['--changed-since', 'HEAD']]) {
    const result = run(root, ...flags, '--json');
    assert.equal(result.status, 1, result.stderr || result.stdout);
    const report = parseReport(result.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.equal(report.dependencyFiles, 0);
    assert.deepEqual(
      report.findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
      [['changed.py', 5, 'deep-control-flow']],
    );
  }
  assert.doesNotMatch(run(root, '--staged').stdout, /dismiss:/);
  fs.writeFileSync(path.join(root, 'changed.py'), 'def @@@:\n');
  const invalid = run(root, '--changed-since', 'HEAD', '--json');
  assert.equal(invalid.status, 2);
  assert.match(invalid.stderr, /changed\.py/);
});

test('changed-line scans report and note only skipped rules the config leaves on', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('"none"', '"empty"') + '\n');
  const scanWithRulesOff = (...ruleIds: string[]) => {
    const rules = Object.fromEntries(ruleIds.map((ruleId) => [ruleId, 'off']));
    fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rules }));
    const result = run(root, '--changed-since', 'HEAD', '--json', '.');
    return { report: JSON.parse(result.stdout), stderr: result.stderr };
  };

  const partlyOff = scanWithRulesOff('duplicate-implementation', 'unused-export', 'dependency-cycle');
  assert.deepEqual(partlyOff.report.skippedRules, ['unreferenced-file', 'unused-dependency']);
  assert.equal(partlyOff.report.partialRules, undefined);
  assert.match(
    partlyOff.stderr,
    /Note: the changed-lines maintainability scan skipped rules that need every file \(unreferenced-file, unused-dependency\)\. Run a full scan/,
  );

  const allOff = scanWithRulesOff(
    'duplicate-implementation',
    'unreferenced-file',
    'unused-dependency',
    'unused-export',
    'dependency-cycle',
  );
  assert.equal(allOff.report.skippedRules, undefined);
  assert.equal(allOff.report.partialRules, undefined);
  assert.doesNotMatch(allOff.stderr, /changed-lines maintainability scan skipped/);
});

test('changed-line scans do not report unused-dependency skipped where a full scan would not run it', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('"none"', '"empty"') + '\n');
  const skippedWith = (config: object) => {
    fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
    return JSON.parse(run(root, '--changed-since', 'HEAD', '--json', '.').stdout).skippedRules;
  };
  // A full scan with an ignore policy or exclusions leaves dependency use unchecked.
  for (const config of [{ ignore: ['vendor'] }, { maintainability: { exclude: ['vendor'] } }])
    assert.deepEqual(
      skippedWith(config),
      ['duplicate-implementation', 'unreferenced-file', 'unused-export'],
      JSON.stringify(config),
    );
  assert.ok(skippedWith({}).includes('unused-dependency'));
  // Nor does a full scan that skips a linked folder.
  fs.mkdirSync(path.join(root, 'target'));
  fs.writeFileSync(path.join(root, 'target', 'shared.js'), 'export const shared = 1;\n');
  fs.symlinkSync(path.join(root, 'target'), path.join(root, 'linked'), 'junction');
  assert.ok(!skippedWith({}).includes('unused-dependency'));
});

test('dependency cycles count as partly checked only while some source file is unchanged', (context) => {
  const root = tempRepo(context);
  const scan = () => JSON.parse(run(root, '--changed-since', 'HEAD', '--json', '.').stdout);
  fs.writeFileSync(path.join(root, 'app.js'), deepFunction.replace('"none"', '"empty"') + '\n');
  assert.equal(scan().partialRules, undefined, 'the only source file changed, so the import graph is whole');
  fs.writeFileSync(path.join(root, 'other.js'), 'export const other = 1;\n');
  git(root, 'add', 'other.js');
  git(root, 'commit', '-q', '-m', 'other');
  assert.deepEqual(scan().partialRules, ['dependency-cycle']);
});

test('many changed files fall back to the full scan, which keeps cross-file rules', async (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'package.json'), '{"private":true}');
  fs.writeFileSync(path.join(root, 'one.js'), deepFunction + '\n');
  fs.writeFileSync(path.join(root, 'two.js'), deepFunction + '\n');
  const policy = loadPolicy();
  const files = ['one.js', 'two.js'];
  const perFile = await scanChangedFiles(root, policy, [...files, 'one.js'], { parallelFrom: 3 });
  const fullScan = await scanChangedFiles(root, policy, files, { parallelFrom: 2, indexIdentifiers: true });
  assert.ok(fullScan.identifierIndex?.has('one.js'));
  assert.equal(perFile.scannedFiles, 2);
  assert.ok(!perFile.findings.some((finding) => finding.ruleId === 'duplicate-implementation'));
  assert.ok(fullScan.findings.some((finding) => finding.ruleId === 'duplicate-implementation'));
});

test('a changed production tsconfig is checked for strictness, an unchanged one is not', async (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'index.ts'), 'export const value = 1;\n');
  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{ "compilerOptions": { "strict": false } }');
  const policy = loadPolicy();
  const changed = await scanChangedFiles(root, policy, ['tsconfig.json', 'index.ts'], { parallelFrom: 5 });
  const unchanged = await scanChangedFiles(root, policy, ['index.ts'], { parallelFrom: 5 });
  assert.ok(changed.findings.some((finding) => finding.ruleId === 'tsconfig-strict-disabled'));
  assert.ok(!unchanged.findings.some((finding) => finding.ruleId === 'tsconfig-strict-disabled'));
});

test('workspace counts describe the selected files in both full and changed scans', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'package.json'), '{"workspaces":["packages/*"]}');
  const folder = path.join(root, 'packages', 'api');
  fs.mkdirSync(folder, { recursive: true });
  fs.writeFileSync(path.join(folder, 'package.json'), '{"name":"api"}');
  fs.writeFileSync(path.join(folder, 'index.ts'), 'export function start() {}\n');
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'workspace');
  fs.writeFileSync(path.join(folder, 'helper.js'), 'module.exports = 1;\n');
  git(root, 'add', '.');
  const languageCases: [string[], Record<string, number>][] = [
    [[], { JavaScript: 1, TypeScript: 1 }],
    [['--staged'], { JavaScript: 1 }],
  ];
  for (const [flags, expected] of languageCases) {
    const result = run(root, '--workspace', 'api', '--json', ...flags);
    assert.ok(result.status === 0 || result.status === 1, result.stderr);
    const report = parseReport(result.stdout);
    assert.deepEqual(report.languageCounts, expected);
    assert.equal(report.scannedFiles, Object.keys(expected).length);
    assert.equal(report.dependencyFiles, report.scannedFiles);
  }
});

test('100%-similarity renames trigger file-placement checks without reporting unchanged lines', (context) => {
  const root = tempRepo(context);
  fs.mkdirSync(path.join(root, 'src', 'routes'), { recursive: true });
  fs.mkdirSync(path.join(root, 'src', 'utils'), { recursive: true });
  fs.mkdirSync(path.join(root, 'src', 'api'), { recursive: true });
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({
      maintainability: {
        placement: [{ suffix: '.route.ts', under: ['src/routes', 'src/api'] }],
      },
    }),
  );
  fs.writeFileSync(path.join(root, 'src', 'routes', 'users.route.ts'), deepFunction);
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'init');

  git(root, 'mv', 'src/routes/users.route.ts', 'src/utils/users.route.ts');
  const disallowed = run(root, '--staged', '--fail-on=all', '--json');
  assert.equal(disallowed.status, 1, disallowed.stderr);
  const disallowedFindings = parseReport(disallowed.stdout).findings;
  assert.deepEqual(
    disallowedFindings.map((finding) => ({
      ruleId: finding.ruleId,
      file: finding.file,
    })),
    [{ ruleId: 'file-placement', file: 'src/utils/users.route.ts' }],
  );

  git(root, 'commit', '-q', '-m', 'move to disallowed');
  const sinceDisallowed = run(root, '--changed-since', 'HEAD~1', '--fail-on=all', '--json');
  assert.equal(sinceDisallowed.status, 1, sinceDisallowed.stderr);
  assert.deepEqual(
    parseReport(sinceDisallowed.stdout).findings.map((finding) => ({
      ruleId: finding.ruleId,
      file: finding.file,
    })),
    [{ ruleId: 'file-placement', file: 'src/utils/users.route.ts' }],
  );

  git(root, 'mv', 'src/utils/users.route.ts', 'src/api/users.route.ts');
  const allowed = run(root, '--staged', '--fail-on=all', '--json');
  assert.equal(allowed.status, 0, allowed.stderr);
  assert.deepEqual(parseReport(allowed.stdout).findings, []);

  git(root, 'commit', '-q', '-m', 'move to allowed');
  const sinceAllowed = run(root, '--changed-since', 'HEAD~1', '--fail-on=all', '--json');
  assert.equal(sinceAllowed.status, 0, sinceAllowed.stderr);
  assert.deepEqual(parseReport(sinceAllowed.stdout).findings, []);
});

test('scoped changed-line scans include staged tsconfig.json changes', (context) => {
  const root = tempRepo(context);
  fs.mkdirSync(path.join(root, 'packages', 'app'), { recursive: true });
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ compilerOptions: { strict: true } }));
  fs.writeFileSync(
    path.join(root, 'packages', 'app', 'tsconfig.build.json'),
    JSON.stringify({ compilerOptions: { strict: true } }),
  );
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'init');

  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { strict: true, target: 'ES2022' } }),
  );
  fs.writeFileSync(
    path.join(root, 'packages', 'app', 'tsconfig.build.json'),
    JSON.stringify({ compilerOptions: { strict: true, target: 'ES2022' } }),
  );
  git(root, 'add', 'tsconfig.json', 'packages/app/tsconfig.build.json');

  const ranges = readChangedRanges(root, { staged: true });
  assert.ok(ranges.has('tsconfig.json'));
  assert.ok(ranges.has('packages/app/tsconfig.build.json'));
});

test('scoped changed-line scans work when diff.noprefix or diff.mnemonicPrefix is enabled', (context) => {
  const root = tempRepo(context);
  fs.writeFileSync(path.join(root, 'index.ts'), 'export function main() {\n  return 1;\n}\n');
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'init');

  for (const [key, value] of [
    ['diff.noprefix', 'true'],
    ['diff.mnemonicPrefix', 'true'],
  ]) {
    git(root, 'config', key, value);
    fs.writeFileSync(path.join(root, 'index.ts'), deepFunction);
    git(root, 'add', 'index.ts');
    const result = run(root, '--staged', '--json');
    assert.equal(result.status, 1, result.stderr);
    const report = parseReport(result.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.ok(report.findings.length > 0, `expected findings with ${key}=${value}: ${result.stdout}`);
    git(root, 'config', '--unset', key);
    git(root, 'checkout', 'HEAD', '--', 'index.ts');
    git(root, 'reset', '-q', 'HEAD', '--', 'index.ts');
  }
});
