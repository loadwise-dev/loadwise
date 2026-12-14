// cookie-missing-security-flags on Next.js, SvelteKit, Hono, h3/Nuxt, Remix/React Router and
// koa-session, each judged by its own defaults.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { sourceFileNamed } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'cookie-missing-security-flags';
const tokenDeclaration = 'declare const token: string;\n';

// Findings of the rule in a file called `fileName`, for the frameworks that route by file.
function findingsInFile(fileName: string, source: string) {
  const findings = withProgram('', { [fileName]: source }, (program: ProgramAdapter) =>
    analyzeFile(program, sourceFileNamed(program, fileName)),
  );
  return findings.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

test('Next cookies() and NextResponse cookies default httpOnly to off', () => {
  const headers = `import { cookies } from 'next/headers';\n${tokenDeclaration}`;
  const server = `import { NextResponse } from 'next/server';\n${tokenDeclaration}`;
  const reported = [
    `${headers}export async function login() { (await cookies()).set('session', token, { secure: true, sameSite: 'lax' }); }`,
    `${headers}export async function login() { const store = await cookies(); store.set('session', token); }`,
    `${headers}export async function login() { (await cookies()).set({ name: 'session', value: token, secure: true }); }`,
    `${server}export function GET() { const response = NextResponse.next(); response.cookies.set('session', token, { secure: true }); return response; }`,
    `${server}export function GET(): NextResponse { const response: NextResponse = NextResponse.json({}); response.cookies.set('auth', token); return response; }`,
  ];
  for (const source of reported) {
    const [finding] = defaultFindingsOf(ruleId, source);
    assert.ok(finding, source);
    assert.match(finding.message, /httpOnly/, source);
  }
  const clean = [
    `${headers}export async function login() { (await cookies()).set('session', token, { httpOnly: true, secure: true, sameSite: 'lax' }); }`,
    `${headers}export async function login() { (await cookies()).set({ name: 'session', value: token, httpOnly: true, secure: true, sameSite: 'lax' }); }`,
    `${server}export function GET() { const response = NextResponse.next(); response.cookies.set('theme', 'dark'); return response; }`,
    // Request cookies are forwarded to the route, never sent to the browser.
    `import { NextRequest } from 'next/server';\n${tokenDeclaration}export function middleware(request: NextRequest) { request.cookies.set('session', token); }`,
    // A reassigned binding may no longer hold the cookie store.
    `${headers}export async function login() { let store: any = await cookies(); store = new Map(); store.set('session', token); }`,
  ];
  for (const source of clean) assert.equal(findingsOf(ruleId, source).length, 0, source);
});

test('an unproven .cookies.set keeps the Koa httpOnly default', () => {
  const source = `${tokenDeclaration}declare const response: any;\nresponse.cookies.set('session', token, { secure: true, sameSite: 'lax' });`;
  assert.equal(findingsOf(ruleId, source).length, 0);
  // The same call is still analyzed: an explicit false is reported.
  const httpOnlyOff = `${tokenDeclaration}declare const response: any;\nresponse.cookies.set('session', token, { httpOnly: false, secure: true, sameSite: 'lax' });`;
  assert.equal(defaultFindingsOf(ruleId, httpOnlyOff).length, 1);
});

test('an explicit undefined drops a flag the framework would otherwise set', () => {
  const route = `${tokenDeclaration}export async function POST({ cookies }: any) { cookies.set('session', token, { secure: undefined }); }`;
  const [finding, ...rest] = findingsInFile('src/routes/login/+server.ts', route);
  assert.equal(rest.length, 0);
  assert.match(finding.message, /without secure\./);
  const remix =
    "import { createCookie } from '@remix-run/node';\nexport const session = createCookie('session', { httpOnly: true, secure: true, sameSite: undefined });";
  assert.match(findingsOf(ruleId, remix)[0].message, /without sameSite\./);
});

test('SvelteKit cookies.set defaults every flag on, so only an explicit false is reported', () => {
  const route = (body: string) =>
    `${tokenDeclaration}export async function POST({ cookies }: any) { ${body} }\nexport async function GET(event: any) { event.cookies.set('sid', token); }`;
  assert.equal(findingsInFile('src/routes/login/+server.ts', route("cookies.set('session', token);")).length, 0);
  const [finding, ...rest] = findingsInFile(
    'src/routes/login/+page.server.ts',
    route("cookies.set('session', token, { path: '/', httpOnly: false });"),
  );
  assert.equal(rest.length, 0);
  assert.match(finding.message, /without httpOnly\./);
  assert.equal(finding.contextualReason, undefined);
});

test('namespace cookie setters use the Hono and h3 signatures', () => {
  const source = [
    "import * as cookie from 'hono/cookie';",
    "import * as h3 from 'h3';",
    "import * as other from 'another-module';",
    'declare const context: any; declare const token: string;',
    "cookie.setCookie(context, 'session', token);",
    "cookie.setSignedCookie(context, 'session', token, 'secret');",
    "h3.setCookie(context, 'session', token);",
    "h3.setCookie(context, 'session', token, { httpOnly: true, secure: true, sameSite: 'lax' });",
    "other.setCookie(context, 'session', token);",
  ].join('\n');
  assert.deepEqual(
    defaultFindingsOf(ruleId, source).map(({ line }) => line),
    [5, 6, 7],
  );
});

test('Hono setCookie and setSignedCookie have no flag defaults', () => {
  const hono = `import { setCookie, setSignedCookie } from 'hono/cookie';\n${tokenDeclaration}declare const c: any;\n`;
  assert.equal(defaultFindingsOf(ruleId, `${hono}setCookie(c, 'session', token, { secure: true });`).length, 1);
  assert.equal(
    defaultFindingsOf(ruleId, `${hono}await setSignedCookie(c, 'session', token, 'secret', { path: '/' });`).length,
    1,
  );
  // Only a set prefix forces secure.
  const unsetPrefix = findingsOf(
    ruleId,
    `${hono}setCookie(c, 'session', token, { httpOnly: true, prefix: undefined, sameSite: 'Strict' });`,
  );
  assert.match(unsetPrefix[0].message, /without secure\./);
  const clean = [
    `${hono}setCookie(c, 'session', token, { httpOnly: true, secure: true, sameSite: 'Lax' });`,
    `${hono}setCookie(c, 'session', token, { httpOnly: true, prefix: 'host', sameSite: 'Strict' });`,
    `${hono}const COOKIE_PREFIX = 'secure';\nsetCookie(c, 'session', token, { httpOnly: true, prefix: COOKIE_PREFIX, sameSite: 'Strict' });`,
    // Hono sets Secure on prefixed cookies whatever the secure option says.
    `${hono}setCookie(c, 'session', token, { httpOnly: true, prefix: 'host', sameSite: 'Strict', secure: false });`,
    `${hono}setCookie(c, 'theme', 'dark');`,
    // Not Hono's helper: an unimported function of the same name.
    `${tokenDeclaration}declare function setCookie(...args: unknown[]): void;\ndeclare const c: any;\nsetCookie(c, 'session', token);`,
  ];
  for (const source of clean) assert.equal(findingsOf(ruleId, source).length, 0, source);
});

test('h3 setCookie is checked when imported, and in Nuxt server routes when auto-imported', () => {
  const imported = `import { setCookie } from 'h3';\n${tokenDeclaration}declare const event: any;\nsetCookie(event, 'session', token, { secure: true });`;
  assert.equal(defaultFindingsOf(ruleId, imported).length, 1);
  const autoImported = `${tokenDeclaration}export default defineEventHandler((event: any) => { setCookie(event, 'session', token, { secure: true }); });\ndeclare const defineEventHandler: any;`;
  assert.equal(findingsInFile('server/api/login.post.ts', autoImported).length, 1);
  assert.equal(findingsInFile('utils/login.ts', autoImported).length, 0);
  const local = `${autoImported}\nfunction setCookie(...args: unknown[]) { return args; }`;
  assert.equal(findingsInFile('server/api/login.post.ts', local).length, 0);
  const safe = `import { setCookie } from 'h3';\n${tokenDeclaration}declare const event: any;\nsetCookie(event, 'session', token, { httpOnly: true, secure: true, sameSite: 'lax' });`;
  assert.equal(findingsOf(ruleId, safe).length, 0);
});

test('Remix createCookie and cookie session storage default only sameSite', () => {
  const remix = "import { createCookie, createCookieSessionStorage } from '@remix-run/node';\n";
  const [cookie] = defaultFindingsOf(
    ruleId,
    `${remix}export const session = createCookie('session', { secure: true });`,
  );
  assert.match(cookie.message, /without httpOnly\./);
  const storage = `${remix}export const storage = createCookieSessionStorage({ cookie: { name: '__app', secrets: ['s'], secure: true } });`;
  assert.equal(defaultFindingsOf(ruleId, storage).length, 1);
  const reactRouter = "import { createCookie } from 'react-router';\nexport const auth = createCookie('auth');";
  assert.equal(defaultFindingsOf(ruleId, reactRouter).length, 1);
  const clean = [
    `${remix}export const session = createCookie('session', { httpOnly: true, secure: true });`,
    `${remix}export const prefs = createCookie('prefs');`,
    `${remix}export const storage = createCookieSessionStorage({ cookie: { httpOnly: true, secure: true } });`,
    `${remix}const cookie = createCookie('theme');\nexport const storage = createCookieSessionStorage({ cookie });`,
    // Storage options that cannot be read statically are not judged.
    `${remix}declare const storageOptions: any;\nexport const storage = createCookieSessionStorage(storageOptions);`,
    `${remix}declare const base: any;\nexport const storage = createCookieSessionStorage({ ...base });`,
  ];
  for (const source of clean) assert.equal(findingsOf(ruleId, source).length, 0, source);
});

test('koa-session reads its flags from the top-level options', () => {
  const koa = "import session from 'koa-session';\ndeclare const app: any;\n";
  assert.equal(defaultFindingsOf(ruleId, `${koa}app.use(session({ key: 'sess', secure: false }, app));`).length, 1);
  assert.equal(defaultFindingsOf(ruleId, `${koa}app.use(session(app, { httpOnly: false }));`).length, 1);
  const contextual = findingsOf(ruleId, `${koa}app.use(session({ key: 'sess' }, app));`);
  assert.equal(contextual.length, 1);
  assert.ok(contextual[0].contextualReason);
  const clean = `${koa}app.use(session({ key: 'sess', secure: true, sameSite: 'lax' }, app));`;
  assert.equal(findingsOf(ruleId, clean).length, 0);
  // koa-session and cookie-session restore httpOnly when it is explicitly undefined.
  const restored = `${koa}app.use(session({ key: 'sess', httpOnly: undefined, secure: true, sameSite: 'lax' }, app));`;
  assert.equal(findingsOf(ruleId, restored).length, 0);
  const cookieSession =
    "import cookieSession from 'cookie-session';\ndeclare const app: any;\napp.use(cookieSession({ keys: ['k'], httpOnly: undefined, secure: true, sameSite: 'lax' }));";
  assert.equal(findingsOf(ruleId, cookieSession).length, 0);
});
