// open-redirect targets of SvelteKit, h3/Nitro, Next's permanentRedirect and AdonisJS's redirect builder.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'open-redirect';

function findings(source: string, files: Record<string, string> = {}) {
  return lintBothWays(source, files).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

function svelteKit(body: string) {
  return [
    "import { redirect } from '@sveltejs/kit';",
    "import type { RequestEvent } from '@sveltejs/kit';",
    `export async function load({ url }: RequestEvent) { ${body} }`,
  ].join('\n');
}

test('SvelteKit redirect reports a request-supplied location in its second argument', () => {
  const [finding, ...rest] = findings(svelteKit("redirect(303, url.searchParams.get('next') ?? '/');"));
  assert.equal(rest.length, 0);
  assert.match(finding.message, /comes from `url\.searchParams\.get\('next'\)`/);
  assert.equal(finding.contextualReason, undefined);
});

test('SvelteKit redirect to a fixed path, or an unimported redirect, stays quiet', () => {
  assert.deepEqual(findings(svelteKit("redirect(303, '/login?next=' + url.searchParams.get('next'));")), []);
  const local = svelteKit("redirect(303, url.searchParams.get('next') ?? '/');").replace(
    "import { redirect } from '@sveltejs/kit';",
    'declare function redirect(status: number, location: string): never;',
  );
  assert.deepEqual(findings(local), []);
});

test('h3 sendRedirect and the h3 2.x redirect report a request-supplied target', () => {
  for (const call of ['sendRedirect(event, getQuery(event).next)', 'redirect(getQuery(event).next)']) {
    const source = [
      "import { defineEventHandler, getQuery, redirect, sendRedirect } from 'h3';",
      `export default defineEventHandler((event) => ${call});`,
    ].join('\n');
    assert.equal(findings(source).length, 1, call);
  }
});

test('h3 sendRedirect to a fixed path stays quiet', () => {
  const source = [
    "import { defineEventHandler, getQuery, sendRedirect } from 'h3';",
    "export default defineEventHandler((event) => sendRedirect(event, '/items/' + getQuery(event).id));",
  ].join('\n');
  assert.deepEqual(findings(source), []);
});

test('Next permanentRedirect reports a request-supplied target', () => {
  const source = (target: string) =>
    [
      "import { permanentRedirect } from 'next/navigation';",
      "import type { NextRequest } from 'next/server';",
      `export async function GET(request: NextRequest) { permanentRedirect(${target}); }`,
    ].join('\n');
  assert.equal(findings(source("request.nextUrl.searchParams.get('next') ?? '/'")).length, 1);
  assert.deepEqual(findings(source("'/docs'")), []);
});

test('the AdonisJS redirect builder reports a request-supplied toPath target', () => {
  const route = (body: string) =>
    [
      "import express from 'express';",
      'const app = express();',
      `app.get('/login', (req, response: any) => { ${body} });`,
    ].join('\n');
  assert.equal(findings(route('response.redirect().withQs().toPath(req.query.next);'), stubs.express).length, 1);
  assert.deepEqual(findings(route("response.redirect().toPath('/dashboard');"), stubs.express), []);
  assert.deepEqual(findings(route('router.redirect().toPath(req.query.next);'), stubs.express), []);
});
