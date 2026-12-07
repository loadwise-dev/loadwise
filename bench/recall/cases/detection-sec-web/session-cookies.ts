// Login handlers on Next.js, Hono and Remix: each sets a session cookie under its own framework defaults.
import { cookies } from 'next/headers';
import { NextResponse } from 'next/server';
import { setCookie } from 'hono/cookie';
import { createCookie } from '@remix-run/node';

declare function issueToken(): string;
declare const context: unknown;

export async function startSession() {
  const store = await cookies();
  store.set('session', issueToken(), { secure: true, sameSite: 'lax' }); // expect: cookie-missing-security-flags
  store.set('session', issueToken(), { httpOnly: true, secure: true, sameSite: 'lax' }); // clean: cookie-missing-security-flags
}

export function refresh() {
  const response = NextResponse.json({ ok: true });
  response.cookies.set('refresh_token', issueToken(), { path: '/' }); // expect: cookie-missing-security-flags
  response.cookies.set('theme', 'dark'); // clean: cookie-missing-security-flags
  return response;
}

export function honoLogin() {
  setCookie(context, 'auth', issueToken(), { secure: true, sameSite: 'Strict' }); // expect: cookie-missing-security-flags
  setCookie(context, 'auth', issueToken(), { httpOnly: true, prefix: 'secure', sameSite: 'Strict' }); // clean: cookie-missing-security-flags
}

export const sessionCookie = createCookie('session', { secure: true }); // expect: cookie-missing-security-flags
export const authCookie = createCookie('auth', { httpOnly: true, secure: true }); // clean: cookie-missing-security-flags
