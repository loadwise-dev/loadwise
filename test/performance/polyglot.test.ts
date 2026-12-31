import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { packagePath } from '../../lib/shared/package-root.js';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { nativeAvailable, nativeOnly } from '../shared/optional-ast-grep.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const optIn: { rules: Record<string, string> } = JSON.parse(reviewFirstOptInConfig);

function fixture(context: TestContext, files: Record<string, string | Buffer>) {
  const directory = tempDirectory(context, 'perfcheck polyglot ');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), content);
  return directory;
}

test(
  'every source pillar reports incomplete polyglot parses for an explicit file or mixed directory',
  nativeOnly,
  (context) => {
    const directory = fixture(context, { 'broken.py': 'from (', 'clean.py': 'def ok(): return 1\n' });
    for (const pillar of ['perf', 'rel', 'sec']) {
      const scan = (target: string) =>
        spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), pillar, 'polyglot', target, '--json'], {
          cwd: directory,
          encoding: 'utf8',
          windowsHide: true,
        });
      for (const target of ['broken.py', '.']) {
        const result = scan(target);
        assert.equal(result.status, 2, pillar + ' ' + target);
        assert.match(result.stderr, /broken\.py:1:1:.*invalid or unsupported syntax/);
        assert.doesNotMatch(result.stderr, /Unexpected Loadwise error/);
      }
      const clean = scan('clean.py');
      assert.equal(clean.status, 0, clean.stderr);
      assert.deepEqual(JSON.parse(clean.stdout).findings, []);
    }
  },
);

test('the scanner-gated tests are skipped, or fail when required, when the optional scanner is absent', (context) => {
  const directory = fixture(context, {
    'clean.py': 'def ok(): return 1\n',
    'without-scanner.cjs': [
      "const Module = require('node:module');",
      'const resolve = Module._resolveFilename;',
      'Module._resolveFilename = function (request, ...rest) {',
      "  if (request.startsWith('@ast-grep/cli-'))",
      "    throw Object.assign(new Error('Optional scanner omitted'), { code: 'MODULE_NOT_FOUND' });",
      '  return resolve.call(this, request, ...rest);',
      '};',
    ].join('\n'),
  });
  for (const required of ['0', '1']) {
    const helper = spawnSync(
      process.execPath,
      ['--import', './without-scanner.cjs', packagePath('dist/test/shared/optional-ast-grep.js')],
      {
        cwd: directory,
        encoding: 'utf8',
        windowsHide: true,
        env: { ...process.env, LOADWISE_REQUIRE_AST_GREP: required },
      },
    );
    if (required === '0') assert.equal(helper.status, 0, helper.stderr);
    else {
      assert.notEqual(helper.status, 0);
      assert.match(helper.stderr, /npm ci --include=optional/);
    }
  }
});

test(
  'polyglot preserves valid findings alongside undecodable files and handles skipped-only directories',
  nativeOnly,
  (context) => {
    const directory = fixture(context, {});
    fs.writeFileSync(
      path.join(directory, 'good.py'),
      'import requests\nasync def fetch(url):\n    requests.get(url)\n',
    );
    fs.writeFileSync(
      path.join(directory, 'legacy.py'),
      Buffer.concat([Buffer.from("# coding: latin-1\nname = 'caf"), Buffer.from([0xe9]), Buffer.from("'\n")]),
    );
    const mixed = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory, '--json'],
      { cwd: directory, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(mixed.status, 2, mixed.stderr);
    const mixedReport = JSON.parse(mixed.stdout);
    assert.equal(mixedReport.scannedFiles, 1);
    assert.equal(mixedReport.findings.length, 1);
    assert.equal(mixedReport.findings[0].ruleId, 'python-sync-requests-in-async');
    assert.equal(mixedReport.skippedFiles.length, 1);
    assert.equal(mixedReport.skippedFiles[0].file, 'legacy.py');

    const overlapping = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory, path.join(directory, 'legacy.py'), '--json'],
      { cwd: directory, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(overlapping.status, 2, overlapping.stderr);
    assert.equal(JSON.parse(overlapping.stdout).skippedFiles.length, 1);

    const text = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory], {
      cwd: directory,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.match(text.stderr, /Note: legacy\.py was skipped \(skipped=invalidUtf8\)\./);

    const skippedOnlyDir = fixture(context, {});
    fs.writeFileSync(
      path.join(skippedOnlyDir, 'legacy.py'),
      Buffer.concat([Buffer.from("# coding: latin-1\nname = 'caf"), Buffer.from([0xe9]), Buffer.from("'\n")]),
    );
    const skippedOnly = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', skippedOnlyDir, '--json'],
      { cwd: skippedOnlyDir, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(skippedOnly.status, 2, skippedOnly.stderr);
    const skippedReport = JSON.parse(skippedOnly.stdout);
    assert.equal(skippedReport.scannedFiles, 0);
    assert.deepEqual(skippedReport.findings, []);
    assert.equal(skippedReport.skippedFiles.length, 1);
    assert.equal(skippedReport.skippedFiles[0].file, 'legacy.py');
  },
);

test(
  'polyglot text output strips terminal control characters from skipped-file notes',
  {
    skip:
      nativeAvailable && process.platform !== 'win32'
        ? false
        : 'needs the native binary and a filesystem allowing control characters in names',
  },
  (context) => {
    const directory = fixture(context, {});
    fs.writeFileSync(
      path.join(directory, 'bad\u001b[2Jname.py'),
      Buffer.concat([Buffer.from("# coding: latin-1\nname = 'caf"), Buffer.from([0xe9]), Buffer.from("'\n")]),
    );
    const run = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory], {
      cwd: directory,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.match(run.stderr, /Note: bad�\[2Jname\.py was skipped/);
    assert.equal(run.stderr.includes('\u001b'), false);
  },
);

test(
  'polyglot keeps real sources in a subdirectory when an ignore glob matches only underscore names',
  nativeOnly,
  (context) => {
    const root = fixture(context, {});
    const project = path.join(root, 'project');
    fs.mkdirSync(path.join(project, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(project, 'src', 'app.py'),
      'def grow(items):\n    values = []\n    for item in items:\n        values = values + [item]\n    return values\n',
    );
    fs.writeFileSync(path.join(project, 'src', '_skip.py'), 'from (\n');
    const config = path.join(project, 'loadwise.config.json');
    fs.writeFileSync(config, JSON.stringify({ ...optIn, ignore: ['**/_*'] }));
    const run = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--loadwise-config', config, '--json'],
      { cwd: project, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(run.status, 1, run.stderr);
    assert.equal(JSON.parse(run.stdout).scannedFiles, 1);
  },
);

test('polyglot excludes configured ignore globs before parsing across perf, rel, and sec', nativeOnly, (context) => {
  const root = fixture(context, {});
  const project = path.join(root, 'project');
  const externalConfigDir = path.join(root, 'shared-config');
  fs.mkdirSync(path.join(project, 'generated', 'nested'), { recursive: true });
  fs.mkdirSync(externalConfigDir, { recursive: true });
  fs.writeFileSync(
    path.join(project, 'app.py'),
    'def grow(items):\n    values = []\n    for item in items:\n        values = values + [item]\n    return values\n',
  );
  fs.writeFileSync(path.join(project, 'generated', 'nested', 'unfinished.py'), 'from (\n');
  const localConfig = path.join(project, 'loadwise.config.json');
  fs.writeFileSync(localConfig, JSON.stringify({ ...optIn, ignore: ['generated/**'] }));

  for (const pillar of ['perf', 'rel', 'sec']) {
    const run = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), pillar, 'polyglot', '.', '--loadwise-config', localConfig, '--json'],
      { cwd: project, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(run.status, pillar === 'perf' ? 1 : 0, `${pillar}: ${run.stderr}`);
    const report = JSON.parse(run.stdout);
    assert.equal(report.scannedFiles, 1, pillar);
    if (pillar === 'perf') {
      assert.equal(report.findings[0].ruleId, 'python-copy-growing-list');
    }
  }

  const externalConfig = path.join(externalConfigDir, 'loadwise.config.json');
  fs.writeFileSync(externalConfig, JSON.stringify({ ...optIn, ignore: ['../project/generated/**'] }));
  const externalRun = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--loadwise-config', externalConfig, '--json'],
    { cwd: project, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(externalRun.status, 1, externalRun.stderr);
  assert.equal(JSON.parse(externalRun.stdout).scannedFiles, 1);

  fs.rmSync(localConfig);
  const unignored = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--json'],
    { cwd: project, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(unignored.status, 2);
});

test('standalone polyglot accepts reported rule IDs in project policy and file overrides', nativeOnly, (context) => {
  const source = `import re

def collect(items):
    values = []
    for item in items:
        values = values + [item]
        re.compile("item").search(item)
    return values
`;
  const copyRule = 'python-copy-growing-list';
  const regexRule = 'python-fixed-regex-in-loop';
  const configFile = 'loadwise.config.json';
  const config = {
    // The opt-in shows the rules hidden by default at their normal level.
    ...optIn,
    rules: { ...optIn.rules, [copyRule]: 'off' },
    overrides: [{ files: ['strict.py'], rules: { [copyRule]: 'warn' } }],
  };
  const root = fixture(context, { 'ordinary.py': source, 'strict.py': source, [configFile]: JSON.stringify(config) });
  const run = () =>
    spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
  const report = run();
  assert.equal(report.status, 1, report.stderr);
  const findings: { file: string; ruleId: string; level?: string }[] = JSON.parse(report.stdout).findings;
  assert.deepEqual(findings.map(({ file, ruleId, level }) => [file, ruleId, level]).sort(), [
    ['ordinary.py', regexRule, undefined],
    ['strict.py', copyRule, 'warn'],
    ['strict.py', regexRule, undefined],
  ]);
  fs.writeFileSync(path.join(root, configFile), JSON.stringify({ rules: { 'python-unknown-rule': 'off' } }));
  const invalid = run();
  assert.equal(invalid.status, 2, invalid.stderr);
  assert.match(invalid.stderr, /unknown rule id "python-unknown-rule"/);
});

test('polyglot applies ignore globs when the project is reached through a symlinked root', nativeOnly, (context) => {
  const root = fixture(context, {});
  const realProject = path.join(root, 'real-project');
  const linkedProject = path.join(root, 'linked-project');
  fs.mkdirSync(path.join(realProject, 'generated'), { recursive: true });
  fs.writeFileSync(path.join(realProject, 'app.py'), 'def grow(items):\n    return items\n');
  fs.writeFileSync(path.join(realProject, 'generated', 'unfinished.py'), 'from (\n');
  try {
    fs.symlinkSync(realProject, linkedProject, 'dir');
  } catch (error) {
    if (error instanceof Error && 'code' in error && error.code === 'EPERM')
      return context.skip('symlink creation is not permitted');
    throw error;
  }
  const config = path.join(linkedProject, 'loadwise.config.json');
  fs.writeFileSync(config, JSON.stringify({ ignore: ['generated/**'] }));
  const run = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--loadwise-config', config, '--json'],
    { cwd: realProject, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(run.status, 0, run.stderr);
  assert.equal(JSON.parse(run.stdout).scannedFiles, 1);
});
