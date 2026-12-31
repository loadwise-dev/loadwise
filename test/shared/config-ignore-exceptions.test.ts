import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';

const bin = packagePath('dist/bin/loadwise.js');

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
