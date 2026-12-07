import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const allowlist = String.raw`/^(api\.example\.com|cdn\.example\.com)$/`;
const parseHost =
  'let host = ""; try { host = new URL(String(target)).hostname; } catch { res.status(403).end(); return; }';
const rejectHost = `if (!${allowlist}.test(host)) { res.status(403).end(); return; }`;

function route(body: string, preamble = '') {
  return [
    "import express from 'express';",
    "import axios from 'axios';",
    preamble,
    'const app = express();',
    `app.get('/go', async (req, res) => { const target = String(req.query.next); ${body} });`,
  ].join('\n');
}

function assertCount(ruleId: string, body: string, expected: number, preamble = '') {
  const { typed, untyped } = lintBothWays(route(body, preamble), stubs.express);
  const count = (list: LocatedFinding[]) => list.filter((finding) => finding.ruleId === ruleId).length;
  assert.equal(count(typed), expected, `typed: ${body}`);
  assert.equal(count(untyped), expected, `untyped: ${body}`);
}

const redirectSink = 'const destination = target; res.redirect(String(destination));';
const requestSink = 'const destination = target; await axios.get(destination);';
const optionsSink =
  'const options = { method: "get", url: String(target), maxRedirects: 0 }; await axios.request(options);';

test('a parsed host checked against a fixed allowlist with an early exit quiets redirects and requests', () => {
  for (const sink of [redirectSink, requestSink, optionsSink]) {
    const ruleId = sink === redirectSink ? 'open-redirect' : 'ssrf-request-url';
    assertCount(ruleId, `${parseHost} ${rejectHost} ${sink}`, 0);
    assertCount(
      ruleId,
      `const host = new URL(target).hostname; if (!ALLOWED.has(host)) return; ${sink}`,
      0,
      "const ALLOWED = new Set(['api.example.com']);",
    );
    assertCount(ruleId, `if (new URL(target).host !== 'api.example.com') throw new Error('host'); ${sink}`, 0);
  }
});

test('const aliases that refer to each other are analyzed without looping', () => {
  const cycle = `const first: string = second; const second: string = first; const host = new URL(first).hostname; if (!${allowlist}.test(host)) return; ${redirectSink}`;
  assertCount('open-redirect', cycle, 1);
});

test('a parsed-host allowlist that can let another host through stays reported', () => {
  for (const sink of [redirectSink, requestSink]) {
    const ruleId = sink === redirectSink ? 'open-redirect' : 'ssrf-request-url';
    // No early exit.
    assertCount(ruleId, `${parseHost} if (!${allowlist}.test(host)) console.warn(host); ${sink}`, 1);
    // Unanchored and open patterns match hosts outside the list.
    assertCount(ruleId, String.raw`${parseHost} if (!/api\.example\.com/.test(host)) return; ${sink}`, 1);
    assertCount(ruleId, String.raw`${parseHost} if (!/^[a-z.]+$/.test(host)) return; ${sink}`, 1);
    assertCount(ruleId, String.raw`${parseHost} if (!/^api\.example\.com$/m.test(host)) return; ${sink}`, 1);
    // The host of another value.
    assertCount(
      ruleId,
      `const other = String(req.query.other); const host = new URL(other).hostname; if (!${allowlist}.test(host)) return; ${sink}`,
      1,
    );
    // The guarded value is replaced after the check.
    assertCount(
      ruleId,
      `let value = target; const host = new URL(value).hostname; if (!${allowlist}.test(host)) return; value = String(req.query.other); const destination = value; res.redirect(destination); await axios.get(destination);`,
      1,
    );
    // The empty starting host passes the list when no parse ran.
    assertCount(
      ruleId,
      `let host = ""; if (target.length > 8) host = new URL(target).hostname; if (!["", "api.example.com"].includes(host)) return; ${sink}`,
      1,
    );
    // A non-parse write can set the host.
    assertCount(
      ruleId,
      `let host = new URL(target).hostname; if (req.query.trusted) host = "api.example.com"; if (!${allowlist}.test(host)) return; ${sink}`,
      1,
    );
  }
});

test('a parsed-host Set allowlist counts only while no code can add an entry to it', () => {
  const guard = 'const host = new URL(target).hostname; if (!ALLOWED.has(host)) return;';
  const allowed = "const ALLOWED = new Set(['api.example.com']);";
  for (const sink of [redirectSink, requestSink]) {
    const ruleId = sink === redirectSink ? 'open-redirect' : 'ssrf-request-url';
    assertCount(ruleId, `${guard} ${sink}`, 0, `${allowed} console.log(ALLOWED.size, [...ALLOWED]);`);
    assertCount(ruleId, `${guard} ${sink}`, 1, `${allowed} ALLOWED.add(String(process.env.EXTRA));`);
  }
});

test('an exported Set allowlist imported from another file counts until its own file modifies it', () => {
  const guard = 'const host = new URL(target).hostname; if (!ALLOWED.has(host)) return;';
  const declaration = "export const ALLOWED = new Set(['api.example.com']);";
  const preamble = "import { ALLOWED } from './hosts.js';";
  for (const sink of [redirectSink, requestSink]) {
    const ruleId = sink === redirectSink ? 'open-redirect' : 'ssrf-request-url';
    const count = (hosts: string) =>
      lintBothWays(route(`${guard} ${sink}`, preamble), { ...stubs.express, 'hosts.ts': hosts }).typed.filter(
        (finding) => finding.ruleId === ruleId,
      ).length;
    assert.equal(count(declaration), 0, ruleId);
    assert.equal(count(`${declaration} ALLOWED.add(String(process.env.EXTRA));`), 1, ruleId);
  }
});
