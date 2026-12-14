import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintWithoutTypes, stubs } from './helpers.js';

const ruleId = 'ldap-filter-injection';

const ldaptsStub = {
  ...stubs.express,
  'node_modules/ldapts/index.d.ts': [
    'export interface SearchOptions { filter?: string | object; scope?: string; attributes?: string[] }',
    'export class EqualityFilter { constructor(options: { attribute: string; value: string }); }',
    'export class Client { constructor(options: { url: string }); search(baseDN: string, options?: SearchOptions): Promise<unknown>; }',
  ].join('\n'),
  'node_modules/ldapjs/index.d.ts': [
    'export interface Client { search(base: string, options: { filter?: string }, cb?: () => void): void; }',
    'export function createClient(options: { url: string }): Client;',
  ].join('\n'),
  'node_modules/ldap-escape/index.d.ts': [
    'export function filter(strings: TemplateStringsArray, ...values: unknown[]): string;',
    'export function dn(strings: TemplateStringsArray, ...values: unknown[]): string;',
  ].join('\n'),
};

const expressRoute = (body: string, preamble = '') =>
  [
    "import express from 'express';",
    preamble,
    'const app = express();',
    `app.get('/users', async (req, res) => { ${body} });`,
  ].join('\n');

test('reports request data interpolated or concatenated into ldapts and ldapjs search filters', () => {
  const ldaptsTemplate = expressRoute(
    'await client.search("dc=example,dc=com", { filter: `(uid=${req.query.user})` });',
    "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
  );
  const findings1 = lint(ldaptsTemplate, ldaptsStub).filter((f) => f.ruleId === ruleId);
  assert.equal(findings1.length, 1);
  assert.deepEqual([findings1[0].line, findings1[0].column], [5, 92]);
  assert.equal(lintWithoutTypes(ldaptsTemplate).filter((f) => f.ruleId === ruleId).length, 1);

  const ldaptsConcat = expressRoute(
    'await client.search("dc=example,dc=com", { filter: "(uid=" + req.query.user + ")" });',
    "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
  );
  assert.equal(lint(ldaptsConcat, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);

  const ldapjsSearch = expressRoute(
    'client.search("dc=example,dc=com", { filter: `(mail=${req.query.email})` });',
    "import ldap from 'ldapjs';\nconst client = ldap.createClient({ url: 'ldap://localhost' });",
  );
  assert.equal(lint(ldapjsSearch, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);
  assert.equal(lintWithoutTypes(ldapjsSearch).filter((f) => f.ruleId === ruleId).length, 1);
});

test('keeps constant filters, filter builders, and RFC 4515 filter escaping quiet', () => {
  const safeCases = [
    expressRoute(
      'await client.search("dc=example,dc=com", { filter: "(objectClass=*)" });',
      "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
    ),
    expressRoute(
      'await client.search("dc=example,dc=com", { filter: new EqualityFilter({ attribute: "uid", value: String(req.query.user) }) });',
      "import { Client, EqualityFilter } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
    ),
    expressRoute(
      'await client.search("dc=example,dc=com", { filter: ldapEscape.filter`(uid=${req.query.user})` });',
      "import { Client } from 'ldapts';\nimport * as ldapEscape from 'ldap-escape';\nconst client = new Client({ url: 'ldap://localhost' });",
    ),
    expressRoute(
      'const escaped = String(req.query.user).replace(/[\\\\*()\\0]/g, "\\\\2a"); await client.search("dc=example,dc=com", { filter: `(uid=${escaped})` });',
      "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
    ),
    expressRoute(
      'await client.search(`uid=${req.query.user},dc=example,dc=com`, { filter: "(objectClass=*)" });',
      "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
    ),
    expressRoute(
      'await otherClient.search("dc=example,dc=com", { filter: `(uid=${req.query.user})` });',
      'declare const otherClient: { search(base: string, opts: { filter: string }): Promise<unknown> };',
    ),
    [
      "import { Client } from 'ldapts';",
      "const client = new Client({ url: 'ldap://localhost' });",
      'export async function findUser(uid: string) { await client.search("dc=example,dc=com", { filter: `(uid=${uid})` }); }',
    ].join('\n'),
  ];
  for (const source of safeCases) {
    assert.equal(lint(source, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 0, source);
  }
});

test('treats DN escaping and incomplete regex escaping as unsafe for LDAP filters', () => {
  const dnEscaped = expressRoute(
    'await client.search("dc=example,dc=com", { filter: ldapEscape.dn`(uid=${req.query.user})` });',
    "import { Client } from 'ldapts';\nimport * as ldapEscape from 'ldap-escape';\nconst client = new Client({ url: 'ldap://localhost' });",
  );
  assert.equal(lint(dnEscaped, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);

  const missingNul = expressRoute(
    'const escaped = String(req.query.user).replace(/[\\\\*()]/g, "\\\\$&"); await client.search("dc=example,dc=com", { filter: `(uid=${escaped})` });',
    "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
  );
  assert.equal(lint(missingNul, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);

  const negatedClass = expressRoute(
    'const escaped = String(req.query.user).replace(/[^\\\\*()\\0]/g, ""); await client.search("dc=example,dc=com", { filter: `(uid=${escaped})` });',
    "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });",
  );
  assert.equal(lint(negatedClass, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);
});

test('only accepts a complete global LDAP class with a safe replacement', () => {
  const source = expressRoute(
    [
      String.raw`const name = String(req.query.user);`,
      String.raw`client.search('', { filter: name.replace(/[\\*()\0]/g, '') });`,
      String.raw`client.search('', { filter: name.replace(/[\\*()\0]/g, '$&') });`,
      String.raw`client.search('', { filter: name.replace(/[\\*()\0]/g, '\\$&') });`,
      String.raw`client.search('', { filter: name.replace(/[\\*()\0]/gy, '') });`,
      String.raw`client.search('', { filter: name.replace(/[\\*][()\0]/g, '') });`,
      String.raw`client.search('', { filter: name.replace(/[\\*()\\0]/g, '') });`,
    ].join('\n'),
    "import { Client } from 'ldapts'; const client = new Client({ url: 'ldap://localhost' });",
  );
  assert.deepEqual(
    lint(source, ldaptsStub)
      .filter((finding) => finding.ruleId === ruleId)
      .map((finding) => finding.line),
    [6, 7, 8, 9, 10],
  );
});

test('cyclic LDAP options still expose the explicit filter', () => {
  const source = expressRoute(
    "const first = { filter: req.query.name, ...second }; const second = { ...first }; client.search('', first);",
    "import { Client } from 'ldapts'; const client = new Client({ url: 'ldap://localhost' });",
  );
  assert.equal(lint(source, ldaptsStub).filter((finding) => finding.ruleId === ruleId).length, 1);
});

test('uses a later literal spread filter', () => {
  const preamble = "import { Client } from 'ldapts';\nconst client = new Client({ url: 'ldap://localhost' });";
  const overridden = expressRoute(
    'await client.search("dc=example,dc=com", { filter: `(uid=${req.query.user})`, ...{ filter: "(objectClass=*)" } });',
    preamble,
  );
  assert.equal(lint(overridden, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 0);
  const overriding = expressRoute(
    'await client.search("dc=example,dc=com", { ...{ filter: "(x)" }, filter: `(uid=${req.query.user})` });',
    preamble,
  );
  assert.equal(lint(overriding, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);
});

test('resolves repeated spread layers without exponential traversal', () => {
  const layers = Array.from({ length: 40 }, (_, index) => {
    const previous = index === 0 ? 'base' : `layer${index}`;
    return `const layer${index + 1} = { ...${previous}, ...${previous} };`;
  });
  const source = expressRoute(
    'await client.search("dc=example,dc=com", { filter: `(uid=${req.query.user})`, ...layer40 });',
    [
      "import { Client } from 'ldapts';",
      "const client = new Client({ url: 'ldap://localhost' });",
      'const base = {};',
      ...layers,
    ].join('\n'),
  );
  assert.equal(lint(source, ldaptsStub).filter((f) => f.ruleId === ruleId).length, 1);
});
