import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';
import { scanWithFixes, requireOnlyChange, requireFix } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const rule = 'http-call-without-timeout';

function findings(source: string, extraFiles = {}) {
  return lint(source, extraFiles).filter((finding: Finding) => finding.ruleId === rule);
}

function fixedText(context: Parameters<typeof scanWithFixes>[0], source: string): string {
  const { findings: scanned } = scanWithFixes(context, { 'a.ts': source });
  const [finding] = scanned.filter((entry) => entry.ruleId === rule);
  return requireOnlyChange(finding).after;
}

test('got without a timeout is reported; with one, or an extended instance, is quiet', () => {
  const header = "import got from 'got';\n";
  assert.equal(findings(`${header}export async function run() { await got('https://a.test'); }`).length, 1);
  assert.equal(
    findings(`${header}export async function run() { await got.post('https://a.test', { json: {} }); }`).length,
    1,
  );
  assert.deepEqual(
    findings(`${header}export async function run() { await got('https://a.test', { timeout: { request: 5000 } }); }`),
    [],
  );
  assert.deepEqual(
    findings(
      `${header}const client = got.extend({ timeout: { request: 5000 } });\nexport async function run() { await client.get('https://a.test'); }`,
    ),
    [],
  );
});

test('a local function named got is quiet', () => {
  assert.deepEqual(findings("function got(url: string) { return url; }\ngot('https://a.test');"), []);
});

test('undici request and fetch without a limit are reported; with one or a global dispatcher, quiet', () => {
  const header = "import { request, fetch } from 'undici';\n";
  assert.equal(
    findings(`${header}export async function run() { await request('https://a.test'); await fetch('https://a.test'); }`)
      .length,
    2,
  );
  assert.deepEqual(
    findings(
      `${header}export async function run() { await request('https://a.test', { headersTimeout: 5000 }); await fetch('https://a.test', { signal: AbortSignal.timeout(5000) }); }`,
    ),
    [],
  );
  assert.deepEqual(
    findings(
      `import { request, setGlobalDispatcher, Agent } from 'undici';\nsetGlobalDispatcher(new Agent({ headersTimeout: 5000 }));\nexport async function run() { await request('https://a.test'); }`,
    ),
    [],
  );
});

test('node-fetch without a signal is reported; with its timeout option, quiet', () => {
  const header = "import fetch from 'node-fetch';\n";
  assert.equal(findings(`${header}export async function run() { await fetch('https://a.test'); }`).length, 1);
  assert.deepEqual(
    findings(`${header}export async function run() { await fetch('https://a.test', { timeout: 5000 }); }`),
    [],
  );
});

test('an awaited superagent chain without .timeout() is reported; with one, or a stored builder, quiet', () => {
  const header = "import request from 'superagent';\n";
  assert.equal(
    findings(`${header}export async function run() { await request.get('https://a.test').set('A', 'b'); }`).length,
    1,
  );
  assert.equal(findings(`${header}export function run() { request.post('https://a.test').end(() => {}); }`).length, 1);
  assert.deepEqual(
    findings(`${header}export async function run() { await request.get('https://a.test').timeout(5000); }`),
    [],
  );
  assert.deepEqual(findings(`${header}export function build() { return request.get('https://a.test'); }`), []);
});

test('http.request without a timeout that aborts is reported; with req.setTimeout destroying it, quiet', () => {
  const header = "import https from 'node:https';\n";
  assert.equal(findings(`${header}export function run() { https.get('https://a.test', () => {}); }`).length, 1);
  assert.equal(
    findings(`${header}export function run() { const req = https.request({ host: 'a.test' }); req.end(); }`).length,
    1,
  );
  // The option and the event only notify; the request keeps waiting unless a callback destroys it.
  assert.equal(
    findings(`${header}export function run() { https.get('https://a.test', { timeout: 5000 }, () => {}); }`).length,
    1,
  );
  assert.equal(
    findings(
      `${header}export function run() { const req = https.request({ host: 'a.test', timeout: 5000 }); req.on('timeout', () => {}); req.end(); }`,
    ).length,
    1,
  );
  assert.equal(
    findings(
      `${header}export function run() { const req = https.request({ host: 'a.test' }); req.setTimeout(5000); req.end(); }`,
    ).length,
    1,
  );
  assert.deepEqual(
    findings(
      `${header}export function run() { const req = https.request({ host: 'a.test', timeout: 5000 }); req.on('timeout', () => req.destroy()); req.end(); }`,
    ),
    [],
  );
  assert.deepEqual(
    findings(
      `${header}export function run() { const req = https.request({ host: 'a.test' }); req.setTimeout(5000, () => req.destroy()); req.end(); }`,
    ),
    [],
  );
  assert.deepEqual(
    findings(
      `${header}export function run(send: (r: unknown) => void) { const req = https.request({ host: 'a.test' }); send(req); }`,
    ),
    [],
  );
});

test('fixes add each library limit in its own form', (context) => {
  assert.match(
    fixedText(context, "import got from 'got';\nexport async function run() { await got('https://a.test'); }"),
    /got\('https:\/\/a\.test', \{ timeout: \{ request: 10_000 \} \}\)/,
  );
  assert.match(
    fixedText(
      context,
      "import { request } from 'undici';\nexport async function run() { await request('https://a.test'); }",
    ),
    /request\('https:\/\/a\.test', \{ signal: AbortSignal\.timeout\(10_000\) \}\)/,
  );
  assert.match(
    fixedText(
      context,
      "import superagent from 'superagent';\nexport async function run() { await superagent.get('https://a.test').set('A', 'b'); }",
    ),
    /superagent\.get\('https:\/\/a\.test'\)\.timeout\(10_000\)\.set\('A', 'b'\)/,
  );
  assert.match(
    fixedText(
      context,
      "import http from 'node:http';\nexport function run() {\n  const req = http.request({ host: 'a.test' });\n  req.on('error', () => {});\n  req.end();\n}",
    ),
    /const req = http\.request\(\{ host: 'a\.test' \}\);\n\s*req\.setTimeout\(10_000, \(\) => req\.destroy\(new Error\('Request timed out'\)\)\);/,
  );
});

test('the http fix needs an error listener, resolves require() and asks for review on long requests', (context) => {
  const { findings: unhandled } = scanWithFixes(context, {
    'a.ts':
      "import http from 'node:http';\nexport function run() {\n  const req = http.request({ host: 'a.test' });\n  req.end();\n}",
  });
  const [unhandledFinding] = unhandled.filter((entry) => entry.ruleId === rule);
  assert.ok(unhandledFinding);
  assert.equal(unhandledFinding.fix, undefined);
  const { findings: required } = scanWithFixes(context, {
    'a.ts':
      "const http = require('node:http');\nexport function run() {\n  const req = http.request('https://a.test/upload');\n  req.on('error', () => {});\n  req.end();\n}",
  });
  const [requiredFinding] = required.filter((entry) => entry.ruleId === rule);
  assert.match(requireOnlyChange(requiredFinding).after, /req\.setTimeout\(10_000, /);
  assert.equal(requireFix(requiredFinding).requiresReview, true);
});

test('a setGlobalDispatcher mention in a comment does not silence undici calls', () => {
  const source =
    "import { request } from 'undici';\n// setGlobalDispatcher(new Agent()) is configured elsewhere\nexport async function run() { await request('https://a.test'); }";
  assert.equal(findings(source).length, 1);
});
