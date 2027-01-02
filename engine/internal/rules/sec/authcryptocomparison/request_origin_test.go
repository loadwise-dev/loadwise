package authcryptocomparison_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
)

// The caller holds both values of a double-submit check, and can read the cookie it sends even when that is signed.
// A value from a store, the environment or a verified token is the server's, and so is one of unknown origin.
func TestComparisonOfTwoValuesFromOneRequest(t *testing.T) {
	source := `
declare module 'next/server' { export interface NextRequest { headers: Headers; cookies: { get(name: string): { value: string } | undefined }; json(): Promise<any>; text(): Promise<string>; session: { csrfToken: string } } }
declare module 'next/headers' { export function cookies(): Promise<{ get(name: string): { value: string } | undefined }> }
declare module 'zod' { export const z: any }
declare module 'hono/cookie' { export function getCookie(c: unknown, name: string): string; export function getSignedCookie(c: unknown, key: string, name: string): Promise<string> }
import type { NextRequest } from 'next/server';
import { cookies } from 'next/headers';
import { z } from 'zod';
import { getCookie, getSignedCookie } from 'hono/cookie';
declare const sessions: { get(id: string): Promise<{ csrfToken: string }> };
declare const signedCookie: { parse(header: string | null): { csrfToken: string } };
declare function open(value: string, key: string): string; declare function load(request: NextRequest): Promise<{ csrfToken: string }>;
const schema = z.object({ csrfToken: z.string() });
const filled = z.object({ csrfToken: z.string().default(process.env.CSRF) });
async function readBody(request: NextRequest) {
  if (request.headers.get('content-type') === 'form') return Object.fromEntries(new URLSearchParams(await request.text()));
  return await request.json();
}
async function readMixed(request: NextRequest) {
  if (request.headers.get('x-test')) return { csrfToken: process.env.CSRF };
  return await request.json();
}
export async function POST(request: NextRequest) {
  const cookieToken = (await cookies()).get('csrf')?.value;
  const sent = request.headers.get('x-csrf');
  const { csrfToken } = schema.parse(await readBody(request));
  const mixed = await readMixed(request);
  const checked = filled.parse(await readBody(request));
  const stored = await sessions.get(cookieToken);
  const loaded = await load(request);
  const signed = signedCookie.parse(request.headers.get('cookie'));
  const opened = { csrfToken: open(cookieToken, secret) };
  const claims = verify(cookieToken, secret);
  const fallbackToken = csrfToken ?? process.env.CSRF;
  const honoToken = getCookie(request, 'csrf');
  const honoSignedToken = await getSignedCookie(request, secret, 'csrf');
  if (csrfToken !== cookieToken) return 1;
  if (sent !== cookieToken) return 2;
  if (sent !== honoToken) return 3;
  if (cookieToken !== stored.csrfToken) return 4; // reported
  if (cookieToken !== mixed.csrfToken) return 5; // reported
  if (cookieToken !== checked.csrfToken) return 6; // reported
  if (sent !== loaded.csrfToken) return 7; // reported
  if (sent !== signed.csrfToken) return 8; // reported
  if (sent !== opened.csrfToken) return 9; // reported
  if (sent !== claims.csrfToken) return 10; // reported
  if (sent !== honoSignedToken) return 11;
  if (sent !== request.session.csrfToken) return 12; // reported
  if (sent !== process.env.CSRF_TOKEN) return 13; // reported
  if (cookieToken !== fallbackToken) return 14; // reported
}
`
	expectReportedLines(t, source)
}

// A route that says whether the browser kept its signed cookie, as documenso's CSC session status does.
func TestComparisonWithSignedCookie(t *testing.T) {
	expectReportedLines(t, `
declare module 'zod' { export const z: any }
declare module 'hono' { export class Hono { get(path: string, ...handlers: any[]): Hono } export interface Context { req: { valid(target: string): any; query(name: string): string }; json(body: unknown): Response } }
declare module 'hono/cookie' { export function getSignedCookie(c: unknown, key: string, name: string): Promise<string | undefined | false> }
declare module '@hono/standard-validator' { export function sValidator(target: string, schema: unknown, hook?: unknown): any }
import { Hono, type Context } from 'hono';
import { getSignedCookie } from 'hono/cookie';
import { sValidator } from '@hono/standard-validator';
import { z } from 'zod';
const Query = z.object({ token: z.string().min(1) });
const Filled = z.object({ token: z.string().default(process.env.TOKEN) });
const Payload = z.object({ recipientToken: z.string() });
const readSession = async (c: Context) => {
  const value = await getSignedCookie(c, process.env.KEY!, 'session');
  return value ? value : null;
};
const readOrDefault = async (c: Context) => {
  const value = await getSignedCookie(c, process.env.KEY!, 'session');
  return value ? value : process.env.SESSION_TOKEN;
};
const parsePayload = (raw: string | undefined | false) => {
  if (typeof raw !== 'string') return null;
  try {
    const result = Payload.safeParse(JSON.parse(raw));
    return result.success ? result.data : null;
  } catch {
    return null;
  }
};
const readPayload = async (c: Context) => parsePayload(await getSignedCookie(c, process.env.KEY!, 'error'));
export const app = new Hono()
  .get('/status', sValidator('query', Query), async (c: Context) => {
    const query = c.req.valid('query');
    const sessionToken = await readSession(c);
    if (sessionToken === query.token) return c.json({ active: true });
    const defaultToken = await readOrDefault(c);
    if (defaultToken === query.token) return c.json({ active: true }); // reported
    const payload = await readPayload(c);
    return c.json({ active: payload?.recipientToken === query.token });
  })
  .get('/filled', sValidator('query', Filled), async (c: Context) => {
    const sessionToken = await readSession(c);
    return c.json({ active: sessionToken === c.req.valid('query').token }); // reported
  })
  .get('/hooked', sValidator('query', Query, () => ({ token: process.env.TOKEN })), async (c: Context) => {
    const sessionToken = await readSession(c);
    return c.json({ active: sessionToken === c.req.valid('query').token }); // reported
  });
`)
}

func TestComparisonWithSignedCookieOfExpressAndKoa(t *testing.T) {
	expectReportedLines(t, `
declare module 'express' { export interface Request { signedCookies: Record<string, string>; body: any; session: { csrfToken: string } } export interface Response { json(body: unknown): void } export default function express(): any }
declare module 'koa' { export interface Context { cookies: { get(name: string): string | undefined }; query: Record<string, string>; session: { csrfToken: string }; body: unknown } export default class Koa { use(handler: (ctx: Context) => void): void } }
import express, { type Request, type Response } from 'express';
import Koa, { type Context } from 'koa';
express().post('/transfer', (req: Request, res: Response) => {
  const csrfToken = req.signedCookies.csrf;
  if (csrfToken !== req.body.csrf) res.json({ ok: false });
  if (req.session.csrfToken !== req.body.csrf) res.json({ ok: false }); // reported
});
new Koa().use((ctx: Context) => {
  const csrfToken = ctx.cookies.get('csrf');
  if (csrfToken !== ctx.query.csrf) ctx.body = 'no';
  if (ctx.session.csrfToken !== ctx.query.csrf) ctx.body = 'no'; // reported
});
`)
}

func expectReportedLines(t *testing.T, source string) {
	t.Helper()
	found := check(t, "auth-crypto/comparison#checkSecretComparison", sec.HookBinary, "secret-compared-non-constant-time", source, "{}")
	for index, line := range strings.Split(proofHead+source, "\n") {
		if (found[index+1] != nil) != strings.HasSuffix(line, "// reported") {
			t.Errorf("line %d %q: reported = %t", index+1, line, found[index+1] != nil)
		}
	}
}
