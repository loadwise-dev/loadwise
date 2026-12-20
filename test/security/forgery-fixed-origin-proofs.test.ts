// Request-forgery findings whose destination is fixed apart from whole path segments, encoded query
// values, a configured host followed by a path, or a connect-guarded undici dispatcher.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

function findings(ruleId: string, source: string, files: Record<string, string> = stubs.express) {
  return lintBothWays(source, files).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

function route(body: string, preamble = '') {
  return [
    "import express from 'express';",
    preamble,
    'const app = express();',
    `app.post('/hook', async (req, res) => { ${body} });`,
  ].join('\n');
}

const undiciStub = {
  ...stubs.express,
  'node_modules/undici/index.d.ts': 'export class Agent { constructor(options?: any) }',
};
const guardedModule = [
  "import { Agent } from 'undici';",
  'const guarded = new Agent({ connect: (options: any, callback: any) => callback(null, null) });',
  'export function getGuardedDispatcher(): Agent | undefined {',
  "  return process.env.OPEN === 'true' ? undefined : guarded;",
  '}',
  'export { guarded };',
].join('\n');
const dispatcherFiles = { ...undiciStub, 'guard.ts': guardedModule };
const dispatcherImport = "import { getGuardedDispatcher, guarded } from './guard.js';";

test('a request URL fetched through a connect-guarded dispatcher stays visible with a reason', () => {
  for (const dispatcher of ['getGuardedDispatcher()', 'guarded']) {
    const source = route(`await fetch(req.body.url, { dispatcher: ${dispatcher} });`, dispatcherImport);
    for (const ruleId of ['ssrf-request-url', 'ssrf-redirect-bypass']) {
      const [finding, ...rest] = findings(ruleId, source, dispatcherFiles);
      assert.equal(rest.length, 0, `${ruleId} ${dispatcher}`);
      assert.match(finding.contextualReason ?? '', /custom connect function/, `${ruleId} ${dispatcher}`);
    }
  }
});

test('a dispatcher without a connect function, or no dispatcher, keeps the finding plain', () => {
  const plainAgent = "import { Agent } from 'undici'; const plain = new Agent({ keepAliveTimeout: 1 });";
  for (const source of [
    route('await fetch(req.body.url, { dispatcher: plain });', plainAgent),
    route('await fetch(req.body.url, { headers: {} });'),
    route('await fetch(req.body.url);'),
  ]) {
    for (const ruleId of ['ssrf-request-url', 'ssrf-redirect-bypass']) {
      const [finding] = findings(ruleId, source, dispatcherFiles);
      assert.ok(finding, ruleId);
      assert.equal(finding.contextualReason, undefined, ruleId);
    }
  }
});

test('a configured host followed directly by a request path is contextual, a request host is not', () => {
  const preamble = 'const upstream = process.env.UPSTREAM_HOST;';
  for (const ruleId of ['ssrf-request-url', 'ssrf-redirect-bypass']) {
    const [configured] = findings(ruleId, route('await fetch(`https://${upstream}${req.params.path}`);', preamble));
    assert.match(configured.contextualReason ?? '', /host comes from configuration/, ruleId);
    const [requested] = findings(
      ruleId,
      route('await fetch(`https://${req.query.host}${req.params.path}`);', preamble),
    );
    assert.equal(requested.contextualReason, undefined, ruleId);
  }
});

test('whole path segments and encoded query values of a fixed origin are contextual for redirects', () => {
  const origin = 'https://api.example.com/v4/groups/';
  const contextual = [
    `await fetch(\`${origin}\${encodeURIComponent(req.body.group)}/tags\`, { headers: {} });`,
    `await fetch(\`${origin}\${encodeURIComponent(req.body.group)}/links?\${new URLSearchParams({ size: '1', ...(req.body.after && { after: req.body.after }) })}\`);`,
    `await fetch(\`https://api.example.com/v0/pipes?\${new URLSearchParams({ ...(req.body.id ? { id: req.body.id } : {}) })}\`, { next: { revalidate: 60 } });`,
  ];
  for (const body of contextual) {
    const [finding] = findings('ssrf-redirect-bypass', route(body));
    assert.match(finding.contextualReason ?? '', /fixed HTTP destination/, body);
  }
});

test('unencoded path or query values after a fixed host are contextual for redirects', () => {
  const preamble = 'const base = process.env.API_BASE;';
  const contextual = [
    'await fetch(`https://zoom.example/oauth/token?grant_type=code&code=${req.query.code}`);',
    'await fetch(`https://api.example.com/v${req.body.version}/tags`);',
    'await fetch(`https://api.example.com/v4/${req.body.group}`);',
    'await fetch(`https://api.example.com/v4/groups/${req.body.group}/tags`);',
    'await fetch(`${base}/groups/${req.body.group}/links`);',
    "await fetch('https://api.example.com/links?' + req.body.query);",
  ];
  for (const body of contextual) {
    const [finding] = findings('ssrf-redirect-bypass', route(body, preamble));
    assert.match(finding?.contextualReason ?? '', /fixes the request host/, body);
  }
});

test('a request-chosen host, a raw pathname or a query-selected redirect stays plain', () => {
  const plain = [
    'await fetch(req.query.url);',
    "await fetch('https://' + req.query.host + '/x');",
    'await fetch(`https://api.example.com/v4/tags?next=${encodeURIComponent(req.body.next)}`);',
    'await fetch(`https://api.example.com/v4/tags?redirect_uri=${req.body.target}`);',
    'await fetch(`https://api.example.com/v4/tags?${new URLSearchParams({ ...req.body })}`);',
  ];
  for (const body of plain) {
    const [finding] = findings('ssrf-redirect-bypass', route(body));
    assert.ok(finding, body);
    assert.equal(finding.contextualReason, undefined, body);
  }
});
