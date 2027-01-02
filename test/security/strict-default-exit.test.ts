import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { test } from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import { generatedPrivateKeys } from './generated-keys.js';
import type { Finding } from '../../lib/shared/types.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const project = {
  'package.json': '{"name":"probe","version":"1.0.0"}',
  'tsconfig.json': JSON.stringify({
    compilerOptions: { strict: true, module: 'nodenext', types: [] },
    include: ['*.ts'],
  }),
};
// Findings of rules hidden by default only: a shell command, and a redirect to a value that something looks at first.
const hiddenOnlySource = `import express from 'express';
import { exec } from 'node:child_process';
declare function review(target: string): void;
const app = express();
app.get('/run', (req, res) => {
  exec('ls ' + req.query.cmd, () => res.send('ok'));
});
app.get('/go', (req, res) => {
  const next = String(req.query.next);
  review(next);
  res.redirect(next);
});
app.listen(3000);
`;
const githubToken = 'ghp_' + 'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIy';

function run(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
}

function securityFindings(stdout: string): Finding[] {
  const report = JSON.parse(stdout);
  return (report.security ?? report).findings;
}

test('findings listed only through --include-contextual never fail the run', (context) => {
  const root = tempProject(context, { ...project, 'server.ts': hiddenOnlySource });
  for (const args of [
    ['sec', '--json', '--include-contextual'],
    ['sec', '--json', '--include-contextual', '--fail-on', 'all'],
    ['check', '--only', 'sec', '--json', '--include-contextual'],
  ]) {
    const result = run(root, ...args);
    assert.equal(result.status, 0, `${args.join(' ')}\n${result.stderr}`);
    const findings = securityFindings(result.stdout);
    assert.ok(findings.length > 0, args.join(' '));
    assert.ok(
      findings.every((finding) => finding.contextualReason),
      args.join(' '),
    );
  }
  // A rule set to "error" is no longer hidden, so it fails the run as before.
  const configured = tempProject(context, {
    ...project,
    'server.ts': hiddenOnlySource,
    'loadwise.config.json': JSON.stringify({ rules: { 'command-injection': 'error' } }),
  });
  assert.equal(run(configured, 'sec', '--json', '--include-contextual').status, 1);
});

test('the confidence report keeps a rule confirmation on a finding hidden by default', (context) => {
  const root = tempProject(context, { ...project, 'server.ts': hiddenOnlySource });
  const result = run(root, 'check', '--only', 'sec', '--confidence', '--include-contextual');
  assert.equal(result.status, 0, result.stderr);
  const redirect = securityFindings(result.stdout).find((finding) => finding.ruleId === 'open-redirect');
  assert.equal(redirect?.confidence, 'confirmed');
  assert.ok(redirect?.contextualReason);
});

test('a complete private key in project code shows by default; truncated, sample or placeholder keys stay hidden', (context) => {
  const { rsaPkcs8 } = generatedPrivateKeys();
  const keyLiteral = JSON.stringify(rsaPkcs8.trimEnd());
  const lines = rsaPkcs8.trimEnd().split('\n');
  const truncated = JSON.stringify([lines[0], lines[1], lines.at(-1)].join('\n'));
  const shown = tempProject(context, { ...project, 'signing.ts': `export const signingKey = ${keyLiteral};\n` });
  const result = run(shown, 'sec', '--json');
  assert.equal(result.status, 1, result.stderr);
  assert.ok(securityFindings(result.stdout).some((finding) => finding.ruleId === 'hardcoded-secret'));
  const hiddenCases: Record<string, string>[] = [
    { 'signing.ts': `export const signingKey = ${truncated};\n` },
    { 'signing.ts': `export const keyPlaceholder = ${keyLiteral};\n` },
    { 'examples/signing.ts': `export const signingKey = ${keyLiteral};\n` },
  ];
  for (const files of hiddenCases) {
    const root = tempProject(context, {
      ...project,
      'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['**/*.ts'] }),
      ...files,
    });
    const hidden = run(root, 'sec', '--json');
    assert.equal(hidden.status, 0, `${Object.keys(files)[0]}\n${hidden.stderr}`);
  }
});

test('both secret scanners judge sample paths the same way', (context) => {
  // Whether each path is project code, whose secrets are confirmed, or a sample.
  const paths = {
    'docker-examples/config.ts': false,
    'src/user.example.ts': false,
    'src/resample.ts': true,
    'src/sampleService.ts': true,
  };
  const source = `export const token = '${githubToken}';\n`;
  const files = Object.fromEntries(Object.keys(paths).map((file) => [file, source]));
  const root = tempProject(context, {
    ...project,
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['**/*.ts'] }),
    ...files,
  });
  const result = run(root, 'sec', '--json', '--include-contextual');
  const secrets = securityFindings(result.stdout).filter((finding) =>
    ['hardcoded-secret', 'committed-secret'].includes(finding.ruleId),
  );
  for (const [file, expected] of Object.entries(paths)) {
    const confirmations = secrets
      .filter((finding) => finding.file === file)
      .map((finding) => finding.confidence === 'confirmed');
    assert.ok(confirmations.length > 0, file);
    assert.deepEqual(
      confirmations,
      confirmations.map(() => expected),
      file,
    );
  }
});
