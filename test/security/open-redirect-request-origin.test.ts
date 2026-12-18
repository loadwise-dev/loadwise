// open-redirect: a path resolved against the handler's own request URL stays on the request origin.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const nextStub = {
  'node_modules/next/server.d.ts': [
    'export declare class NextRequest { url: string; nextUrl: URL }',
    'export declare class NextResponse { static redirect(url: string | URL): NextResponse }',
  ].join('\n'),
};

function findings(body: string, preamble = '') {
  const source = [
    "import { NextRequest, NextResponse } from 'next/server';",
    preamble,
    'export function middleware(req: NextRequest) {',
    '  const fullPath = req.nextUrl.pathname + req.nextUrl.search;',
    `  ${body}`,
    '}',
  ].join('\n');
  return lintBothWays(source, nextStub).typed.filter((finding: LocatedFinding) => finding.ruleId === 'open-redirect');
}

test('a fixed path with the request value in its query, resolved against req.url, is not reported', () => {
  assert.equal(findings('return NextResponse.redirect(new URL("/login", req.url));').length, 0);
  assert.equal(
    findings('return NextResponse.redirect(new URL(`/login?next=${encodeURIComponent(fullPath)}`, req.url));').length,
    0,
  );
  assert.equal(findings('return NextResponse.redirect(new URL("/home", req.nextUrl));').length, 0);
});

test('a request value that can be an absolute URL, or a base other than the request URL, is reported', () => {
  assert.equal(findings('return NextResponse.redirect(new URL(fullPath, req.url));').length, 1);
  assert.equal(
    findings('return NextResponse.redirect(new URL(req.nextUrl.searchParams.get("next")!, req.url));').length,
    1,
  );
  assert.equal(
    findings('return NextResponse.redirect(new URL("/login", req.nextUrl.searchParams.get("origin")!));').length,
    1,
  );
  assert.equal(findings('return NextResponse.redirect(new URL("//evil.example", req.url));').length, 1);
});

test('a value the analysis cannot trace is not taken for a fixed path', () => {
  const unknown = 'declare function readQuery(request: unknown): { next: string };';
  assert.equal(
    findings('const { next } = readQuery(req); return NextResponse.redirect(new URL(next, req.url));', unknown).length,
    1,
  );
});

test('a parameter that is not the request does not supply the request origin', () => {
  const controller = (parameter: string) =>
    [
      "import { Controller, Get, Query, Req, Res } from '@nestjs/common';",
      "@Controller('auth')",
      'export class AuthController {',
      `  @Get('done') go(${parameter} params: any, @Res() res: any) { res.redirect(new URL('/done', params.url)); }`,
      '}',
    ].join('\n');
  const reported = (parameter: string) =>
    lintBothWays(controller(parameter), stubs.nest).typed.filter(
      (finding: LocatedFinding) => finding.ruleId === 'open-redirect',
    );
  assert.equal(reported('@Query()').length, 1);
  assert.equal(reported('@Req()').length, 0);
});
