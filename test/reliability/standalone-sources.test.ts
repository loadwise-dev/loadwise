import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { spawnSync } from 'node:child_process';
import type { TestContext } from 'node:test';
import { standaloneFindings, sweptFolders } from '../../lib/reliability/standalone-sources.js';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import { showReviewFirst } from '../shared/show-review-first.js';
import { showUnprovenRulesInChildren } from '../shared/show-review-first.js';

showUnprovenRulesInChildren();

const emptyCatch = 'function run() {\n  try {\n    work();\n  } catch {}\n}\n';
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const engines = ['js'];

test('explicit config folders use the same file case policy as standalone sources', () => {
  const folders = sweptFolders({
    config: 'tsconfig.json',
    explicit: true,
    fileNames: ['src/a.ts', 'SRC/nested/b.ts'],
  });
  assert.equal(folders.length, ts.sys.useCaseSensitiveFileNames && process.platform !== 'win32' ? 2 : 1);
});
const [major, minor] = process.versions.node.split('.').map(Number);
try {
  if (major > 22 || (major === 22 && minor >= 13)) {
    executable();
    engines.push('native');
  }
} catch {
  // The native compiler is an optional dependency.
}

function repository(context: TestContext, files: Record<string, string>): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-swept-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  for (const [file, source] of Object.entries(files)) {
    const destination = path.join(directory, file);
    fs.mkdirSync(path.dirname(destination), { recursive: true });
    fs.writeFileSync(destination, source);
  }
  fs.mkdirSync(path.join(directory, '.git'));
  return directory;
}

test('an incomplete function stays skipped and points to its opening delimiter', (context) => {
  const directory = repository(context, { 'partial.ts': 'export function run()\n{\n  work();\n' });
  const skippedFiles: { file: string; reason: string }[] = [];
  context.mock.method(console, 'error', () => {});
  const findings = standaloneFindings({ roots: [directory], isScanned: () => false, skippedFiles });
  assert.deepEqual(findings, []);
  assert.equal(skippedFiles.length, 1);
  assert.equal(path.basename(skippedFiles[0].file), 'partial.ts');
  assert.match(skippedFiles[0].reason, /TS1005.*opening delimiter at 2:1/);
});

// The files a sweep reports, given the files the programs analyzed.
function reported(directory: string, folders: string[], scanned: string[]): string[] {
  const analyzed = new Set(scanned.map((file) => path.join(directory, file)));
  return standaloneFindings({ roots: folders, isScanned: (file) => analyzed.has(file), skippedFiles: [] })
    .map((finding) => path.relative(directory, finding.file ?? '').replaceAll('\\', '/'))
    .sort();
}

test('a config named on the command line sweeps only the folders holding its sources', (context) => {
  const directory = repository(context, {
    'tsconfig.server.json': '{"include":["src/server"]}',
    'src/server/main.ts': 'export {};\n',
    'src/server/helper.js': emptyCatch,
    'src/build/index.js': emptyCatch,
  });
  const folders = sweptFolders({
    config: path.join(directory, 'tsconfig.server.json'),
    scope: directory,
    explicit: true,
    fileNames: [path.join(directory, 'src/server/main.ts')],
  });
  assert.deepEqual(folders, [path.join(directory, 'src', 'server')]);
  assert.deepEqual(reported(directory, folders, ['src/server/main.ts']), ['src/server/helper.js']);
  for (const engine of engines) {
    assert.deepEqual(scan(directory, engine, '-p', 'tsconfig.server.json'), ['src/server/helper.js']);
  }
});

function scan(directory: string, engine: string, ...args: string[]): string[] {
  const run = spawnSync(process.execPath, [cli, ...showReviewFirst(['rel', '--engine', engine, '--json', ...args])], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(run.status, 1, run.stderr);
  const { findings }: { findings: { file: string; ruleId: string }[] } = JSON.parse(run.stdout);
  return findings
    .filter(({ ruleId }) => ruleId === 'swallowed-error')
    .map(({ file }) => file)
    .sort();
}

test('explicit sweeps keep distinct sibling folders and skip nested and duplicate folders', () => {
  const config = path.resolve('tsconfig.json');
  const root = path.resolve('packages');
  const siblings = Array.from({ length: 200 }, (_, i) => path.join(root, 'package-' + i));
  const fileNames = siblings.flatMap((folder) => [
    path.join(folder, 'nested', 'child.ts'),
    path.join(folder, 'index.js'),
    path.join(folder, 'other.ts'),
  ]);
  assert.deepEqual(sweptFolders({ config, explicit: true, fileNames }), siblings);
});

test('a folder input and the packages of a whole monorepo keep their sweep', (context) => {
  const directory = repository(context, {
    'package.json': '{"private":true,"workspaces":["packages/*"]}',
    'packages/a/package.json': '{"name":"a"}',
    'packages/a/tsconfig.json': '{}',
    'packages/b/package.json': '{"name":"b"}',
    'packages/b/tsconfig.json': '{}',
  });
  const configA = path.join(directory, 'packages/a/tsconfig.json');
  const folderInput = { config: configA, scope: path.join(directory, 'packages/a'), fileNames: [] };
  assert.deepEqual(sweptFolders(folderInput), [path.join(directory, 'packages/a')]);
  assert.deepEqual(sweptFolders({ config: configA, fileNames: [] }), [directory]);
});

test('packages picked with --workspace sweep only their own folders', (context) => {
  const directory = repository(context, {
    'package.json': '{"private":true,"workspaces":["packages/*"]}',
    'packages/a/package.json': '{"name":"a"}',
    'packages/a/tsconfig.json': '{"include":["src"]}',
    'packages/a/src/index.ts': 'export {};\n',
    'packages/a/tools/script.js': emptyCatch,
    'packages/b/package.json': '{"name":"b"}',
    'packages/b/index.js': emptyCatch,
    'tools/root-script.js': emptyCatch,
  });
  for (const engine of engines) {
    assert.deepEqual(scan(directory, engine, '--workspace', 'a'), ['packages/a/tools/script.js']);
  }
});

test('an unfiltered workspace sweep is bounded by its requested root', (context) => {
  const directory = repository(context, {
    'monorepo/package.json': '{"private":true,"workspaces":["packages/*"]}',
    'monorepo/packages/a/package.json': '{"name":"a"}',
    'monorepo/packages/a/tsconfig.json': '{"include":["src"]}',
    'monorepo/packages/a/src/index.ts': 'export {};\n',
    'monorepo/tools/script.js': emptyCatch,
    'outside.js': emptyCatch,
  });
  for (const engine of engines) {
    assert.deepEqual(scan(directory, engine, '-p', 'monorepo'), ['monorepo/tools/script.js']);
  }
});

test('standalone exclusions respect the filesystem case policy', (context) => {
  const directory = repository(context, { 'script.js': emptyCatch });
  const excluded = path.join(directory, 'SCRIPT.js');
  const findings = standaloneFindings({
    roots: [directory],
    filesIn: () => ['script.js'],
    isScanned: () => false,
    skippedFiles: [],
    excludedFiles: [excluded],
  });
  assert.equal(findings.length, fs.existsSync(excluded) ? 0 : 1);
});

test('a filtered standalone sweep skips oversized sources and continues at the 1 MiB boundary', (context) => {
  const limit = 1 << 20;
  const directory = repository(context, {
    'large.js': emptyCatch.padEnd(limit + 1),
    'allowed.js': emptyCatch.padEnd(limit),
  });
  const coverage = { checked: 0, skipped: 0, excluded: 0 };
  const skippedFiles: { file: string; reason: string }[] = [];
  context.mock.method(console, 'error', () => {});
  const findings = standaloneFindings({
    roots: [directory],
    filesIn: () => ['large.js', 'allowed.js'],
    isScanned: () => false,
    onlyFiles: (file) => file.endsWith('.js'),
    skippedFiles,
    coverage,
  });
  assert.deepEqual(coverage, { checked: 1, skipped: 1, excluded: 0 });
  assert.equal(path.basename(skippedFiles[0].file), 'large.js');
  assert.match(skippedFiles[0].reason, /1 MiB/);
  assert.deepEqual(
    findings.map(({ file }) => file),
    [path.join(directory, 'allowed.js')],
  );
});

test('standalone coverage keeps code around oversized inline images and counts generated paths as excluded', (context) => {
  const payload = 'A'.repeat(2 ** 20);
  const image = `const icon = <img\r\n  src="data:image/png;base64,${payload}"\r\n/>;\r\n`;
  const directory = repository(context, {
    'icon.tsx': image + emptyCatch,
    'safe.tsx': image + 'function run() { try { work(); } catch (error) { throw error; } }',
    'broken.tsx': image + 'const = ;',
    'truncated.tsx': image.slice(0, -9),
    'remaining.tsx': image + emptyCatch.padEnd(payload.length + 1),
    'too-large.tsx': '',
    'generated/routes.mjs': 'export const routes = "' + payload + '"',
  });
  fs.truncateSync(path.join(directory, 'too-large.tsx'), 8 * payload.length + 1);
  const coverage = { checked: 0, skipped: 0, excluded: 0 };
  const skippedFiles: { file: string; reason: string }[] = [];
  context.mock.method(console, 'error', () => {});
  const findings = standaloneFindings({
    roots: [directory],
    isScanned: () => false,
    skippedFiles,
    coverage,
  });
  assert.deepEqual(coverage, { checked: 2, skipped: 4, excluded: 1 });
  assert.deepEqual([...new Set(skippedFiles.map(({ file }) => path.basename(file)))].sort(), [
    'broken.tsx',
    'remaining.tsx',
    'too-large.tsx',
    'truncated.tsx',
  ]);
  assert.deepEqual(
    findings.map(({ file, line }) => [file, line]),
    [[path.join(directory, 'icon.tsx'), 7]],
  );
});

test('malformed standalone reliability files are reported as skipped', (context) => {
  const directory = repository(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
    'src/index.ts': 'export {};\n',
    'tools/bad.ts': 'const = ;\n',
  });
  for (const engine of engines) {
    const run = spawnSync(process.execPath, [cli, ...showReviewFirst(['rel', '--engine', engine, '--json'])], {
      cwd: directory,
      encoding: 'utf8',
    });
    assert.equal(run.status, 2, run.stderr + run.stdout);
    assert.match(run.stderr, /tools[\\/]bad\.ts.*Skipped that file/);
    const { skippedFiles, findings } = JSON.parse(run.stdout);
    assert.deepEqual(
      skippedFiles.map(({ file }: { file: string }) => file),
      ['tools/bad.ts'],
    );
    assert.deepEqual(findings, []);
  }
});

test('unrelated ignores preserve standalone findings and parse failures in both engines and shared reports', (context) => {
  const directory = repository(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
    'src/index.ts': 'export {};\n',
    'tools/run.js': emptyCatch,
    'tools/bad.ts': 'const = ;\n',
    'loadwise.config.json': '{"ignore":["unrelated/**"]}',
  });
  const commands = [...engines.map((engine) => ['rel', '--engine', engine]), ['check', '--only', 'perf,rel']];
  for (const args of commands) {
    const run = spawnSync(process.execPath, [cli, ...showReviewFirst([...args, '--json'])], {
      cwd: directory,
      encoding: 'utf8',
    });
    assert.equal(run.status, 2, run.stderr + run.stdout);
    // A failed compiler can also exit 2. Surface that failure before parsing the expected partial result.
    assert.ok(run.stdout.trim(), `${args.join(' ')} returned no report. ${run.stderr}`);
    const report = JSON.parse(run.stdout);
    const combined = args[0] === 'check';
    if (combined) {
      assert.ok(report.performance, run.stderr);
      assert.ok(report.reliability, run.stderr);
    }
    const reliability = combined ? report.reliability : report;
    assert.deepEqual(reliability.standaloneCoverage, { checked: 1, skipped: 1, excluded: 0 });
    assert.equal(reliability.scannedFiles, 2);
    assert.equal(reliability.findings[0].ruleId, 'swallowed-error');
    assert.equal(reliability.findings[0].file, 'tools/run.js');
    assert.equal(reliability.skippedFiles[0].file, 'tools/bad.ts');
    if (combined) {
      assert.equal(report.performance.scannedFiles, 1);
      assert.equal(report.performance.standaloneCoverage, undefined);
      assert.equal(report.performance.skippedFiles, undefined);
      assert.deepEqual(report._coverage, { reliability: { status: 'incomplete', exitCode: 2 } });
    }
  }
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), '{"ignore":["tools/**"]}');
  const ignored = spawnSync(process.execPath, [cli, ...showReviewFirst(['rel', '--json'])], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(ignored.status, 0, ignored.stderr + ignored.stdout);
  assert.deepEqual(JSON.parse(ignored.stdout).standaloneCoverage, { checked: 0, skipped: 0, excluded: 2 });
});

test('staged standalone files are checked individually, including parse errors', (context) => {
  const directory = repository(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
    'src/index.ts': 'export {};\n',
    'tools/run.js': emptyCatch,
    'tools/bad.ts': 'const = ;\n',
  });
  const git = (...args: string[]) => {
    const run = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
  };
  git('init', '-q');
  git('add', 'tools/run.js');
  for (const engine of engines) assert.deepEqual(scan(directory, engine, '--staged'), ['tools/run.js']);
  git('rm', '--cached', '-q', 'tools/run.js');
  git('add', 'tools/bad.ts');
  const run = spawnSync(
    process.execPath,
    [cli, ...showReviewFirst(['check', '--only', 'perf,rel', '--staged', '--json'])],
    {
      cwd: directory,
      encoding: 'utf8',
    },
  );
  assert.equal(run.status, 2, run.stderr + run.stdout);
  const { reliability } = JSON.parse(run.stdout);
  assert.equal(reliability.skippedFiles[0].file, 'tools/bad.ts');
  assert.deepEqual(reliability.findings, []);
});

test('standalone reliability ignores unparsable files outside rule applicability', (context) => {
  const directory = repository(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
    'src/index.ts': 'export {};\n',
    'tests/parser-fixtures/bad.ts': 'const = ;\n',
    'assets/bad.ts': 'const = ;\n',
    'tools/generated.ts': '// @generated\nconst = ;\n',
  });
  for (const engine of engines) {
    const run = spawnSync(process.execPath, [cli, ...showReviewFirst(['rel', '--engine', engine, '--json'])], {
      cwd: directory,
      encoding: 'utf8',
    });
    assert.equal(run.status, 0, run.stderr + run.stdout);
    const { skippedFiles, findings } = JSON.parse(run.stdout);
    assert.equal(skippedFiles, undefined);
    assert.deepEqual(findings, []);
  }
});

test('a standalone check counts as coverage when no program analyzed a file', (context) => {
  const directory = repository(context, {
    // With `allowJs` on, no standalone-settings program takes the script, so only the sweep reads it.
    'tsconfig.json': '{"files":["missing.ts"],"compilerOptions":{"allowJs":true}}',
    'tools/run.js': emptyCatch,
  });
  for (const engine of engines) {
    assert.deepEqual(scan(directory, engine), ['tools/run.js']);
    fs.writeFileSync(path.join(directory, 'tools/run.js'), 'work();\n');
    const clean = spawnSync(process.execPath, [cli, ...showReviewFirst(['rel', '--engine', engine, '--json'])], {
      cwd: directory,
      encoding: 'utf8',
    });
    assert.equal(clean.status, 0, clean.stderr);
    fs.writeFileSync(path.join(directory, 'tools/run.js'), emptyCatch);
  }
});

test('swallowed-error excludes copied files and retains authored sources', (context) => {
  const directory = repository(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"include":["src"]}',
    'src/compiled/adapter.js': emptyCatch,
    'tools/vendored/adapter.js': emptyCatch,
    'src/dompurify.js': '/*! @license DOMPurify 3.0.0 | Apache-2.0 */\n' + emptyCatch,
    'src/pack.js': '/*! Widgets v2.3.0 */\n' + emptyCatch,
    'tools/pack.cjs': '/*! For license information please see pack.LICENSE.txt */\n' + emptyCatch,
    'src/apache.js': '/** @license Apache License 2.0 */\n' + emptyCatch,
    'src/spdx.js': '/*! @license Apache-2.0 */\n' + emptyCatch,
    'src/authored.js': '/** @license MIT */\n' + emptyCatch,
    'src/release.ts': '/*! Widgets v2.3.0 */\n' + emptyCatch,
    'tools/compiled-tools/adapter.js': emptyCatch,
    'tools/main.js': '/*! For license information please see main.js.LICENSE.txt?v=1 */\n' + emptyCatch,
    'src/notice-line.js': '// For license information please see the LICENSE file.\n' + emptyCatch,
    'src/notice-block.js': '/* For license information please see LICENSE.txt */\n' + emptyCatch,
    'src/notice-prose.js': '/*! For license information please see our website. */\n' + emptyCatch,
    'src/notice-quoted.js': '// Bundles start with: For license information please see app.LICENSE.txt\n' + emptyCatch,
  });
  for (const engine of engines) {
    assert.deepEqual(
      scan(directory, engine),
      [
        'src/apache.js',
        'src/authored.js',
        'src/notice-block.js',
        'src/notice-line.js',
        'src/notice-prose.js',
        'src/notice-quoted.js',
        'src/release.ts',
        'src/spdx.js',
        'tools/compiled-tools/adapter.js',
      ],
      engine,
    );
  }
});
