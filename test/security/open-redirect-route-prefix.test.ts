import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'open-redirect';

function findings(source: string, files: Record<string, string>) {
  return lintBothWays(source, files).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

const ownPathRedirect = [
  "const [reqPath, reqSearch] = req.url.split('?', 2);",
  'res.redirect(reqPath + "?" + new URLSearchParams(reqSearch).toString());',
].join('\n');

function nestController(prefix: string, route: string, preamble: string) {
  return [
    "import { Controller, Get, Req } from '@nestjs/common';",
    preamble,
    `@Controller(${prefix})`,
    'export class AssetController {',
    `  @Get('${route}')`,
    `  thumbnail(@Req() req: any, res: any) { ${ownPathRedirect} }`,
    '}',
  ].join('\n');
}

const enumPrefix = "enum RouteKey { Asset = 'assets' }";

test('the request own path behind a controller prefix from a string enum member is same-origin', () => {
  assert.equal(findings(nestController('RouteKey.Asset', ':id/thumbnail', enumPrefix), stubs.nest).length, 0);
});

test('the request own path behind a controller prefix from a const is same-origin', () => {
  assert.equal(
    findings(nestController('assetsPrefix', ':id/thumbnail', "const assetsPrefix = 'assets';"), stubs.nest).length,
    0,
  );
});

test('an enum member imported from another file resolves to its string', () => {
  const files = { ...stubs.nest, 'keys.ts': "export enum RouteKey { Asset = 'assets' }" };
  const source = nestController('RouteKey.Asset', ':id/thumbnail', "import { RouteKey } from './keys';");
  assert.equal(findings(source, files).length, 0);
});

test('a route that starts with a parameter keeps the finding', () => {
  assert.equal(findings(nestController("''", ':id/thumbnail', ''), stubs.nest).length, 1);
  assert.equal(
    findings(nestController('RouteKey.Asset', ':id/thumbnail', "enum RouteKey { Asset = ':asset' }"), stubs.nest)
      .length,
    1,
  );
});

test('a controller prefix that cannot be resolved to a string keeps the finding', () => {
  assert.equal(
    findings(nestController('prefix', ':id/thumbnail', 'declare const prefix: string;'), stubs.nest).length,
    1,
  );
});

test('an express route with a literal first segment is same-origin, a parameter-first route is not', () => {
  const route = (path: string) =>
    [
      "import express from 'express';",
      'const app = express();',
      `app.get('${path}', (req, res) => { ${ownPathRedirect} });`,
    ].join('\n');
  assert.equal(findings(route('/files/:name'), stubs.express).length, 0);
  assert.equal(findings(route('/:name'), stubs.express).length, 1);
  assert.equal(findings(route('/*'), stubs.express).length, 1);
});

test('a query value named like the request path is not the own path', () => {
  const source = [
    "import express from 'express';",
    'const app = express();',
    "app.get('/files/:name', (req, res) => { res.redirect(req.query.path as string); });",
  ].join('\n');
  assert.equal(findings(source, stubs.express).length, 1);
});

test('a substring of the request path, or a non-request parameter, is not the own path', () => {
  const express = (body: string) =>
    ["import express from 'express';", 'const app = express();', `app.get('/sso', (req, res) => { ${body} });`].join(
      '\n',
    );
  const [split] = findings(express("res.redirect(req.originalUrl.split('next=')[1]);"), stubs.express);
  assert.ok(split);
  assert.equal(findings(express('res.redirect(req.originalUrl);'), stubs.express).length, 0);
  const nest = [
    "import { Controller, Get, Query, Res } from '@nestjs/common';",
    "@Controller('auth')",
    'export class AuthController {',
    "  @Get('login') go(@Query() query: any, @Res() res: any) { res.redirect(query.path); }",
    '}',
  ].join('\n');
  assert.equal(findings(nest, stubs.nest).length, 1);
});
