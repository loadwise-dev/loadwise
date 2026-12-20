import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash, createPrivateKey, generateKeyPairSync, randomBytes } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { parseSecReport } from './helpers.js';
import { checkSecrets } from '../../lib/security/files/secrets.js';
import { checkCompose } from '../../lib/security/files/compose.js';
import { scanProjectFiles } from '../../lib/security/files/index.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import type { LocatedFinding } from '../types/security.js';
import { tempProject } from '../shared/temp-project.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';
import { providerTokenEvidence } from '../../lib/shared/review-first-rules.js';
import { generatedPrivateKeys } from './generated-keys.js';

const { rsaPkcs8, rsaPkcs1, ed25519 } = generatedPrivateKeys();
const escapedPem = (pem: string) => JSON.stringify(pem.trimEnd());
// No run of the key body may appear in a finding.
function sharesKeyBody(output: string, pem: string) {
  const body = pem
    .split('\n')
    .filter((line) => line && !line.startsWith('-----'))
    .join('');
  for (let start = 0; start + 12 <= body.length; start += 12)
    if (output.includes(body.slice(start, start + 12))) return true;
  return false;
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
// Built at run time so this file holds no token-shaped literal.
const randomBody = (length: number) => 'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIyN0'.repeat(2).slice(0, length);
const awsKey = 'AKIA' + 'Q7ZR3KVX9MBW2LDT'.slice(0, 16);
const githubToken = 'ghp_' + randomBody(36);
const stripeKey = 'sk_live_' + randomBody(26);
const realPassword = 'k3Jf9xQ2mZ7vB5nL';

function findingMatching(findings: Finding[], pattern: RegExp): Finding {
  const found = findings.find((finding) => pattern.test(finding.message));
  assert.ok(found, `no finding matches ${pattern}`);
  return found;
}

function ruleIds(findings: Finding[]) {
  return findings.map((finding: Finding) => finding.ruleId);
}

test('escaped quotes in env values do not hide the rest of the value', () => {
  const findings = checkSecrets('.env', `JWT_SECRET="ab\\"${realPassword}" # trailing note`);
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /19 characters/);
  assert.ok(!JSON.stringify(findings).includes(realPassword));
});

test('a tracked .env value for a secret-looking key is reported without any of its characters', () => {
  const findings = checkSecrets('.env', `NODE_ENV=production\nJWT_SECRET=${realPassword}\nPORT=3000\n`);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 2);
  assert.match(findings[0].message, /"JWT_SECRET" \(16 characters\)/);
  assert.ok(!JSON.stringify(findings).includes(realPassword.slice(0, 2)));
});

test('a provider token in a secret-looking key shows only its public type marker', () => {
  const [finding] = checkSecrets('.env', `GITHUB_TOKEN=${githubToken}`);
  assert.equal(finding.message, 'GitHub token (ghp_…) is stored in a project file.');
});

test('provider tokens and complete private keys are confirmed; truncated keys and generic env values are not', () => {
  const truncated = '-----BEGIN PRIVATE KEY-----\n' + randomBody(64) + '\n-----END PRIVATE KEY-----';
  const text = `GITHUB_TOKEN=${githubToken}\nJWT_SECRET=${realPassword}\nKEY="${truncated}"\nREAL=${escapedPem(rsaPkcs8)}`;
  const findings = checkSecrets('.env', text);
  assert.deepEqual(
    findings.map((finding) => [finding.line, finding.confidence]),
    [
      [3, undefined],
      [6, 'confirmed'],
      [1, 'confirmed'],
      [2, undefined],
    ],
  );
  assert.equal(findings[2].confidenceReason, providerTokenEvidence);
});

test('a private key is confirmed only when its body decodes to a complete key', () => {
  for (const [name, pem] of Object.entries({ rsaPkcs8, rsaPkcs1, ed25519 })) {
    const [finding] = checkSecrets('keys/server.pem', pem);
    assert.equal(finding.confidence, 'confirmed', name);
    assert.equal(sharesKeyBody(JSON.stringify(finding), pem), false, name);
  }
  const lines = rsaPkcs8.trimEnd().split('\n');
  const cut = [...lines.slice(0, 4), lines.at(-1)].join('\n');
  const dokployPlaceholder = `const privateKeyDataHolder = "-----BEGIN PRIVATE KEY-----\\n${'MIIFRDCCAyyg' + randomBody(116)}\\n-----END PRIVATE KEY-----";`;
  const named = `const examplePrivateKey = \`${rsaPkcs8}\`;`;
  for (const [name, text] of Object.entries({ cut, dokployPlaceholder, named })) {
    const findings = checkSecrets('src/certificates.tsx', text);
    assert.equal(findings.length, 1, name);
    assert.equal(findings[0].confidence, undefined, name);
  }
});

// Synthetic key containers, built from random bytes at run time so the tests commit no key material.
function pemBlock(label: string, bytes: Buffer) {
  const lines = bytes.toString('base64').match(/.{1,64}/g) ?? [];
  return `-----BEGIN ${label}-----\n${lines.join('\n')}\n-----END ${label}-----\n`;
}

function sshString(content: Buffer | string) {
  const value = Buffer.from(content);
  const length = Buffer.alloc(4);
  length.writeUInt32BE(value.length);
  return Buffer.concat([length, value]);
}

function openSshKey(keyCount: number, privateSection: Buffer) {
  const count = Buffer.alloc(4);
  count.writeUInt32BE(keyCount);
  const publicKeys = Array.from({ length: keyCount }, () => sshString(randomBytes(51)));
  const header = [Buffer.from('openssh-key-v1\0', 'latin1'), sshString('none'), sshString('none'), sshString('')];
  return pemBlock('OPENSSH PRIVATE KEY', Buffer.concat([...header, count, ...publicKeys, sshString(privateSection)]));
}

// A new-format OpenPGP packet whose body is `length` random bytes.
function pgpPacket(packetTag: number, length: number) {
  return Buffer.concat([Buffer.from([0xc0 | packetTag, length]), randomBytes(length)]);
}

const pgpBlock = (packet: Buffer) =>
  `-----BEGIN PGP PRIVATE KEY BLOCK-----\n\n${packet.toString('base64')}\n-----END PGP PRIVATE KEY BLOCK-----\n`;

test('a private key header is confirmed only over private key material', () => {
  const checkInteger = randomBytes(4);
  const privateSection = Buffer.concat([checkInteger, checkInteger, randomBytes(24)]);
  const publicKey = generateKeyPairSync('ed25519').publicKey.export({ type: 'spki', format: 'der' });
  const encrypted = createPrivateKey(rsaPkcs8).export({
    type: 'pkcs8',
    format: 'pem',
    cipher: 'aes-256-cbc',
    passphrase: 'test passphrase',
  });
  const confirmed = {
    openSsh: openSshKey(1, privateSection),
    pgpSecretKey: pgpBlock(pgpPacket(5, 60)),
    encryptedPkcs8: encrypted.toString(),
  };
  const unconfirmed = {
    publicKeyUnderPrivateHeader: pemBlock('PRIVATE KEY', publicKey),
    openSshWithoutKeys: openSshKey(0, Buffer.alloc(0)),
    openSshUnequalCheckIntegers: openSshKey(1, Buffer.concat([randomBytes(8), randomBytes(24)])),
    pgpUserIdOnly: pgpBlock(pgpPacket(13, 60)),
  };
  for (const [name, pem] of Object.entries(confirmed)) {
    const findings = checkSecrets('keys/server.pem', pem);
    assert.equal(findings.length, 1, name);
    assert.equal(findings[0].confidence, 'confirmed', name);
  }
  for (const [name, pem] of Object.entries(unconfirmed)) {
    const findings = checkSecrets('keys/server.pem', pem);
    assert.equal(findings.length, 1, name);
    assert.equal(findings[0].confidence, undefined, name);
  }
});

test('only the name bound to a key block can mark it as a placeholder', () => {
  const confidenceOf = (prefix: string) => {
    const findings = checkSecrets('src/keys.ts', `${prefix}${escapedPem(rsaPkcs8)} });`);
    assert.equal(findings.length, 1, prefix);
    return findings[0].confidence;
  };
  assert.equal(confidenceOf('JSON.stringify({ stakeholder: 0, privateKey: '), 'confirmed');
  assert.equal(confidenceOf('JSON.stringify({ placeholder: 0, privateKey: '), 'confirmed');
  assert.equal(confidenceOf('JSON.stringify({ stakeholder: 0, keyPlaceholder: '), undefined);
  assert.equal(confidenceOf('JSON.stringify({ private_key_example: '), undefined);
});

test('outside a repository, sample folders are judged from the scanned folder', (context) => {
  const root = tempProject(context, { 'examples/server.pem': rsaPkcs8, 'keys/server.pem': rsaPkcs8 });
  const confidences = scanProjectFiles([root])
    .findings.filter(({ ruleId }) => ruleId === 'committed-secret')
    .map(({ file, confidence }) => [path.basename(path.dirname(file ?? '')), confidence]);
  assert.deepEqual(confidences.sort(), [
    ['examples', undefined],
    ['keys', 'confirmed'],
  ]);
});

test('credentials under example, demo, sample, test or fixture paths are not confirmed', () => {
  for (const file of [
    'docker-examples/app/.env',
    'examples/api.yaml',
    'demo/config.json',
    'samples/k.pem',
    'src/app.example.json',
    'fixtures/keys.pem',
  ]) {
    const findings = checkSecrets(file, `token: ${githubToken}\n${rsaPkcs8}`);
    assert.equal(findings.length, 2, file);
    assert.ok(
      findings.every((finding) => finding.confidence === undefined),
      file,
    );
  }
  assert.ok(
    checkSecrets('config/api.yaml', `token: ${githubToken}`).every((finding) => finding.confidence === 'confirmed'),
  );
});

test('an eight-character password and a credentialed URL disclose no characters', () => {
  const password = 'Zq4!Wn8x';
  const [envFinding] = checkSecrets('.env', `DB_PASSWORD=${password}`);
  assert.equal(envFinding.message, 'Tracked env file holds a value for "DB_PASSWORD" (8 characters).');
  const [urlFinding] = checkSecrets('.env', `DATABASE_URL=postgres://app:${realPassword}@db.internal/app`);
  assert.equal(urlFinding.message, 'Tracked env file embeds credentials in "DATABASE_URL" (47 characters).');
  assert.ok(!JSON.stringify([envFinding, urlFinding]).includes('Zq4'));
});

test('placeholders, references, settings and public variables are not reported', () => {
  const lines = [
    'JWT_SECRET=changeme',
    'API_KEY=your-api-key-here',
    'DB_PASSWORD=${DB_PASSWORD}',
    'TOKEN=<token>',
    'SESSION_SECRET=dummy-session-secret',
    'AUTH_TOKEN=test-token-value',
    'JWT_SECRET_EXPIRY=' + realPassword,
    'NEXT_PUBLIC_MAPS_API_KEY=' + realPassword,
    'PASSWORD=short',
    'PRIVATE_KEY=/run/secrets/key',
  ];
  assert.deepEqual(checkSecrets('.env', lines.join('\n')), []);
});

test('pass, passphrase and key-pair names and a numbered secret name are secret keys', () => {
  const keys = ['DB_PASS', 'SMTP_PASS', 'DB_PASSPHRASE', 'ENCRYPTION_KEY', 'SIGNING_KEY', 'MASTER_KEY', 'JWT_SECRET2'];
  const lines = [...keys.map((key) => `${key}=${realPassword}`), `APP_KEY=base64:${randomBody(32)}`];
  assert.deepEqual(
    checkSecrets('.env', lines.join('\n')).map(({ line }) => line),
    [1, 2, 3, 4, 5, 6, 7, 8],
  );
  assert.deepEqual(checkSecrets('.env', `DB_PASS_FILE=${realPassword}`), []);
});

test('random values that start with a slash or contain a placeholder word are still secrets', () => {
  const lines = [
    `JWT_SECRET=/${randomBody(20)}/${randomBody(36).slice(14)}`,
    `SESSION_SECRET=${randomBody(6)}-dev-${randomBody(16).slice(8)}`,
    'DB_PASSWORD=/run/secrets/db',
    'AUTH_TOKEN=my-dev-token-value',
  ];
  assert.deepEqual(
    checkSecrets('.env', lines.join('\n')).map(({ line }) => line),
    [1, 2],
  );
});

test('a short password in a URL for a remote host is reported', () => {
  const remote = checkSecrets('.env', `DATABASE_URL=postgres://app:${randomBody(6)}@db.internal.corp:5432/app`);
  assert.equal(remote.length, 1);
  assert.equal(remote[0].contextualReason, undefined);
  assert.deepEqual(checkSecrets('.env', 'PROXY_URL=http://user:pass@proxy.internal.corp:8080'), []);
  assert.match(
    checkSecrets('.env', 'DATABASE_URL=postgres://postgres:postgres@localhost/app')[0].contextualReason ?? '',
    /local service/,
  );
});

test('quoted values and export prefixes are read', () => {
  const findings = checkSecrets('.env.production', `export STRIPE_SECRET="${realPassword}" # live\n`);
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /"STRIPE_SECRET"/);
});

test('database URLs with credentials are reported; local default credentials are contextual', () => {
  const remote = checkSecrets('.env', `DATABASE_URL=postgres://app:${realPassword}@db.internal:5432/app`);
  assert.equal(remote.length, 1);
  assert.equal(remote[0].contextualReason, undefined);
  assert.ok(!remote[0].message.includes(realPassword));
  const local = checkSecrets('.env', 'DATABASE_URL=postgres://postgres:postgres@localhost:5432/app');
  assert.equal(local.length, 1);
  assert.match(local[0].contextualReason ?? '', /local service/);
  assert.deepEqual(checkSecrets('.env', 'DATABASE_URL=postgres://user:${DB_PASSWORD}@db:5432/app'), []);
});

test('env templates leave short examples alone and still report provider tokens', () => {
  assert.deepEqual(
    checkSecrets('.env.example', `JWT_SECRET=${realPassword}\nDATABASE_URL=postgres://a:${realPassword}@h/d`),
    [],
  );
  assert.deepEqual(ruleIds(checkSecrets('.env.sample', `AWS_KEY=${awsKey}`)), ['committed-secret']);
});

test('env templates report strong named secrets and credentialed URLs without exposing values', () => {
  const randomSecret = randomBody(36);
  const embeddedPassword = randomBody(42).slice(3);
  const hexSecret = createHash('sha256').update('local-fixture-signing-key!').digest('hex');
  const text = [
    'export AUTH_SECRET="' + randomSecret + '" # synthetic test secret',
    'DATABASE_URL=postgres://fixture:' + embeddedPassword + '@db.invalid/app',
    'SIGNING_SECRET=' + hexSecret,
    'JWT_SECRET=your-secret-value-for-this-example',
    'BUILD_TOKEN=' + 'Ab9'.repeat(12),
    'TEST_PASSWORD=short-fixture-password',
    'DATABASE_URL=postgres://postgres:postgres@localhost/app',
    'PUBLIC_MAPS_API_KEY=' + randomSecret,
    'AUTH_SECRET=' + '0123456789abcdef'.repeat(2),
    'JWT_SECRET=abcdefghijklmnopqrstuvwxyz',
  ].join('\n');
  const findings = checkSecrets('.env.example', text);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [1, 2, 3],
  );
  assert.match(findings[0].message, /AUTH_SECRET/);
  assert.match(findings[1].message, /embeds credentials/);
  assert.match(findings[2].message, /SIGNING_SECRET/);
  for (const credential of [randomSecret, embeddedPassword, hexSecret])
    assert.ok(!JSON.stringify(findings).includes(credential));
});

test('only default credentials on a local host get the local-service exception', () => {
  const findingsFor = (credentials: string, host: string) =>
    checkSecrets('.env', `DATABASE_URL=postgres://${credentials}@${host}/app`);
  for (const [credentials, host] of [
    ['postgres:postgres', 'db.internal'],
    ['postgres:postgres', '[2001:db8::1]'],
    [`app:${realPassword}`, 'localhost'],
  ]) {
    const findings = findingsFor(credentials, host);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].contextualReason, undefined);
  }
  assert.match(findingsFor('postgres:postgres', '[::1]')[0].contextualReason ?? '', /local service/);
  assert.deepEqual(findingsFor('app:changeme', 'localhost'), []);
});

test('a high-entropy lowercase template secret also counts in a localhost URL', () => {
  const password = 'qwertyuiopasdfghjklzxcvbnm';
  const findings = checkSecrets(
    '.env.example',
    ['SIGNING_SECRET=' + password, 'DATABASE_URL=postgres://' + password + ':' + password + '@localhost/app'].join(
      '\n',
    ),
  );
  assert.equal(findings.length, 2);
  assert.ok(findings.every(({ contextualReason }) => contextualReason === undefined));
});

test('a test env file is contextual', () => {
  const [finding] = checkSecrets('.env.test', `JWT_SECRET=${realPassword}`);
  assert.equal(finding.contextualReason, 'Test environment file.');
});

test('template samples are contextual; a third-party client secret in a template stays default', () => {
  const secret = randomBody(40);
  const text = [
    '# THIS IS A SAMPLE KEY AND SHOULD NEVER BE USED FOR PRODUCTION',
    'SIGNING_SECRET=' + secret,
    '',
    'ENCRYPTION_SECRET=' + secret,
    '',
    '# Optional OAuth app',
    'GITHUB_CLIENT_ID=' + randomBody(20),
    '',
    'GITHUB_CLIENT_SECRET=' + secret,
  ].join('\n');
  for (const name of ['.env.example', '.env.example.development']) {
    const reasons = checkSecrets(name, text).map(({ line, contextualReason }) => [line, contextualReason ? 'C' : 'D']);
    assert.deepEqual(reasons, [
      [2, 'C'],
      [4, 'C'],
      [9, 'D'],
    ]);
  }
});

test('a localhost development certificate key is contextual and not confirmed', () => {
  const [local] = checkSecrets('localhost.pem', rsaPkcs8);
  assert.equal(local.contextualReason, 'Private key of a localhost development certificate.');
  assert.equal(local.confidence, undefined);
  const [server] = checkSecrets('server.key', rsaPkcs8);
  assert.equal(server.contextualReason, undefined);
  assert.equal(server.confidence, 'confirmed');
});

test('high-confidence token formats are reported anywhere, never with the full value', () => {
  const text = [awsKey, githubToken, stripeKey].map((token, index) => `const key${index} = '${token}';`).join('\n');
  const findings = checkSecrets('src/config.ts', text);
  assert.equal(findings.length, 3);
  for (const token of [awsKey, githubToken, stripeKey]) assert.ok(!JSON.stringify(findings).includes(token));
  assert.match(findings[0].message, /AWS access key id \(AKIA…\)/);
  // `--changed-since` also scans untracked files, so the message does not claim the file is committed.
  assert.ok(findings.every(({ message }) => message.endsWith('is stored in a project file.')));
});

test('only a matching Firebase Web client configuration makes its Google API key contextual', () => {
  const key = 'AIza' + randomBody(35);
  const secondaryKey = 'AIza' + randomBody(35).slice(1) + '9';
  const config = {
    apiKey: key,
    authDomain: 'fixture-app.firebaseapp.com',
    projectId: 'fixture-app',
    appId: '1:12345:web:abcd',
  };
  const line = (value: object) => "VITE_APP_FIREBASE_CONFIG='" + JSON.stringify(value) + "'";
  const [firebase, secondary] = checkSecrets('.env.production', line({ ...config, secondaryKey }));
  assert.match(firebase.contextualReason ?? '', /Firebase Web/);
  assert.equal(secondary.contextualReason, undefined);
  assert.ok(!JSON.stringify([firebase, secondary]).includes(key));
  const duplicates = checkSecrets('.env.production', line({ ...config, otherKey: key }));
  assert.deepEqual(
    duplicates.map(({ contextualReason }) => contextualReason),
    [undefined, undefined],
  );
  assert.equal(
    checkSecrets('.env.production', line({ ...config, authDomain: 'other.firebaseapp.com' }))[0].contextualReason,
    undefined,
  );
  assert.equal(checkSecrets('.env.production', 'GOOGLE_API_KEY=' + key)[0].contextualReason, undefined);
  assert.equal(checkSecrets('server/config.json', JSON.stringify(config))[0].contextualReason, undefined);
});

test('sample tokens and private key headers without a body are not reported', () => {
  const text = [
    "const docs = 'AKIAIOSFODNN7EXAMPLE';",
    "const dummy = 'sk_live_" + 'x'.repeat(26) + "';",
    "const header = '-----BEGIN PRIVATE KEY-----';",
    'const regex = /-----BEGIN (RSA )?PRIVATE KEY-----/;',
  ].join('\n');
  assert.deepEqual(checkSecrets('src/keys.ts', text), []);
});

test('a private key block is reported without printing it', () => {
  const body = randomBody(60);
  const findings = checkSecrets(
    'deploy/key.txt',
    `-----BEGIN RSA PRIVATE KEY-----\n${body}\n-----END RSA PRIVATE KEY-----`,
  );
  assert.equal(findings.length, 1);
  assert.ok(!JSON.stringify(findings).includes(body));
});

test('an OpenPGP private key block with or without armor headers is reported', () => {
  const body = randomBody(60);
  for (const headers of ['', 'Version: Example 1.0\nComment: fixture only\n']) {
    const findings = checkSecrets('keys/release.asc', `-----BEGIN PGP PRIVATE KEY BLOCK-----\n${headers}\n${body}\n`);
    assert.deepEqual(
      findings.map(({ line, column }) => [line, column]),
      [[1, 1]],
      headers,
    );
  }
});

test('many private key blocks keep their line and column and are scanned in linear time', () => {
  const label = 'PRIVATE KEY';
  const block = `  -----BEGIN ${label}-----\n${randomBody(60)}\n-----END ${label}-----\n`;
  const lineOf = (scale: number) => checkSecrets('keys.txt', block.repeat(2000 * scale)).map(({ line }) => line);
  const blockLines = 3;
  for (const scale of [1, 2])
    assert.deepEqual(
      lineOf(scale),
      Array.from({ length: 2000 * scale }, (_, index) => index * blockLines + 1),
    );
  assert.equal(checkSecrets('keys.txt', 'a\n' + block)[0].column, 3);
  assertLinearTime((scale) => lineOf(scale));
});

test('quoted Compose list items retain embedded hashes and ignore trailing comments', () => {
  const source = [
    'services:',
    '  api:',
    '    environment:',
    '      - "API_TOKEN=" # intentionally empty',
    `      - "API_KEY=${realPassword} # kept" # ignored`,
  ].join('\n');
  const findings = checkCompose(source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].message.includes(`(${realPassword.length + ' # kept'.length} characters)`));
});

test('compose environment secrets are reported with their length only', () => {
  const text = [
    'services:',
    '  api:',
    '    image: api',
    '    environment:',
    `      - JWT_SECRET=${realPassword}`,
    '      - DB_PASSWORD=${DB_PASSWORD}',
    '      - NODE_ENV=production',
    '  worker:',
    '    environment:',
    `      API_KEY: ${realPassword}`,
    '      LOG_LEVEL: debug',
    '    labels:',
    `      SECRET_LABEL: ${realPassword}`,
  ].join('\n');
  const findings = checkCompose(text);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 10],
  );
  assert.ok(!JSON.stringify(findings).includes(realPassword));
  assert.deepEqual(
    findings.map(({ message }) => message),
    ['JWT_SECRET', 'API_KEY'].map(
      (key) =>
        `Compose environment sets "${key}" to a literal value (${realPassword.length} characters). Read it from an env file or a secret instead.`,
    ),
  );

  const flowText = [
    'services:',
    '  app:',
    '    image: app',
    `    environment: { API_TOKEN: "${realPassword}", LOG_LEVEL: "info" }`,
    '  passthrough:',
    '    image: app',
    '    environment: { API_TOKEN }',
  ].join('\n');
  const flowFindings = checkCompose(flowText);
  assert.deepEqual(
    flowFindings.map((finding) => [finding.ruleId, finding.line]),
    [['compose-hardcoded-secret', 4]],
  );
  assert.ok(!JSON.stringify(flowFindings).includes(realPassword));

  const flowAt = (entries: string) =>
    checkCompose(['services:', '  app:', '    image: app', `    environment: ${entries}`].join('\n'));
  assert.equal(flowAt('{ API_TOKEN: null } # keep unset }').length, 0);
  assert.equal(flowAt(`{ NAME: O'Reilly, NOTE: 'hello, API_TOKEN: ${realPassword}' }`).length, 0);
  assert.equal(flowAt('{ API_TOKEN: "\\x24API_TOKEN_FILE" }').length, 0);
  assert.equal(flowAt(`{ NAME: service # note, API_TOKEN: ${realPassword} }`).length, 0);
  assert.equal(flowAt('{ API_TOKEN: &ref $API_TOKEN }').length, 0);
  assert.equal(flowAt(`{ API_TOKEN: &ref ${realPassword} }`).length, 1);
  assert.equal(
    flowAt(`{ API_TOKEN: "\\x${realPassword.charCodeAt(0).toString(16)}${realPassword.slice(1)}" }`).length,
    1,
  );

  const blockScalarText = [
    'services:',
    '  app:',
    '    image: app',
    '    labels:',
    '      help: |',
    '        environment: { API_TOKEN: documentation-only }',
    `    environment: { API_TOKEN: "${realPassword}" }`,
  ].join('\n');
  assert.deepEqual(
    checkCompose(blockScalarText).map((finding) => finding.line),
    [7],
  );
});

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
  const run = spawnSync(process.execPath, [bin, 'sec', '--json'], { cwd: root, encoding: 'utf8', windowsHide: true });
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

test('default development passwords in compose are contextual', () => {
  const findings = checkCompose('services:\n  db:\n    environment:\n      POSTGRES_PASSWORD: postgres\n');
  assert.equal(findings.length, 1);
  assert.match(findings[0].contextualReason ?? '', /local service/);
});

test('a column-0 comment keeps the datastore service, and a quoted value keeps its hash', () => {
  const commented = checkCompose(
    `services:\n  db:\n    image: postgres:16\n# local only\n    environment:\n      POSTGRES_PASSWORD: ${realPassword}\n`,
  );
  assert.equal(commented[0].contextualReason, 'Credentials of a local datastore container.');
  const quoted = '"' + randomBody(8) + ' #' + randomBody(16).slice(8) + '"';
  const hashed = checkCompose(`services:\n  api:\n    image: me/api:1\n    environment:\n      API_TOKEN: ${quoted}\n`);
  assert.match(hashed[0].message, /\(18 characters\)/);
  const trailing = checkCompose(
    `services:\n  api:\n    image: me/api:1\n    environment:\n      API_TOKEN: "${realPassword}" # rotated\n`,
  );
  assert.match(trailing[0].message, /\(16 characters\)/);
});

test('a secret-manager reference is not a committed value', () => {
  assert.deepEqual(
    checkSecrets('deployment/.env', 'export CLOUDFLARE_API_TOKEN="op://vault/item/field"\nDB_SECRET=vault://kv/app'),
    [],
  );
});

test('a key file named as a test fixture is contextual, a plain key file is not', () => {
  const key = `-----BEGIN PRIVATE KEY-----\n${'QUJD'.repeat(20)}\n-----END PRIVATE KEY-----`;
  assert.equal(checkSecrets('packages/e2e/test-keys.ts', key)[0].contextualReason, 'Test environment file.');
  assert.equal(checkSecrets('lib/insecurity.ts', key)[0].contextualReason, undefined);
  assert.equal(checkSecrets('artifacts/cert/server.key', key).length, 1);
});

test('a private key excerpt ending in an ellipsis is documentation, a complete body is reported', () => {
  const body = 'QUJD'.repeat(20);
  assert.deepEqual(checkSecrets('page.mdx', `KEY="-----BEGIN RSA PRIVATE KEY-----\n${body}...`), []);
  assert.equal(checkSecrets('page.mdx', `KEY="-----BEGIN RSA PRIVATE KEY-----\n${body}\n-----END`).length, 1);
});

test('an env file declaring a local or test NODE_ENV is contextual; a production one is not', () => {
  const entry = `AUTH_SECRET=${realPassword}`;
  const local = checkSecrets('apps/api/src/.env.agent', `NODE_ENV=local\n${entry}`);
  assert.equal(local[0].contextualReason, 'Local development environment file.');
  assert.equal(checkSecrets('.env', `NODE_ENV=production\n${entry}`)[0].contextualReason, undefined);
});

test('a word-only token body is a sample, a random body is reported', () => {
  assert.deepEqual(checkSecrets('scenario.ts', "const text = 'token: xoxp-test-slack-token'"), []);
  assert.equal(checkSecrets('scenario.ts', `const text = 'xoxp-${randomBody(12)}-${randomBody(12)}'`).length, 1);
});

test('provider-format tokens stay at default level in test files and dev env files; generic values and keys are contextual', () => {
  const key = `-----BEGIN PRIVATE KEY-----
${'QUJD'.repeat(20)}
-----END PRIVATE KEY-----`;
  const testSource = checkSecrets(
    'src/auth.test.ts',
    `const id = '${awsKey}'
${key}`,
  );
  assert.equal(findingMatching(testSource, /AWS/).contextualReason, undefined);
  assert.equal(findingMatching(testSource, /private key/).contextualReason, 'Test environment file.');
  const devEnv = checkSecrets(
    '.env',
    `NODE_ENV=development
STRIPE_KEY=${stripeKey}
AUTH_SECRET=${realPassword}`,
  );
  assert.equal(findingMatching(devEnv, /Stripe/).contextualReason, undefined);
  assert.match(findingMatching(devEnv, /AUTH_SECRET/).contextualReason ?? '', /development/);
});
