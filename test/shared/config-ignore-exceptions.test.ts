import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import { createIgnoreMatcher } from '../../lib/shared/system/glob.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';

const bin = packagePath('dist/bin/loadwise.js');

test('a leading exclamation mark in a string ignore remains literal', (context) => {
  const directory = tempDirectory(context, 'loadwise-literal-ignore-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), JSON.stringify({ ignore: ['!generated'] }));
  const { isIgnored } = loadSettings({ directory });
  assert.ok(isIgnored);
  assert.equal(isIgnored(directory, '!generated/file.ts'), true);
  assert.equal(isIgnored(directory, 'generated/file.ts'), false);
});

test('an ignored subtree only needs traversal where a later exception can reach it', (context) => {
  const directory = tempDirectory(context, 'loadwise-ignore-exceptions-');
  const ignore = [
    'generated',
    { include: 'generated/reviewed' },
    'generated/reviewed/private',
    'snapshots',
    { include: 'snapshots/{stable,release}/keep.ts' },
    './!literal',
  ];
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), JSON.stringify({ ignore }));
  const { isIgnored } = loadSettings({ directory });
  assert.ok(isIgnored);

  assert.equal(isIgnored(directory, 'generated'), true);
  assert.equal(isIgnored(directory, 'generated', true), false);
  assert.equal(isIgnored(directory, 'generated/other', true), true);
  assert.equal(isIgnored(directory, 'generated/reviewed/doc.ts'), false);
  assert.equal(isIgnored(directory, 'generated/reviewed/private', true), true);
  assert.equal(isIgnored(directory, 'snapshots', true), false);
  assert.equal(isIgnored(directory, 'snapshots/stable/keep.ts'), false);
  assert.equal(isIgnored(directory, 'snapshots/stable/other.ts'), true);
  assert.equal(isIgnored(directory, '!literal'), true);

  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    JSON.stringify({ ignore: [{ include: 'generated/reviewed' }, 'generated'] }),
  );
  assert.equal(loadSettings({ directory }).isIgnored?.(directory, 'generated', true), true);
});

test('anchored wildcards and brace alternatives prune unreachable subtrees', () => {
  const match = createIgnoreMatcher(['generated', { include: '*/reviewed/**' }]);
  assert.equal(match('generated', true), false);
  assert.equal(match('generated/other', true), true);
  assert.equal(match('generated/reviewed/file.ts'), false);

  const alternative = createIgnoreMatcher(['archive', { include: '{snapshots,review}/kept/*.ts' }]);
  assert.equal(alternative('archive', true), true);
  const spanning = createIgnoreMatcher(['archive', { include: '{archive/review,src}/keep.ts' }]);
  assert.equal(spanning('archive', true), false);
  assert.equal(spanning('archive/review/keep.ts'), false);
});

test('include entries validate exactly one non-empty glob', (context) => {
  const directory = tempDirectory(context, 'loadwise-include-policy-');
  const filename = path.join(directory, 'loadwise.config.json');
  for (const entry of [{ include: '' }, { include: 'kept', extra: true }, { excludes: 'kept' }, null]) {
    fs.writeFileSync(filename, JSON.stringify({ ignore: [entry] }));
    assert.throws(() => loadSettings({ directory }), /ignore must be an array/);
  }
});

test('a narrow exception reaches the same files with and without Git', (context) => {
  const directory = tempDirectory(context, 'loadwise-ignore-inventory-');
  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    JSON.stringify({ ignore: ['generated', { include: '*/reviewed' }, 'generated/reviewed/hidden'] }),
  );
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  const kept = 'generated/reviewed/Dockerfile';
  for (const name of ['generated/other/Dockerfile', 'generated/reviewed/hidden/Dockerfile', kept]) {
    const filename = path.join(directory, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, 'FROM node\nENV API_TOKEN=sk_live_51HxQ2kL9mN3pR7sT5vW8yZ\n');
  }
  const reportedFiles = () => {
    const scan = spawnSync(process.execPath, [bin, 'sec', '--json', '--all-findings'], {
      cwd: directory,
      encoding: 'utf8',
    });
    const report: { findings: { file: string }[] } = JSON.parse(scan.stdout);
    return [...new Set(report.findings.map((finding) => finding.file.split(path.sep).join('/')))];
  };

  assert.deepEqual(reportedFiles(), [kept]);
  for (const args of [
    ['init', '-q'],
    ['add', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  assert.deepEqual(reportedFiles(), [kept]);
});
