import assert from 'node:assert/strict';
import test from 'node:test';
import { redactExcerpt, redactedLine, withheldExcerptReason } from '../../../lib/shared/agent/excerpt-redaction.js';

// Synthetic values, split so the test source itself holds no credential-shaped literal.
const password = 'hunter2' + 'hunter2';
const base64Key = 'q8Zr3VbN1x' + 'Lk7Pw2Ys9Dm4Hf6Tg0Jc5Ue8Ra1Wn3Qo7Xi2Kb9Ml4Vd6Ep0';

function redacts(line: string): boolean {
  return redactExcerpt([line])[0] === redactedLine;
}

// Review fix: unquoted values, names the list missed, long keys under unknown names and windows opening inside a
// private key all reached excerpts.
test('unquoted credential values in YAML, compose, properties and shell files are redacted', () => {
  assert.ok(redacts(`POSTGRES_PASSWORD: ${password}`));
  assert.ok(redacts(`  - POSTGRES_PASSWORD=${password}`));
  assert.ok(redacts(`spring.datasource.password=${password}`));
  assert.ok(redacts('export API_KEY=abcdef123456'));
});

test('credential names beyond password, secret and token are redacted', () => {
  for (const name of ['DB_PASS', 'pass', 'signingKey', 'hmacKey', 'encryptionKey', 'masterKey', 'passphrase'])
    assert.ok(redacts(`${name}: "${password}"`), name);
});

test('quoted passphrases are hidden even when the first word is short', () => {
  for (const quote of ['"', "'", '`']) {
    assert.ok(redacts(`const passphrase = ${quote}my ${password}${quote};`));
    assert.ok(redacts(`"password": ${quote}  two words  ${quote}`));
  }
});

test('connection strings hide credentials and preserve ordinary service URLs', () => {
  for (const connection of [
    `postgres://sample:${password}@db.example.test/demo`,
    `redis://:${password}@cache.example.test/0`,
    `Server=db.example.test;User ID=sample;Pwd=${password};`,
    `host=db.example.test password='two words' dbname=demo`,
  ]) {
    assert.ok(redacts(`const connection = "${connection}";`));
  }
  assert.ok(!redacts('const endpoint = "https://service.example.test:8443/status";'));
});

test('sensitive filenames are recognized with either path separator on every host', () => {
  for (const file of ['C:\\app\\.env', 'app\\.npmrc', 'app/credentials.json']) {
    assert.ok(withheldExcerptReason('large-module', file));
  }
  assert.equal(withheldExcerptReason('large-module', 'app\\.env\\config.ts'), undefined);
});

test('a long base64 key under an unknown name is redacted', () => {
  assert.ok(redacts(`  "signingKey": "${base64Key}",`));
  assert.ok(redacts(`  "material": "${base64Key}",`));
});

test('private key blocks hide their markers and short body lines, even when the window ends early', () => {
  const before = 'const before = 1;';
  const after = 'const after = 2;';
  const block = ['-----BEGIN ENCRYPTED PRIVATE KEY-----', 'Zm9v', 'YmFy', '-----END ENCRYPTED PRIVATE KEY-----'];
  assert.deepEqual(redactExcerpt([before, ...block, after]), [before, ...block.map(() => redactedLine), after]);
  assert.deepEqual(redactExcerpt([before, ...block.slice(0, 2)]), [before, redactedLine, redactedLine]);
});

test('a window that opens inside a private key block hides every line up to its end', () => {
  const window = ['Zm9vYmFy', 'YmF6cXV4==', '-----END RSA PRIVATE KEY-----', 'const after = 1;'];
  assert.deepEqual(redactExcerpt(window), [redactedLine, redactedLine, redactedLine, 'const after = 1;']);
});

test('lines the scan flagged under a credential rule are redacted whatever they look like', () => {
  const window = ['const before = 1;', 'const value = lookup;', 'const after = 2;'];
  assert.deepEqual(redactExcerpt(window, 10, new Set([11])), ['const before = 1;', redactedLine, 'const after = 2;']);
});

test('code that only names a credential stays visible', () => {
  assert.ok(!redacts('const token = jwt.sign(payload, secret);'));
  assert.ok(!redacts('  password: string;'));
  assert.ok(!redacts('const apiKey = process.env.API_KEY;'));
  assert.ok(!redacts('export API_KEY=$API_KEY'));
  assert.ok(!redacts("router.post('/api/v1/organizations/members/invitations/accept', handler);"));
  assert.ok(!redacts('const passport = require("passport");'));
});
