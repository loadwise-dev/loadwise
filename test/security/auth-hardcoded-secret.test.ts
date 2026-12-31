import { spawnSync } from 'node:child_process';
import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import type { Finding } from '../../lib/shared/types.js';
import { readRuleData } from '../../lib/shared/rule-data.js';
import { generatedPrivateKeys } from './generated-keys.js';
import { cliPath } from './helpers.js';
import { tempProject } from '../shared/temp-project.js';

const { providerTokenEvidence } = readRuleData<{ providerTokenEvidence: string }>('policy.json');

// Confirmation depends on the file's path from its repository root, so these scans run on a project outside this
// repository, whose test folder would make every fixture a sample.
function scannedSecretFindings(context: TestContext, files: Record<string, string>, file: string): Finding[] {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { types: [] }, include: ['**/*.ts'] }),
    ...files,
  });
  const result = spawnSync(process.execPath, [cliPath, 'sec', '--json', '--include-contextual'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
  });
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  return findings.filter((finding) => finding.ruleId === 'hardcoded-secret' && finding.file === file);
}

const stripeKey = 'sk_live_' + 'q7Zr3KvX9mBw2LdT5nYc8HfJ';
const privateKeyBody = 'MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj';

test('provider tokens and complete keys are confirmed; truncated keys, placeholders and named values are not', (context) => {
  const { rsaPkcs8, ed25519 } = generatedPrivateKeys();
  const source = [
    `export const stripe = '${stripeKey}';`,
    `export const pem = '-----BEGIN RSA PRIVATE KEY-----\\n${privateKeyBody}\\n-----END RSA PRIVATE KEY-----';`,
    "export const config = { jwtSecret: 'Xk9$mP2vQ7wLz4Rt' };",
    `export const rsa = ${JSON.stringify(rsaPkcs8)};`,
    `export const ed = ${JSON.stringify(ed25519)};`,
    `export const privateKeyDataHolder = ${JSON.stringify(rsaPkcs8)};`,
    `export const certificate = { samplePrivateKey: ${JSON.stringify(ed25519)} };`,
  ].join('\n');
  const findings = scannedSecretFindings(context, { 'main.ts': source }, 'main.ts');
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.confidence]),
    [
      [1, 'confirmed'],
      [2, undefined],
      [3, undefined],
      [4, 'confirmed'],
      [5, 'confirmed'],
      [6, undefined],
      [7, undefined],
    ],
  );
  assert.equal(findings[0].confidenceReason, providerTokenEvidence);
  assert.match(findings[3].confidenceReason ?? '', /complete key/);
});

test('a provider token in an example, demo or fixture file is reported but not confirmed', (context) => {
  const source = `export const stripe = '${stripeKey}';`;
  const filenames = ['examples/client.ts', 'demo/app.ts', 'src/client.example.ts', 'fixtures/keys.ts', 'src/client.ts'];
  const confidences = filenames.map((filename) => {
    const findings = scannedSecretFindings(context, { [filename]: source }, filename);
    assert.equal(findings.length, 1, filename);
    return findings[0].confidence;
  });
  assert.deepEqual(confidences, [undefined, undefined, undefined, undefined, 'confirmed']);
});
