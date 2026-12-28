import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import type { TestContext } from 'node:test';
import { cliPath, parseSecReport } from './helpers.js';
import { generatedPrivateKeys } from './generated-keys.js';
import { tempProject } from '../shared/temp-project.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';
import type { LocatedFinding } from '../types/security.js';

const { rsaPkcs8 } = generatedPrivateKeys();
// Built at run time so this file holds no token-shaped literal.
const randomBody = (length: number) => 'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIyN0'.repeat(2).slice(0, length);
const githubToken = 'ghp_' + randomBody(36);
const realPassword = 'k3Jf9xQ2mZ7vB5nL';

function git(root: string, ...args: string[]) {
  const run = spawnSync('git', ['-C', root, ...args], { encoding: 'utf8', windowsHide: true });
  assert.equal(run.status, 0, run.stderr);
}

interface ScannedProject {
  files: Record<string, string>;
  track?: readonly string[] | false;
  ignore?: string;
}

function scanProject(context: TestContext, { files, track = [], ignore = '' }: ScannedProject) {
  files = {
    'tsconfig.json': '{"compilerOptions":{"types":[]},"include":["*.ts"]}',
    'a.ts': 'export const a = 1;\n',
    ...files,
  };
  const root = tempProject(context, files, { isolate: false, prefix: 'loadwise-secrets-' });
  if (ignore) fs.writeFileSync(path.join(root, '.gitignore'), ignore);
  if (track) {
    git(root, 'init', '-q');
    git(root, 'add', '-f', ...track);
  }
  // Generic committed values are hidden by default; opt the rules in so the test still sees what is detected.
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const run = spawnSync(process.execPath, [cliPath, 'sec', '--json'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  return { run, report: parseSecReport(run.stdout) };
}

test('in a git repository only tracked env files are read; the output never holds the value', (context) => {
  const { run, report } = scanProject(context, {
    files: {
      '.env': `JWT_SECRET=${realPassword}\n`,
      '.env.production': `API_KEY=${realPassword}\n`,
      '.env.example': 'STRIPE_SECRET_KEY=' + randomBody(36),
    },
    track: ['.env.production', '.env.example', 'a.ts', 'tsconfig.json'],
    ignore: '.env\n',
  });
  const secrets = report.findings.filter((finding: LocatedFinding) => finding.ruleId === 'committed-secret');
  assert.deepEqual(
    secrets.map((finding: LocatedFinding) => finding.file),
    ['.env.example', '.env.production'],
  );
  for (const output of [run.stdout, run.stderr]) {
    assert.ok(!output.includes(realPassword) && !output.includes(randomBody(36)));
  }
});

test('tracked provider tokens agree with the source scanner and are redacted', (context) => {
  // Deterministic nonfunctional fixtures, deliberately stored outside any env key.
  const base57Fixture = 'A2c4D6e8F3g5H7j9K2m4N6p8Q3r5S7t9U2v4W6x8Y3z5B7d9';
  const posthog = 'phs_' + base57Fixture;
  const pypi =
    'pypi-AgEIcHlwaS5vcmc' + Buffer.from('synthetic PyPI signature for scanner tests only!').toString('base64url');
  const { run, report } = scanProject(context, {
    files: {
      'notes.txt': [
        posthog,
        pypi,
        'phc_' + base57Fixture,
        'phs_' + 'A'.repeat(48),
        `Update your publishing setup with ${pypi}`,
        `phc_${base57Fixture} is paired with ${posthog}`,
        'phx_' + 'changeme'.repeat(6),
        'phs_' + 'redacted'.repeat(6),
        'phx_' + 'abcdef'.repeat(8),
      ].join('\n'),
    },
    track: ['notes.txt', 'a.ts', 'tsconfig.json'],
  });
  const findings = report.findings.filter(({ ruleId }) => ruleId === 'committed-secret');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [1, 2, 5, 6],
  );
  for (const output of [run.stdout, run.stderr]) {
    assert.ok(!output.includes(posthog) && !output.includes(pypi));
  }
});

test('outside git, .env files are skipped entirely but other files still scan', (context) => {
  const { run, report } = scanProject(context, {
    files: { '.env': `JWT_SECRET=${realPassword}\n`, 'notes.txt': `key ${githubToken}\n` },
    track: false,
  });
  assert.deepEqual(
    report.findings.map((finding: LocatedFinding) => finding.file),
    ['notes.txt'],
  );
  assert.ok(!run.stdout.includes(githubToken));
});

test('outside a repository, sample folders are judged from the scanned folder', (context) => {
  const root = tempProject(context, { 'examples/server.pem': rsaPkcs8, 'keys/server.pem': rsaPkcs8 });
  const run = spawnSync(process.execPath, [cliPath, 'sec', '--json', '--include-contextual'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  const confidences = parseSecReport(run.stdout)
    .findings.filter(({ ruleId }) => ruleId === 'committed-secret')
    .map(({ file, confidence }) => [path.basename(path.dirname(file ?? '')), confidence]);
  assert.deepEqual(confidences.sort(), [
    ['examples', undefined],
    ['keys', 'confirmed'],
  ]);
});
