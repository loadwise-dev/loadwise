import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const nestWithResponse = {
  ...stubs.nest,
  'node_modules/@nestjs/common/index.d.ts':
    stubs.nest['node_modules/@nestjs/common/index.d.ts'] + '\nexport declare function Res(): ParameterDecorator;',
};

function ruleFindings(ruleId: string, source: string, files: Record<string, string> = stubs.express) {
  return lintBothWays(source, files).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

const expressRoute = (body: string) =>
  ["import express from 'express';", 'const app = express();', `app.get('/go', async (req, res) => { ${body} });`].join(
    '\n',
  );

test('a redirect to a query, route parameter or body value is confirmed', () => {
  for (const target of ['req.query.next', 'req.params.next', 'req.body.next']) {
    const [finding] = ruleFindings('open-redirect', expressRoute(`res.redirect(${target});`));
    assert.ok(finding, target);
    assert.equal(finding.contextualReason, undefined, target);
    assert.equal(finding.confidence, 'confirmed', target);
    assert.match(finding.confidenceReason ?? '', /link or form on another site/);
  }
  const [destructured] = ruleFindings('open-redirect', expressRoute('const { next } = req.query; res.redirect(next);'));
  assert.equal(destructured?.confidence, 'confirmed');
});

test('a redirect to a header or cookie value stays reported but is never confirmed', () => {
  // A link can set `returnTo` in a cookie on one request and redirect with it on the next.
  for (const target of ["req.headers['x-return-to']", 'req.cookies.returnTo']) {
    const [finding] = ruleFindings('open-redirect', expressRoute(`res.redirect(${target});`));
    assert.ok(finding, target);
    assert.equal(finding.contextualReason, undefined, target);
    assert.equal(finding.confidence, undefined, target);
  }
});

test('a redirect whose input kind is unknown keeps its finding but is not confirmed', () => {
  const [finding] = ruleFindings('open-redirect', expressRoute("res.redirect(req.get('x-return-to') as string);"));
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.equal(finding.confidence, undefined);
});

test('a NestJS header parameter is a header, a query parameter is third-party input', () => {
  const controller = (decorator: string) =>
    [
      "import { Controller, Get, Query, Headers, Res } from '@nestjs/common';",
      "@Controller('auth')",
      'export class AuthController {',
      "  @Get('back')",
      `  back(${decorator} target: string, @Res() res: any) { return res.redirect(target); }`,
      '}',
    ].join('\n');
  const [fromQuery] = ruleFindings('open-redirect', controller("@Query('next')"), nestWithResponse);
  assert.equal(fromQuery?.confidence, 'confirmed');
  const [fromHeader] = ruleFindings('open-redirect', controller("@Headers('x-next')"), nestWithResponse);
  assert.ok(fromHeader);
  assert.equal(fromHeader.confidence, undefined);
});

test('request forgery from a query value is confirmed; from a header it stays reported but unconfirmed', () => {
  const [fromQuery] = ruleFindings('ssrf-request-url', expressRoute('await fetch(req.query.url as string);'));
  assert.equal(fromQuery?.confidence, 'confirmed');
  assert.equal(fromQuery?.contextualReason, undefined);
  const [fromHeader] = ruleFindings('ssrf-request-url', expressRoute("await fetch(req.headers['x-target']);"));
  assert.ok(fromHeader);
  assert.equal(fromHeader.contextualReason, undefined);
  assert.equal(fromHeader.confidence, undefined);
});

test('request forgery from the raw request target is reported but not confirmed', () => {
  const [finding] = ruleFindings('ssrf-request-url', expressRoute('await fetch(new URL(req.url, "http://sidecar"));'));
  assert.ok(finding);
  assert.equal(finding.confidence, undefined);
  const [fromQueryUrl] = ruleFindings('ssrf-request-url', expressRoute('await fetch(req.query.url as string);'));
  assert.equal(fromQueryUrl?.confidence, 'confirmed');
});

test('a contextual request-forgery finding is never confirmed', () => {
  const [hostHeader] = ruleFindings('ssrf-request-url', expressRoute('await fetch(`https://${req.headers.host}/x`);'));
  assert.ok(hostHeader?.contextualReason);
  assert.equal(hostHeader?.confidence, undefined);
});

test('a Hono validated header or cookie is not third-party input; validated query and JSON are', () => {
  const hono = (target: string) =>
    [
      "import { Hono } from 'hono';",
      'const app = new Hono();',
      `app.get('/go', (c) => c.redirect(c.req.valid('${target}').next));`,
    ].join('\n');
  const files = {
    'node_modules/hono/index.d.ts':
      'export declare class Hono { get(path: string, handler: (c: any) => unknown): Hono }',
  };
  for (const target of ['header', 'cookie']) {
    const [finding] = ruleFindings('open-redirect', hono(target), files);
    assert.ok(finding, target);
    assert.equal(finding.confidence, undefined, target);
  }
  for (const target of ['query', 'json', 'param', 'form']) {
    const [finding] = ruleFindings('open-redirect', hono(target), files);
    assert.equal(finding?.confidence, 'confirmed', target);
  }
});

test('the request path only counts as same-site when split on a query or fragment separator', () => {
  const route = (split: string) =>
    [
      "import express from 'express';",
      'const app = express();',
      `app.get('/files/:name', (req, res) => { const [p] = req.url.split(${split}); res.redirect(p + req.query.next); });`,
    ].join('\n');
  assert.equal(ruleFindings('open-redirect', route("'/'")).length, 1);
  assert.equal(ruleFindings('open-redirect', route("'?'")).length, 0);
});

test('a project type named Request does not supply the request origin', () => {
  const source = [
    "import express from 'express';",
    'interface Request { url: string }',
    'const app = express();',
    "function back(job: Request, res: any) { res.redirect(new URL('/done', job.url)); }",
    "app.get('/x', (req, res) => back({ url: req.query.base as string }, res));",
  ].join('\n');
  assert.equal(ruleFindings('open-redirect', source).length, 1);
});
