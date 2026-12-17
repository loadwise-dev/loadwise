import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'open-redirect';

function findings(handlerBody: string, preamble = '') {
  const source = [
    "import express from 'express';",
    preamble,
    'const app = express();',
    `app.get('/:g', (req, res) => { ${handlerBody} });`,
  ].join('\n');
  return lintBothWays(source, stubs.express).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

// `GET //evil.example/x` makes the path a protocol-relative URL unless the route fixes its first segment.
test('a target that is the request own path is default unless the route fixes where it starts', () => {
  const [open] = findings("const next = req.path.replace(/^\\/old/, '/new'); res.redirect(next);");
  assert.ok(open);
  assert.equal(open.contextualReason, undefined);
  for (const body of [
    "res.redirect(req.path + '/');",
    "res.redirect(req.originalUrl.replace(/\\/size\\/\\w+/, ''));",
  ]) {
    const [finding] = findings(body);
    assert.ok(finding, body);
    assert.equal(finding.contextualReason, undefined, body);
  }
  const fixedRoute = [
    "import express from 'express';",
    'const app = express();',
    "app.get('/old/:g', (req, res) => { res.redirect(req.path.replace(/^\\/old/, '/new')); });",
  ].join('\n');
  const [onSite] = lintBothWays(fixedRoute, stubs.express).typed.filter(({ ruleId: rule }) => rule === ruleId);
  assert.match(onSite?.contextualReason ?? '', /request's own path/);
  assert.equal(findings("res.redirect('/base' + req.path);").length, 0);
  const [behindHost] = findings(
    'res.redirect(`https://www.${site.host}${req.path}`);',
    'declare const site: { host: string };',
  );
  assert.match(behindHost?.contextualReason ?? '', /request's own path/);
});

test('a tainted host before the request path still produces a default finding', () => {
  const [finding] = findings('res.redirect(`https://www.${req.query.host}${req.path}`);');
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
});

test('splitting a request URL identifies its path without proving same-origin redirection', () => {
  const source = [
    "const [path, search] = req.url.split('?', 2);",
    "let next: string; if (original) next = 'original'; else next = path;",
    "const target = next + '?' + new URLSearchParams(search).toString();",
    'res.redirect(target);',
  ].join('\n');
  const [ownPath] = findings(source);
  assert.equal(ownPath.contextualReason, undefined);
  assert.match(ownPath.message, /Removing the query string/);
  const [sliced] = findings("const [path] = req.url.split('?', 2); res.redirect(path.slice(1));");
  assert.ok(sliced && !sliced.contextualReason);
  for (const other of [
    source.replace('next = path', 'next = search'),
    source.replace('req.url', 'req.query.url'),
    source.replace("split('?', 2)", "split('/', 2)"),
  ]) {
    const [finding] = findings(other);
    assert.ok(finding, other);
    assert.doesNotMatch(finding.message, /Removing the query string/);
    assert.equal(finding.contextualReason, undefined, other);
  }
});

test('a template that opens with a constant string keeps the site fixed', () => {
  const preamble =
    "const MOBILE_REDIRECT = 'app.example:///oauth';\nconst build = (url: string) => `${MOBILE_REDIRECT}?${url}`;";
  assert.equal(findings('res.redirect(build(req.url));', preamble).length, 0);
});

test('redirect helpers need a fixed destination before the dynamic template part', () => {
  for (const [base, separator, expected] of [
    ['https://', '', 1],
    ['https://docs', '', 1],
    ['app.example:///oauth', '', 0],
    ['app.example:/oauth/', '', 0],
    ['app.example:/', '', 1],
    ['café/', '', 0],
    ['caf%C3%A9/', '', 0],
    ['/ help', '', 0],
    ['https:///docs', '', 1],
    ['https://docs.example', '/', 0],
    ['/docs', '?', 0],
    ['https://', 'docs.example/', 0],
  ] as const) {
    const preamble =
      'const BASE = ' + JSON.stringify(base) + '; const build = (value: string) => `${BASE}' + separator + '${value}`;';
    const locations = findings('res.redirect(build(req.query.next as string));', preamble).map(({ line, column }) => [
      line,
      column,
    ]);
    assert.deepEqual(locations, expected ? [[4, 32]] : [], base);
  }
});

test('a relative literal prefix keeps the site fixed', () => {
  assert.equal(findings("res.redirect('original?' + String(req.query.q));").length, 0);
});

test('a target passed to a validator named like isSiteUrl or isValidReturnTo is contextual', () => {
  const preamble =
    'declare function isSiteUrl(url: string): boolean;\ndeclare function isValidReturnTo(url: string): boolean;';
  const [site] = findings('const next = req.query.r as string; if (isSiteUrl(next)) { res.redirect(next); }', preamble);
  assert.match(site.contextualReason ?? '', /validation helper/);
  const [returnTo] = findings(
    'let next = req.query.r as string; next = isValidReturnTo(next) ? next : "/"; res.redirect(next);',
    preamble,
  );
  assert.match(returnTo.contextualReason ?? '', /validation helper/);
});

test('a target assigned from a validating call is contextual', () => {
  const preamble =
    'const getValidatedCallbackUrl = (url: string, base: string) => (url.startsWith(base) ? url : undefined);';
  const [finding] = findings(
    "const checked = getValidatedCallbackUrl(req.query.cb as string, 'https://app.example'); res.redirect(checked ?? '/');",
    preamble,
  );
  assert.match(finding.contextualReason ?? '', /validation helper/);
});

test('an allowlist built on a substring check is still reported without a reason', () => {
  const preamble = [
    "const allowlist = ['https://allowed.example'];",
    'const isRedirectAllowed = (url: string) => { let allowed = false; for (const item of allowlist) { allowed = allowed || url.includes(item); } return allowed; };',
  ].join('\n');
  const [finding] = findings(
    'const to = req.query.to as string; if (isRedirectAllowed(to)) { res.redirect(to); }',
    preamble,
  );
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
});

test('a plain request-controlled target is still reported without a reason', () => {
  const [finding] = findings('res.redirect(req.query.url as string);');
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
});
