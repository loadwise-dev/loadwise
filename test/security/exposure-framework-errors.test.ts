import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { scanWithFixes, withSecurity } from '../performance/site-fix-helpers.js';

const stackRule = 'error-stack-in-response';
const databaseRule = 'database-error-in-response';
const declarations = 'declare const prisma: any; declare function load(): Promise<void>;\n';

// `body` runs in the catch of a try that awaits `call`.
function inCatch(call: string, body: string) {
  return `try { await ${call}; } catch (err: any) { ${body} }`;
}

const hono = (handlerBody: string) => `import { Hono } from 'hono';
${declarations}const app = new Hono();
app.get('/users', async (c) => { ${handlerBody} });`;

test('Hono context writers and onError report stacks and 5xx database errors', () => {
  assert.equal(defaultFindingsOf(stackRule, hono(inCatch('load()', 'return c.text(err.stack, 500);'))).length, 1);
  const databaseBody = inCatch('prisma.user.findMany()', 'return c.json({ error: err.message }, 500);');
  assert.equal(defaultFindingsOf(databaseRule, hono(databaseBody)).length, 1);
  const onError = `import { Hono } from 'hono';
const app = new Hono();
app.onError((err: Error, c) => c.json({ message: err.message, stack: err.stack }, 500));`;
  assert.equal(defaultFindingsOf(stackRule, onError).length, 1);
});

test('Hono clean cases: 4xx database errors, generic bodies and non-Hono receivers', () => {
  const mapped = inCatch('prisma.user.findMany()', 'return c.json({ error: err.message }, 400);');
  assert.equal(findingsOf(databaseRule, hono(mapped)).length, 0);
  assert.equal(findingsOf(stackRule, hono(inCatch('load()', 'return c.json({ error: "failed" }, 500);'))).length, 0);
  const other = `${declarations}declare const app: any;
app.onError((err: Error, c: any) => c.json({ stack: err.stack }));`;
  assert.equal(findingsOf(stackRule, other).length, 0);
});

test('SvelteKit json and error from @sveltejs/kit', () => {
  const svelte = (body: string) => `import { json, error } from '@sveltejs/kit';
${declarations}export async function GET() { ${body} }`;
  assert.equal(defaultFindingsOf(stackRule, svelte(inCatch('load()', 'return json({ stack: err.stack });'))).length, 1);
  assert.equal(defaultFindingsOf(stackRule, svelte(inCatch('load()', 'error(500, err.stack);'))).length, 1);
  const databaseError = svelte(inCatch('prisma.user.create({})', 'error(500, err.message);'));
  assert.equal(defaultFindingsOf(databaseRule, databaseError).length, 1);
  const notFound = svelte(inCatch('prisma.user.create({})', 'error(404, err.message);'));
  assert.equal(findingsOf(databaseRule, notFound).length, 0);
  const local = `${declarations}declare function json(body: unknown): Response;
export async function GET() { ${inCatch('load()', 'return json({ stack: err.stack });')} }`;
  assert.equal(findingsOf(stackRule, local).length, 0);
});

test('Remix and React Router json and data', () => {
  const remix = (module: string, body: string) => `import { json, data } from '${module}';
${declarations}export async function loader() { ${body} }`;
  const stack = inCatch('load()', 'return data({ stack: err.stack }, { status: 500 });');
  assert.equal(defaultFindingsOf(stackRule, remix('react-router', stack)).length, 1);
  const database = inCatch('prisma.user.findMany()', 'return json({ error: err.message }, 500);');
  assert.equal(defaultFindingsOf(databaseRule, remix('@remix-run/node', database)).length, 1);
  const mapped = inCatch('prisma.user.findMany()', 'return json({ error: err.message }, { status: 422 });');
  assert.equal(findingsOf(databaseRule, remix('@remix-run/node', mapped)).length, 0);
});

test('h3 createError reports stacks and a whole error in data, not messages or causes', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const stack = inCatch('load()', 'throw createError({ statusCode: 500, data: { stack: err.stack } });');
  assert.equal(defaultFindingsOf(stackRule, h3(stack)).length, 1);
  const whole = inCatch('load()', 'throw createError({ statusCode: 500, data: err });');
  const [finding] = findingsOf(stackRule, h3(whole));
  assert.ok(finding?.contextualReason);
  const clean = [
    'throw createError({ statusCode: 500, statusMessage: err.message, cause: err });',
    'throw createError(err);',
  ];
  for (const body of clean) {
    const source = h3(inCatch('prisma.user.create({})', body));
    assert.equal(findingsOf(stackRule, source).length + findingsOf(databaseRule, source).length, 0, body);
  }
});

test('h3 handler results report stacks and database messages; a returned Error is masked by h3', () => {
  const h3 = (body: string) => `import { defineEventHandler } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', 'return { stack: err.stack };'))).length, 1);
  const database = h3(inCatch('prisma.user.create({})', 'return { error: err.message };'));
  assert.equal(defaultFindingsOf(databaseRule, database).length, 1);
  assert.equal(findingsOf(stackRule, h3(inCatch('load()', 'return err;'))).length, 0);
  assert.equal(findingsOf(stackRule, h3(inCatch('load()', 'return { ok: false };'))).length, 0);
});

test('Nuxt auto-imported h3 helpers count only inside server/', (context) => {
  const handler = `export default defineEventHandler(async () => {
  try { await load(); } catch (err: any) { return { stack: err.stack }; }
});
declare function load(): Promise<void>;`;
  const { findings } = scanWithFixes(
    context,
    { 'package.json': '{"dependencies":{"nuxt":"^4.0.0"}}', 'server/api/users.ts': handler, 'utils/users.ts': handler },
    { analyzers: withSecurity },
  );
  const reported = findings.filter((finding) => finding.ruleId === stackRule);
  assert.equal(reported.length, 1);
  assert.match(reported[0].file ?? '', /server[\\/]api[\\/]users\.ts$/);
});

test('server action results report stacks and database messages', () => {
  const action = (body: string) => `'use server';
${declarations}export async function save() { ${body} }`;
  assert.equal(defaultFindingsOf(stackRule, action(inCatch('load()', 'return { error: err.stack };'))).length, 1);
  const database = action(inCatch('prisma.user.create({})', 'return { error: err.message };'));
  assert.equal(defaultFindingsOf(databaseRule, database).length, 1);
  assert.equal(findingsOf(stackRule, action(inCatch('load()', 'return { error: "Could not save" };'))).length, 0);
  const awaited = action(inCatch('load()', 'return await Response.json({ stack: err.stack });'));
  assert.equal(findingsOf(stackRule, awaited).length, 1);
  const notAction = `${declarations}export async function save() { ${inCatch('load()', 'return { error: err.stack };')} }`;
  assert.equal(findingsOf(stackRule, notAction).length, 0);
});

test('GraphQL servers: Apollo stack traces and formatters that return the stack', () => {
  const apollo = (options: string) => `import { ApolloServer } from '@apollo/server';
declare const typeDefs: string; declare const logger: any;
export const server = new ApolloServer({ typeDefs, ${options} });`;
  assert.equal(defaultFindingsOf(stackRule, apollo('includeStacktraceInErrorResponses: true')).length, 1);
  const formatter = 'formatError: (formatted, error: any) => ({ ...formatted, stack: error.stack })';
  assert.equal(defaultFindingsOf(stackRule, apollo(formatter)).length, 1);
  const branch = "formatError: (formatted, error: any) => ({ message: error.extensions ? error.stack : 'Failed' })";
  assert.equal(defaultFindingsOf(stackRule, apollo(branch)).length, 1);
  const mercurius = `import mercurius from 'mercurius';
declare const app: any; declare const schema: string;
app.register(mercurius, { schema, errorFormatter: (execution: any) => ({ statusCode: 500, response: { errors: execution.errors.map((e: any) => ({ message: e.message, stack: e.stack })) } }) });`;
  assert.equal(defaultFindingsOf(stackRule, mercurius).length, 1);
  const clean = [
    'includeStacktraceInErrorResponses: false',
    "includeStacktraceInErrorResponses: process.env.NODE_ENV !== 'production'",
    'formatError: (formatted, error: any) => { logger.error(error.stack); return formatted; }',
    'formatError: (formatted: any) => { delete formatted.stack; return formatted; }',
    "formatError: (formatted, error: any) => ({ message: error.stack ? 'Failed' : 'Unavailable' })",
    "formatError: (formatted, error: any) => { const stack = error.stack; logger.error(stack); return { message: 'Internal server error' }; }",
    "formatError: (formatted) => { const labels = { stack: 'Try again' }; return { message: labels.stack }; }",
  ];
  for (const options of clean) assert.equal(findingsOf(stackRule, apollo(options)).length, 0, options);
});

test('Yoga maskedErrors: false is contextual and needs a database dependency', (context) => {
  const yoga = `import { createYoga } from 'graphql-yoga';
declare const schema: unknown;
export const server = createYoga({ schema, maskedErrors: false });`;
  const scan = (dependencies: string) =>
    scanWithFixes(
      context,
      { 'package.json': `{"dependencies":${dependencies}}`, 'main.ts': yoga },
      { analyzers: withSecurity },
    ).findings.filter((finding) => finding.ruleId === databaseRule);
  const reported = scan('{"graphql-yoga":"^5.0.0","pg":"^8.0.0"}');
  assert.equal(reported.length, 1);
  assert.ok(reported[0].contextualReason);
  assert.equal(scan('{"graphql-yoga":"^5.0.0"}').length, 0);
});
