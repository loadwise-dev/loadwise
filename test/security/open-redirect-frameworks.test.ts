// open-redirect targets of SvelteKit, h3/Nitro, Next's permanentRedirect and AdonisJS's redirect builder.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, sourceFileNamed, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { ts } from '../../lib/performance/engine/compiler.js';
import { frameworkRedirectTarget } from '../../lib/security/request-forgery/open-redirect-frameworks.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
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

function adonisController(parameter: string, body: string) {
  return [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class SessionController {',
    `  async store(${parameter}) { ${body} }`,
    '}',
  ].join('\n');
}

test('the AdonisJS redirect builder reports a request-supplied toPath target', () => {
  const destructured = '{ request, response }: HttpContext';
  for (const [parameter, body] of [
    [destructured, "response.redirect().toPath(request.input('next'));"],
    [destructured, "response.redirect().withQs().status(301).toPath(request.input('next'));"],
    ['ctx: HttpContext', "ctx.response.redirect().toPath(ctx.request.input('next'));"],
  ]) {
    const [finding, ...rest] = findings(adonisController(parameter, body));
    assert.equal(rest.length, 0, body);
    assert.match(finding.message, /comes from `(?:ctx\.)?request\.input\('next'\)`/, body);
  }
});

test('the AdonisJS redirect builder stays quiet for a fixed path or a response that is not the AdonisJS context', () => {
  assert.deepEqual(
    findings(adonisController('{ response }: HttpContext', "response.redirect().toPath('/dashboard');")),
    [],
  );
  const express = [
    "import express from 'express';",
    'const app = express();',
    "app.get('/login', (req, response: any) => { response.redirect().toPath(req.query.next); });",
  ].join('\n');
  assert.deepEqual(findings(express, stubs.express), []);
});

test('a sendRedirect imported from Nuxt #imports is checked in a server route', () => {
  const fileName = 'server/api/login.ts';
  const source = [
    "import { defineEventHandler, getQuery, sendRedirect } from '#imports';",
    'export default defineEventHandler((event) => sendRedirect(event, getQuery(event).next));',
  ].join('\n');
  const routeFindings = withProgram('', { [fileName]: source }, (program: ProgramAdapter) =>
    analyzeFile(program, sourceFileNamed(program, fileName)),
  ).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.equal(routeFindings.length, 1);
});

test('namespace redirect classification respects framework ownership and argument order', () => {
  for (const [module, expression, expected] of [
    ['@sveltejs/kit', "framework.redirect(303, '/settings')", "'/settings'"],
    ['h3', "framework['sendRedirect'](event, '/settings')", "'/settings'"],
    ['unsupported-library', "framework.redirect(303, '/settings')", undefined],
  ] as const) {
    const source = `import * as framework from '${module}'; ${expression};`;
    const target = withProgram(source, {}, (program, file) => {
      const statement = file.statements[1];
      assert.ok(ts.isExpressionStatement(statement) && ts.isCallExpression(statement.expression));
      return frameworkRedirectTarget(statement.expression, program.getTypeChecker())?.getText();
    });
    assert.equal(target, expected, expression);
  }
});
