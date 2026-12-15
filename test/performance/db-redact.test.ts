import assert from 'node:assert/strict';
import test from 'node:test';
import { createRedactor, safeError, describeError, parseConnectionUrl } from '../../lib/performance/db/redact.js';

const user = 'sentinel_user';
const password = 'p@ss/w0rd:SENTINEL';
const host = 'sentinel-host.internal.example';
const url = `postgres://${user}:${encodeURIComponent(password)}@${host}:5432/app`;

test('parses user, decoded password, hosts and database from a connection URL', () => {
  assert.deepEqual(parseConnectionUrl(url), {
    scheme: 'postgres',
    user,
    rawUserInfo: `${user}:${encodeURIComponent(password)}`,
    password,
    querySecrets: [],
    hosts: [host],
    database: 'app',
  });
  const mongo = parseConnectionUrl('mongodb://u:p@h1.example:27017,[::1]:27018/shop?replicaSet=rs0');
  assert.ok(mongo);
  assert.deepEqual(mongo.hosts, ['h1.example', '::1']);
  assert.equal(mongo.database, 'shop');
  assert.equal(parseConnectionUrl('not a url'), undefined);
});

test('passwords containing query-like characters end at the authority separator', () => {
  const parsed = parseConnectionUrl('mysql://root:abc?x=y@db.local/app?token=a@b');
  assert.equal(parsed?.password, 'abc?x=y');
  assert.deepEqual(parsed?.hosts, ['db.local']);
  assert.equal(parsed?.database, 'app');
});

test('query-like passwords allow numeric prefixes and embedded @ before the host', () => {
  for (const candidate of ['12345?a=1', 'p?a=1@b']) {
    const parsed = parseConnectionUrl(`postgres://user:${candidate}@db.internal:5432/app?token=x@y`);
    assert.equal(parsed?.password, candidate);
    assert.deepEqual(parsed?.hosts, ['db.internal']);
    assert.equal(parsed?.database, 'app');
  }
});

test('an unencoded @ in the password stays in the user info', () => {
  const parsed = parseConnectionUrl('mysql://root:a@b@db.local/app');
  assert.ok(parsed);
  assert.equal(parsed.password, 'a@b');
  assert.deepEqual(parsed.hosts, ['db.local']);
});

test('redacts the URL, user, password and host in raw, encoded and decoded forms', () => {
  const redact = createRedactor({ url, user, password, hosts: [host] });
  const text = [
    url,
    `password authentication failed for user "${user}"`,
    `getaddrinfo ENOTFOUND ${host}`,
    encodeURIComponent(password),
    password,
    'connect ECONNREFUSED 10.20.30.40:5432',
    'connect ECONNREFUSED ::1:5432',
    'other.internal.example',
  ].join('\n');
  const result = redact(text);
  for (const secret of [user, password, encodeURIComponent(password), host, '10.20.30.40', '::1', 'internal.example']) {
    assert.ok(!result.includes(secret), `leaked ${secret}`);
  }
  assert.match(result, /\[redacted\]/);
});

test('safe errors carry only the code and redacted message, never the stack or connection object', () => {
  const redact = createRedactor({ url, user, password, hosts: [host] });
  const error = Object.assign(new Error(`connect to ${url} failed`), {
    code: 'ECONNREFUSED',
    client: { connectionString: url },
  });
  error.stack = `Error: ${url}\n    at secret (${host})`;
  const safe = safeError(error, redact);
  assert.deepEqual(Object.keys(safe), ['code', 'message']);
  assert.equal(safe.code, 'ECONNREFUSED');
  assert.ok(!JSON.stringify(safe).includes(user));
  assert.equal(describeError(error, redact), 'ECONNREFUSED: connect to [redacted] failed');
  assert.equal(describeError('plain', redact), 'plain');
});

test('very short values are redacted as whole tokens, not inside other words', () => {
  const redact = createRedactor({ user: 'u', password: 'p', hosts: ['db'] });
  assert.equal(
    redact('password authentication failed for user "u" at db:5432 during production'),
    'password authentication failed for user "[redacted]" at [redacted]:5432 during production',
  );
});

test('short tokens ignore case and bare IPv6 addresses do not consume adjacent prose', () => {
  const redact = createRedactor({ user: 'usr', password: 'xy', hosts: ['db'] });
  assert.equal(redact('USR XY Db dbname'), '[redacted] [redacted] [redacted] dbname');
  assert.equal(redact('At 12:30:00 from 2001:db8::1.'), 'At 12:30:00 from [redacted].');
  assert.equal(redact('::1 or fe80::1%eth0'), '[redacted] or [redacted]');
});

test('a user name and host are redacted as whole tokens, so they do not garble other words', () => {
  const redact = createRedactor({ user: 'postgres', password: 'hunter22', hosts: ['localhost'] });
  assert.equal(
    redact('EXPLAIN (GENERIC_PLAN) needs PostgreSQL 16; role "postgres" at localhost:5432 (hunter22x)'),
    'EXPLAIN (GENERIC_PLAN) needs PostgreSQL 16; role "[redacted]" at [redacted]:5432 ([redacted]x)',
  );
});

test('an error message that already starts with its code does not repeat it', () => {
  const missing = Object.assign(new Error("ENOENT: no such file or directory, open 'q.sql'"), { code: 'ENOENT' });
  assert.equal(
    describeError(missing, (text) => String(text)),
    "ENOENT: no such file or directory, open 'q.sql'",
  );
});

test('an @ inside the database path does not bypass host or password redaction', () => {
  const parsed = parseConnectionUrl('postgres://admin:topsecret@db.internal.example:5432/app@staging');
  assert.equal(parsed?.user, 'admin');
  assert.equal(parsed?.password, 'topsecret');
  assert.deepEqual(parsed?.hosts, ['db.internal.example']);
  assert.equal(parsed?.database, 'app@staging');
});

test('a / inside an unencoded password still ends the user info at the last @', () => {
  const parsed = parseConnectionUrl('postgres://admin:top/secret@db.internal.example:5432/app');
  assert.equal(parsed?.user, 'admin');
  assert.equal(parsed?.password, 'top/secret');
  assert.deepEqual(parsed?.hosts, ['db.internal.example']);
  assert.equal(parsed?.database, 'app');
});
