import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  appendedUrlPart,
  beginsLocalPath,
  fixesUrlHost,
  startsWithFixedOrigin,
} from '../../lib/security/taint/url-concatenation.js';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

test('a fixed origin, a local path, a relative segment or a query start fixes the host', () => {
  for (const prefix of [
    'https://app.example/',
    'https://app.example?next=',
    '/login?next=',
    '/ help',
    './callback?',
    'original/',
    'café/',
    '?next=',
    '#',
    '//cdn.example?v=',
  ])
    assert.equal(fixesUrlHost(prefix), true, prefix);
  for (const prefix of [
    '',
    'https://',
    'https://app.example',
    '//',
    '/\\',
    '/\t/',
    '/\x01/',
    '\x01/path/',
    '\x00?next=',
    'app.example:',
    ' //',
    '/',
  ])
    assert.equal(fixesUrlHost(prefix), false, JSON.stringify(prefix));
});

test('the appended part follows the literal prefix and the text after a runtime base', () => {
  assert.equal(appendedUrlPart('https://'), 'host');
  assert.equal(appendedUrlPart('https://app.'), 'host');
  assert.equal(appendedUrlPart(''), 'whole');
  assert.equal(appendedUrlPart('/path/'), 'path');
  // `${base}?next=${value}` and `${base}#${value}`: whatever the base holds, the value is query or fragment.
  assert.equal(appendedUrlPart('', '?next='), 'path');
  assert.equal(appendedUrlPart('', '#'), 'path');
  assert.equal(appendedUrlPart('', '/'), 'path');
  assert.equal(appendedUrlPart('', '/files/'), 'path');
  // Directly after a runtime base, or after a separator that can still continue a host.
  assert.equal(appendedUrlPart('', ''), 'whole');
  assert.equal(appendedUrlPart('', '//'), 'whole');
  assert.equal(appendedUrlPart('https://', ''), 'host');
});

test('a local path needs one slash and a character a browser keeps', () => {
  assert.equal(beginsLocalPath('/a'), true);
  for (const text of ['/', '//a', '/\\a', '/\ta', '/\na', 'a/']) assert.equal(beginsLocalPath(text), false, text);
  assert.equal(startsWithFixedOrigin('https://app.example#'), true);
  assert.equal(startsWithFixedOrigin('https://app.example'), false);
});

const redirectRoute = (body: string, preamble = '') =>
  [
    "import express from 'express';",
    'declare const env: { PUBLIC_URL: string };',
    preamble,
    'const app = express();',
    `app.get('/go', (req, res) => { ${body} });`,
  ].join('\n');

function ruleFindings(ruleId: string, source: string) {
  return lintBothWays(source, stubs.express).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

test('a value after a query start that follows a runtime base cannot redirect elsewhere', () => {
  assert.equal(
    ruleFindings('open-redirect', redirectRoute('res.redirect(`${env.PUBLIC_URL}?next=${req.query.next}`);')).length,
    0,
  );
  assert.equal(
    ruleFindings('open-redirect', redirectRoute("res.redirect(env.PUBLIC_URL + '#' + req.query.tab);")).length,
    0,
  );
  assert.equal(
    ruleFindings('open-redirect', redirectRoute('res.redirect(`${env.PUBLIC_URL}${req.query.next}`);')).length,
    1,
  );
});

test('a request URL whose host is fixed before a query start is not request forgery', () => {
  const route = (call: string) =>
    redirectRoute(`await fetch(${call});`).replace('(req, res) =>', 'async (req, res) =>');
  assert.equal(ruleFindings('ssrf-request-url', route('`${env.PUBLIC_URL}?q=${req.query.q}`')).length, 0);
  assert.equal(ruleFindings('ssrf-request-url', route('`${req.query.host}?q=1`')).length, 1);
});
