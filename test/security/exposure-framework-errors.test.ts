import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { lint } from './helpers.js';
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

test('Hono recognizes directly registered local error handlers', (context) => {
  const source = `import { Hono } from 'hono';
const app = new Hono();
function handleError(error: Error, response: any) {
  return response.json({ message: error.message }, 500);
}
app.onError(handleError);
const reportError = (error: Error, response: any) => response.json({ message: error.message }, 500);
const messageApp = new Hono();
messageApp.onError(reportError);
const unrelated = { onError(callback: (...args: any[]) => unknown) { return callback; } };
function unused(error: Error, response: any) {
  return response.json({ message: error.message }, 500);
}
unrelated.onError(unused);`;
  const { findings } = scanWithFixes(
    context,
    { 'package.json': '{"dependencies":{"hono":"^4.0.0","pg":"^8.0.0"}}', 'main.ts': source },
    { analyzers: withSecurity },
  );
  const database = findings.filter((finding) => finding.ruleId === databaseRule);
  assert.deepEqual(
    database.map((finding) => finding.line),
    [4, 7],
  );
  assert.ok(database.every((finding) => finding.contextualReason));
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

test('a later readable computed key replaces the GraphQL option it names', () => {
  const overridden = (declaration: string, options: string) => `import { ApolloServer } from '@apollo/server';
declare const typeDefs: string;
${declaration}
export const server = new ApolloServer({ typeDefs, formatError: (formatted: any, error: any) => ({ stack: error.stack }), ${options} });`;
  // The later property replaces the leaking formatter when its key can be read.
  assert.equal(defaultFindingsOf(stackRule, overridden("const key = 'formatError';", '[key]: () => ({})')).length, 0);
  // A readable key that names a different option leaves the formatter in place.
  assert.equal(defaultFindingsOf(stackRule, overridden("const key = 'statusMessage';", '[key]: 500')).length, 1);
  // An unreadable key cannot be proven to replace the visible formatter.
  assert.equal(defaultFindingsOf(stackRule, overridden('declare const key: string;', '[key]: () => ({})')).length, 1);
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

test('h3 createError data gets the database check unless its status is a literal 4xx', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const reported = [
    'throw createError({ data: { error: err.message } });',
    'throw createError({ statusCode: 500, data: { error: err.message } });',
    'const data = { error: err.message }; throw createError({ statusCode: 503, data });',
    'const options = { statusCode: 500, data: { error: err.message } }; throw createError(options);',
    "const base = { statusCode: 500, data: { error: err.message } }; throw createError({ ...base, statusMessage: 'Failed' });",
    // A computed status may be a 5xx at runtime, so only a literal 4xx proves the error is mapped.
    'declare const status: number; throw createError({ statusCode: status, data: { error: err.message } });',
  ];
  for (const body of reported)
    assert.equal(defaultFindingsOf(databaseRule, h3(inCatch('prisma.user.create({})', body))).length, 1, body);
  const clean = [
    'throw createError({ statusCode: 422, data: { error: err.message } });',
    'throw createError({ status: 409, data: { error: err.message } });',
    'throw createError({ ...{ statusCode: 400 }, data: { error: err.message } });',
  ];
  for (const body of clean)
    assert.equal(findingsOf(databaseRule, h3(inCatch('prisma.user.create({})', body))).length, 0, body);
  const shorthandStack = 'const data = { stack: err.stack }; throw createError({ statusCode: 500, data });';
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', shorthandStack))).length, 1);
});

test('h3 createError ignores data overwritten by a later property', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const clean =
    "const base = { data: { stack: err.stack } }; throw createError({ ...base, data: { message: 'Failed' } });";
  assert.equal(findingsOf(stackRule, h3(inCatch('load()', clean))).length, 0);
});

test('local payloads returned from h3 handlers and server actions are read', () => {
  const h3 = (body: string) => `import { defineEventHandler } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const action = (body: string) => `'use server';
${declarations}export async function save() { ${body} }`;
  const returned = 'const body = { stack: err.stack }; return body;';
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', returned))).length, 1);
  assert.equal(defaultFindingsOf(stackRule, action(inCatch('load()', returned))).length, 1);
  const database = 'const body = { error: err.message }; return body;';
  assert.equal(defaultFindingsOf(databaseRule, action(inCatch('prisma.user.create({})', database))).length, 1);
  const generic = "const body = { error: 'Could not save' }; return body;";
  assert.equal(findingsOf(stackRule, action(inCatch('load()', generic))).length, 0);
  assert.equal(findingsOf(stackRule, h3(inCatch('load()', 'const failure = err; return failure;'))).length, 0);
});

test('a definite local payload overwrite leaves its untouched error fields visible', () => {
  const action = (body: string) => `'use server';
${declarations}export async function save() { ${body} }`;
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const clean = "const payload = { stack: err.stack }; payload.stack = 'Hidden';";
  assert.equal(findingsOf(stackRule, action(inCatch('load()', clean + 'return payload;'))).length, 0);
  assert.equal(
    findingsOf(stackRule, h3(inCatch('load()', clean + 'throw createError({ statusCode: 500, data: payload });')))
      .length,
    0,
  );

  const sibling =
    "const payload = { stack: err.stack, detail: err.stack }; payload['stack'] = 'Hidden'; return payload;";
  assert.equal(defaultFindingsOf(stackRule, action(inCatch('load()', sibling))).length, 1);
  const database =
    "const payload = { message: err.message, detail: err.message }; payload.message = 'Failed'; return payload;";
  assert.equal(defaultFindingsOf(databaseRule, action(inCatch('prisma.user.create({})', database))).length, 1);
  const conditional =
    "const payload = { stack: err.stack }; if (Math.random() > 0.5) payload.stack = 'Hidden'; return payload;";
  assert.equal(defaultFindingsOf(stackRule, action(inCatch('load()', conditional))).length, 1);
  const later = "const payload = { stack: err.stack }; return payload; payload.stack = 'Hidden';";
  assert.equal(defaultFindingsOf(stackRule, action(inCatch('load()', later))).length, 1);
});

test('namespace imports of SvelteKit and h3 helpers are checked', () => {
  const kit = `import * as kit from '@sveltejs/kit';
${declarations}export async function GET() { ${inCatch('load()', 'return kit.json({ stack: err.stack });')} }`;
  assert.equal(defaultFindingsOf(stackRule, kit).length, 1);
  const h3 = `import * as h3 from 'h3';
${declarations}export default h3.defineEventHandler(async () => { ${inCatch('load()', 'throw h3.createError({ statusCode: 500, data: { stack: err.stack } });')} });`;
  assert.equal(defaultFindingsOf(stackRule, h3).length, 1);
  const other = `import * as utils from './utils.js';
${declarations}export async function GET() { ${inCatch('load()', 'return utils.json({ stack: err.stack });')} }`;
  assert.equal(
    findingsOf(stackRule, other, { 'utils.ts': 'export declare function json(body: unknown): Response;' }).length,
    0,
  );
});

test('a Hono onError message is a contextual database error when the project uses a database', (context) => {
  const onError = `import { Hono } from 'hono';
const app = new Hono();
app.onError((err: Error, c) => c.json({ message: err.message }, 500));
const other = { onError(handler: (err: Error, c: any) => unknown) { return handler; } };
other.onError((err: Error, c: any) => c.json({ message: err.message }, 500));`;
  const scan = (dependencies: string) =>
    scanWithFixes(
      context,
      { 'package.json': `{"dependencies":${dependencies}}`, 'main.ts': onError },
      { analyzers: withSecurity },
    ).findings.filter((finding) => finding.ruleId === databaseRule);
  const reported = scan('{"hono":"^4.0.0","pg":"^8.0.0"}');
  assert.equal(reported.length, 1);
  assert.ok(reported[0].contextualReason);
  assert.equal(scan('{"hono":"^4.0.0"}').length, 0);
});

test('Nuxt auto-imports declared by the generated .nuxt types still count inside server/', (context) => {
  const handler = `export default defineEventHandler(async () => {
  try { await load(); } catch (err: any) { return { stack: err.stack }; }
});
declare function load(): Promise<void>;`;
  const generated = `export {};
declare global {
  const defineEventHandler: (handler: (...args: any[]) => unknown) => unknown;
}`;
  const { findings } = scanWithFixes(
    context,
    {
      'package.json': '{"dependencies":{"nuxt":"^4.0.0"}}',
      '.nuxt/types/imports.d.ts': generated,
      'server/api/users.ts': handler,
    },
    {
      analyzers: withSecurity,
      tsconfig: {
        compilerOptions: { strict: true },
        include: ['server/**/*.ts', '.nuxt/**/*.d.ts'],
      },
    },
  );
  assert.equal(findings.filter((finding) => finding.ruleId === stackRule).length, 1);
});

test('GraphQL formatters passed by name or written as methods are checked', () => {
  const apollo = (prelude: string, options: string) => `import { ApolloServer } from '@apollo/server';
declare const typeDefs: string;
${prelude}
export const server = new ApolloServer({ typeDefs, ${options} });`;
  const leaking = 'function formatError(formatted: any, error: any) { return { ...formatted, stack: error.stack }; }';
  assert.equal(defaultFindingsOf(stackRule, apollo(leaking, 'formatError')).length, 1);
  const constant = 'const format = (formatted: any, error: any) => ({ ...formatted, stack: error.stack });';
  assert.equal(defaultFindingsOf(stackRule, apollo(constant, 'formatError: format')).length, 1);
  const method = 'formatError(formatted: any, error: any) { return { ...formatted, stack: error.stack }; }';
  assert.equal(defaultFindingsOf(stackRule, apollo('', method)).length, 1);
  const safe = 'function formatError(formatted: any) { return { message: formatted.message }; }';
  assert.equal(findingsOf(stackRule, apollo(safe, 'formatError')).length, 0);
  const overriddenMethod = `${method}, ...{ formatError: () => ({ message: 'Hidden' }) }`;
  assert.equal(findingsOf(stackRule, apollo('', overriddenMethod)).length, 0);
  const overriddenShorthand = "formatError, ...{ formatError: () => ({ message: 'Hidden' }) }";
  assert.equal(findingsOf(stackRule, apollo(leaking, overriddenShorthand)).length, 0);
  const elsewhere = 'const options = { formatError(formatted: any, error: any) { return { stack: error.stack }; } };';
  assert.equal(findingsOf(stackRule, apollo(elsewhere, 'resolvers: {}')).length, 0);
  // An unreadable later spread cannot be proven to replace the visible formatter or stack option.
  const opaque = 'declare const opaqueOptions: object;\n';
  const opaqueFormatter = `${method}, ...opaqueOptions`;
  assert.equal(defaultFindingsOf(stackRule, apollo(opaque, opaqueFormatter)).length, 1);
  const opaqueStack = 'includeStacktraceInErrorResponses: true, ...opaqueOptions';
  assert.equal(defaultFindingsOf(stackRule, apollo(opaque, opaqueStack)).length, 1);
});

test('local payload aliases still respect definite overwrites and abort on alias writes', () => {
  const h3 = (body: string) => `import { defineEventHandler } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  assert.equal(
    findingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const payload = { stack: err.stack }; const alias = payload; payload.stack = 'Hidden'; return alias;",
        ),
      ),
    ).length,
    0,
  );
  assert.equal(
    findingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const payload = { stack: err.stack }; payload.stack = 'Hidden'; const result = payload; return result;",
        ),
      ),
    ).length,
    0,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(inCatch('load()', 'const payload = { stack: err.stack }; const alias = payload; return alias;')),
    ).length,
    1,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const payload = { stack: err.stack }; const alias = payload; payload.stack = 'Hidden'; alias.stack = err.stack; return alias;",
        ),
      ),
    ).length,
    1,
  );
});

test('h3 createError uses the final status and data after readable spread options', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const cases = [
    ['const status = { statusCode: 503 }; throw createError({ ...status, data: { error: err.message } });', 1],
    [
      'const status = { get statusCode() { return 503; } }; throw createError({ ...status, data: { error: err.message } });',
      1,
    ],
    [
      'const data = { error: err.message }; const body = { get data() { return data; } }; throw createError({ ...body });',
      1,
    ],
    ['const body = { data: { error: err.message } }; throw createError({ ...body, statusCode: 409 });', 0],
    ['const body = { data: { error: err.message } }; throw createError({ ...body, statusCode: 503 });', 1],
    ['const statusCode = 503; throw createError({ statusCode, get data() { return { error: err.message }; } });', 1],
    ['const status = 422; throw createError({ status, data: { error: err.message } });', 0],
    ['const body = { data: { error: err.message } }; throw createError({ ...body });', 1],
    [
      'const options = { statusCode: 503, data: { error: err.message } }; options.statusCode = 422; throw createError(options);',
      0,
    ],
    [
      'const body = { data: { error: err.message } }; throw createError({ ...body, statusCode: 409, ...{ statusCode: 503 } });',
      1,
    ],
    [
      'const options = { statusCode: 503, data: { error: err.message } }; const alias = options; const finalOptions = alias; throw createError(finalOptions);',
      1,
    ],
  ] as const;
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(databaseRule, h3(inCatch('prisma.user.create({})', body))).length, count, body);
  const opaque = 'declare const laterOptions: object;';
  const replaced = 'throw createError({ data: { stack: err.stack }, ...laterOptions });';
  const retained = 'throw createError({ ...laterOptions, data: { stack: err.stack } });';
  assert.equal(defaultFindingsOf(stackRule, opaque + h3(inCatch('load()', replaced))).length, 1);
  assert.equal(defaultFindingsOf(stackRule, opaque + h3(inCatch('load()', retained))).length, 1);
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(inCatch('load()', 'throw createError({ get statusMessage() { return err.stack; } });')),
    ).length,
    1,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const opts = { data: { stack: err.stack } }; opts.statusMessage = 'bad'; throw createError(opts);",
        ),
      ),
    ).length,
    1,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const opts = { data: { stack: err.stack } }; opts.data = { stack: 'Hidden' }; throw createError(opts);",
        ),
      ),
    ).length,
    0,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const opts = { data: { stack: 'Hidden' } }; opts.data = { stack: err.stack }; throw createError(opts);",
        ),
      ),
    ).length,
    1,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const payload = { stack: err.stack }; const opts = { data: { stack: 'Hidden' } }; opts.data = payload; payload.stack = 'Hidden'; throw createError(opts);",
        ),
      ),
    ).length,
    0,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      h3(
        inCatch(
          'load()',
          "const payload = { stack: err.stack }; const opts = { data: { stack: 'Hidden' } }; opts.data = payload; throw createError(opts);",
        ),
      ),
    ).length,
    1,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      'declare function mutate(value: object): void;\n' +
        h3(inCatch('load()', 'const opts = { data: { stack: err.stack } }; mutate(opts); throw createError(opts);')),
    ).length,
    0,
  );
  assert.equal(
    findingsOf(
      stackRule,
      [
        "import * as h3 from 'h3';",
        declarations,
        'export default h3.defineEventHandler(async () => {',
        inCatch(
          'load()',
          "const payload = { stack: err.stack }; payload.stack = 'Hidden'; throw h3.createError({ data: payload });",
        ),
        '});',
      ].join('\n'),
    ).length,
    0,
  );
});

test('conflicting h3 status aliases follow the resolved h3 error class', () => {
  const source = `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => {
  ${inCatch('prisma.user.findMany()', 'throw createError({ statusCode: 503, status: 422, data: { error: err.message } });')}
});`;
  // Without the resolved class the alias precedence is unknown, so the possible 5xx keeps the check.
  assert.equal(defaultFindingsOf(databaseRule, source).length, 1);
  for (const [errorClass, count] of [
    ['H3Error', 1],
    ['HTTPError', 0],
  ] as const) {
    const packages = {
      'node_modules/h3/package.json': '{"name":"h3","types":"index.d.ts"}',
      'node_modules/h3/index.d.ts': `export declare class ${errorClass} extends Error {}
export declare function createError(options: object): ${errorClass};
export declare function defineEventHandler(handler: () => Promise<unknown>): unknown;`,
    };
    // The chosen alias comes from the installed types, which an untyped scan cannot see.
    const findings = lint(source, packages).filter((finding) => finding.ruleId === databaseRule);
    assert.equal(findings.length, count, errorClass);
  }
});

test('h3 createError and returned payloads catch aliased, conditional, repeated-spread, getter, shorthand, and scalar leaks', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const stackCases = [
    [
      "const options = { data: { stack: 'Hidden' } }; const alias = options; alias.data = { stack: err.stack }; throw createError(options);",
      1,
    ],
    [
      'const opts = { data: { stack: err.stack } }; const payload = { stack: err.stack }; opts.data = payload; throw createError(opts);',
      1,
    ],
    [
      "const opts = { data: { stack: err.stack } }; if (Math.random() > 0.5) opts.data = { stack: 'Hidden' }; throw createError(opts);",
      1,
    ],
    ['const statusMessage = err.stack; throw createError({ statusMessage });', 1],
    ['const base = { statusCode: 500 }; throw createError({ ...base, data: { stack: err.stack }, ...base });', 1],
    ['const spread = { get data() { return { stack: err.stack }; } }; throw createError({ ...spread });', 1],
    ['const stack = err.stack; return { stack };', 1],
  ] as const;
  for (const [body, count] of stackCases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);

  const dbCases = [
    ['const detail = err.message; throw createError({ data: { detail } });', 1],
    ['const detail = err.message; return { detail };', 1],
    ['const detail = err.message; return detail;', 1],
  ] as const;
  for (const [body, count] of dbCases)
    assert.equal(defaultFindingsOf(databaseRule, h3(inCatch('prisma.user.findMany()', body))).length, count, body);

  const r6StackCases = [
    ["const detail = err.stack; const payload = { detail }; payload.detail = 'Hidden'; return payload;", 0],
    [
      "const detail = err.stack; const other = err.stack; const payload = { detail, other }; payload.detail = 'Hidden'; return payload;",
      1,
    ],
    ["const opts = { statusMessage: err.stack }; opts.statusMessage = 'Failed'; throw createError(opts);", 0],
    [
      "const opts = { data: 'Generic' }; while (false) { opts.data = { stack: err.stack }; } throw createError(opts);",
      0,
    ],
    [
      "const payload = { stack: err.stack }; if (process.env.NODE_ENV === 'development') return payload; return { ok: true };",
      0,
    ],
    ["const failure = new Error('Failed'); return failure;", 0],
  ] as const;
  for (const [body, count] of r6StackCases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);

  const r6DbCases = [
    [
      "const opts = { statusCode: 503, data: { error: 'Service unavailable' } }; if (Math.random() > 0.5) { opts.statusCode = 422; opts.data = { error: err.message }; } throw createError(opts);",
      0,
    ],
    [
      "const opts = { statusCode: 503, data: { error: 'Service unavailable' } }; if (Math.random() > 0.5) { opts.data = { error: err.message }; } throw createError(opts);",
      1,
    ],
    ['const msg = err.message; return msg;', 1],
  ] as const;
  for (const [body, count] of r6DbCases)
    assert.equal(defaultFindingsOf(databaseRule, h3(inCatch('prisma.user.findMany()', body))).length, count, body);

  const r7StackCases = [
    ["const details = { privateStack: err.stack, publicText: 'Failed' }; return { message: details.publicText };", 0],
    ["const details = { privateStack: err.stack, publicText: 'Failed' }; return { message: details.privateStack };", 1],
    [
      "const details = { privateStack: err.stack, publicText: 'Failed' }; const key = Math.random() > 0.5 ? 'a' : 'b'; return { message: details[key] };",
      0,
    ],
    [
      'const opts = { statusCode: 500 }; if (Math.random() > 0.5) { opts.data = { stack: err.stack }; return { ok: true }; } throw createError(opts);',
      0,
    ],
    [
      "const opts = { statusCode: 500 }; switch (Math.random() > 0.5 ? 'a' : 'b') { case 'a': opts.data = { stack: err.stack }; return { ok: true }; default: break; } throw createError(opts);",
      0,
    ],
    [
      "const opts = { statusCode: 500 }; switch (Math.random() > 0.5 ? 'a' : 'b') { case 'a': opts.data = { stack: err.stack }; break; default: break; } throw createError(opts);",
      1,
    ],
    ["const payload = { stack: err.stack }; payload.stack = 'Hidden'; return (payload);", 0],
    [
      "const detail = err.stack; const payload = { detail }; payload.detail = 'Hidden'; const { marker = (payload.detail = detail) } = payload; return payload;",
      1,
    ],
    ["const details = { message: err.stack }; details.message = 'Hidden'; return { message: details.message };", 0],
    ['const details = { message: err.stack }; return { message: details.message };', 1],
    ["const details = { a: err.stack, b: 'ok' }; return { a: details.a, b: details.b };", 1],
    ["const details = { message: err.stack, ...{ message: 'Hidden' } }; return { message: details.message };", 0],
    [
      'const safe = { code: 500 }; const details = { ...safe, message: err.stack }; return { message: details.message };',
      1,
    ],
    [
      'const safe = { code: 500 }; const details = { message: err.stack, ...safe }; return { message: details.message };',
      1,
    ],
    [
      "const opts = { data: { message: 'Safe' } }; if (false) opts.data = { stack: err.stack }; throw createError(opts);",
      0,
    ],
    [
      "const opts = { data: { message: 'Safe' } }; if (true) opts.data = { stack: err.stack }; throw createError(opts);",
      1,
    ],
    [
      "const opts = { get data() { return { stack: 'Hidden' }; }, set data(_v: unknown) {} }; opts.data = { stack: err.stack }; throw createError(opts);",
      0,
    ],
    ["const opts = { data: { stack: 'Hidden' } }; opts.data = { stack: err.stack }; throw createError(opts);", 1],
    [
      "const payload = { stack: err.stack }; const opts = { data: payload }; payload.stack = 'Hidden'; throw createError(opts);",
      0,
    ],
    ['const payload = { stack: err.stack }; const opts = { data: payload }; throw createError(opts);', 1],
    [
      "const opts = { data: { stack: err.stack } }; if (process.env.NODE_ENV === 'development') throw createError(opts);",
      0,
    ],
    ['const opts = { data: { stack: err.stack } }; throw createError(opts);', 1],
  ] as const;
  for (const [body, count] of r7StackCases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);
  assert.equal(
    findingsOf(
      stackRule,
      'declare const unknownObj: Record<string, unknown>;\n' +
        h3(
          inCatch(
            'load()',
            'const details = { message: err.stack, ...unknownObj }; return { message: details.message };',
          ),
        ),
    ).length,
    0,
  );
});

// A spread copies accessors through their getter into writable data properties, and it can never turn
// an own data property into an accessor, so a later `options.data = ...` replaces the field either way.
test('h3 createError keeps spread-copied data writable', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const opaque = 'declare const unknownObj: Record<string, unknown>;\n';
  const cases = [
    [
      'const opts = { ...{ get data() { return { stack: err.stack }; } } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    [
      'const spread = { get data() { return { stack: err.stack }; } }; const opts = { ...spread }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    [
      'const opts = { ...{ ...{ get data() { return { stack: err.stack }; } } } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    [
      'const opts = { ...{ get data() { return { stack: err.stack }; }, set data(_v: unknown) {} } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    ['const opts = { ...{ set data(_v: unknown) {} } }; throw createError(opts);', 0],
    // The copied value still leaks when nothing replaces it, and a direct accessor still wins.
    ['const opts = { ...{ get data() { return { stack: err.stack }; } } }; throw createError(opts);', 1],
    [
      'const opts = { ...{ get data() { return { stack: "Hidden" }; } }, get data() { return { stack: err.stack }; } }; throw createError(opts);',
      1,
    ],
    [
      'const opts = { ...{ get data() { return { stack: err.stack }; } } }; opts.data = { stack: err.stack }; throw createError(opts);',
      1,
    ],
    // An opaque spread cannot make `data` read-only, but it also cannot be proven to replace it.
    [
      'const opts = { data: { stack: err.stack }, ...unknownObj }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    [
      'const opts = { ...unknownObj, data: { stack: err.stack } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    ['const opts = { data: { stack: err.stack }, ...unknownObj }; throw createError(opts);', 1],
    // Without a definite `data` write, an opaque spread leaves the direct getter in place.
    [
      'const opts = { get data() { return { stack: err.stack }; }, ...unknownObj }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      1,
    ],
  ] as const;
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(stackRule, opaque + h3(inCatch('load()', body))).length, count, body);
});

// A spread copies an accessor's value into a writable data property whatever the source key syntax is,
// so a later `options.data = ...` still replaces the field. A direct computed accessor stays read-only.
test('h3 createError keeps data writable for computed spread accessors', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const cases = [
    [
      'const key = "data"; const opts = { data: { stack: err.stack }, ...{ get [key]() { return { stack: "Hidden" }; } } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    [
      'const key = "data"; const opts = { ...{ get [key]() { return { stack: "Hidden" }; } }, data: { stack: err.stack } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
    // The constant key resolves, so the spread copies its hidden value over the earlier data.
    [
      'const key = "data"; const opts = { data: { stack: err.stack }, ...{ get [key]() { return { stack: "Hidden" }; } } }; throw createError(opts);',
      0,
    ],
    // A direct computed accessor still hides the field, and its getter returns the safe payload.
    [
      'const key = "data"; const opts = { data: { stack: err.stack }, get [key]() { return { message: "Internal error" }; } }; opts.data = { stack: "Hidden" }; throw createError(opts);',
      0,
    ],
  ] as const;
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);
});

// `continue` leaves the enclosing loop, so the case cannot reach the call after the switch; `break`
// falls out of the switch and still reaches it.
test('h3 createError discards continue paths that skip the call', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const cases = [
    [
      'for (const kind of ["a", "b"]) { const opts = { data: { message: "Internal error" } }; switch (kind) { case "a": opts.data = { stack: err.stack }; continue; } throw createError(opts); }',
      0,
    ],
    [
      'for (const kind of ["a", "b"]) { const opts = { data: { message: "Internal error" } }; switch (kind) { case "a": opts.data = { stack: err.stack }; break; } throw createError(opts); }',
      1,
    ],
  ] as const;
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);
});

// Guards that read the same immutable value cannot disagree, so replay must not combine the first
// guard's skipped arm with the second guard's taken arm.
test('h3 createError correlates repeated stable guard outcomes', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const redact = 'declare const redact: boolean;\n';
  const redacted =
    'const opts = { data: { stack: err.stack } }; if (redact) opts.data = { message: "Internal error" };';
  assert.equal(
    defaultFindingsOf(
      stackRule,
      redact + h3(inCatch('load()', `${redacted} if (!redact) return; throw createError(opts);`)),
    ).length,
    0,
  );
  assert.equal(
    defaultFindingsOf(
      stackRule,
      redact + h3(inCatch('load()', `${redacted} if (redact) return; throw createError(opts);`)),
    ).length,
    1,
  );
  // A destructured const binds the same immutable value.
  assert.equal(
    defaultFindingsOf(
      stackRule,
      'declare const options: { redact: boolean };\n' +
        h3(inCatch('load()', `const { redact } = options; ${redacted} if (!redact) return; throw createError(opts);`)),
    ).length,
    0,
  );
  // A mutable binding can change between the guards, so the leak stays reachable and is reported.
  assert.equal(
    defaultFindingsOf(
      stackRule,
      'declare function maybeUnredact(): void;\n' +
        h3(
          inCatch(
            'load()',
            'let redact = true; const opts = { data: { stack: err.stack } }; if (redact) opts.data = { message: "Internal error" }; maybeUnredact(); if (!redact) return; throw createError(opts);',
          ),
        ),
    ).length,
    1,
  );
});

// A write on a loop, logical or initializer path reaches the call, so replay keeps the state before the
// write and the state it produces. A loop that never runs and a truthy `||=` keep the safe value.
test('h3 createError replays loop, logical and initializer writes', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const cases = [
    [
      "const opts = { data: { stack: 'Hidden' } }; for (const kind of ['a', 'b']) { opts.data = { stack: err.stack }; } throw createError(opts);",
      1,
    ],
    [
      "const opts = { data: { stack: 'Hidden' } }; while (load) { opts.data = { stack: err.stack }; } throw createError(opts);",
      1,
    ],
    [
      "const opts = { data: { stack: 'Hidden' } }; while (false) { opts.data = { stack: err.stack }; } throw createError(opts);",
      0,
    ],
    [
      "const opts = { data: { stack: 'Hidden' } }; for (const kind of []) { opts.data = { stack: err.stack }; } throw createError(opts);",
      0,
    ],
    ['const opts = { data: undefined as unknown }; opts.data ||= { stack: err.stack }; throw createError(opts);', 1],
    [
      "const opts = { data: { message: 'Internal error' } }; opts.data ||= { stack: err.stack }; throw createError(opts);",
      0,
    ],
    [
      "const opts = { data: { message: 'Internal error' } }; const written = (opts.data = { stack: err.stack }); throw createError(opts);",
      1,
    ],
  ] as const;
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);
});

// Each optional write doubles the replay states, so the state limit covers assignment steps too: a long
// chain of initializer writes must end the replay instead of allocating states without bound.
test('h3 createError bounds replay states for a long option-write chain', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  let chain = "const opts = { data: { stack: 'Hidden' } };";
  for (let index = 0; index < 18; index++) chain += ` const w${index} = (opts.data = { stack: 'Hidden' });`;
  chain += ' throw createError(opts);';
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', chain))).length, 0);
});

// A conditional break leaves the switch before the rest of the clause runs, so the data the clause
// started with still reaches the call.
test('h3 createError keeps states a conditional switch break preserves', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const conditional =
    "declare const kind: string; declare const flag: boolean; const opts = { data: { stack: err.stack } }; switch (kind) { case 'a': if (flag) break; opts.data = { stack: 'Hidden' }; break; default: opts.data = { stack: 'Hidden' }; break; } throw createError(opts);";
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', conditional))).length, 1);
  const definite =
    "declare const kind: string; const opts = { data: { stack: err.stack } }; switch (kind) { case 'a': opts.data = { stack: 'Hidden' }; break; default: opts.data = { stack: 'Hidden' }; break; } throw createError(opts);";
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', definite))).length, 0);
});

// A `const` declared directly in a switch clause is still replayed, like one declared in a block.
test('h3 createError replays options declared in a switch clause', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const cases = [
    [
      "declare const kind: string; switch (kind) { case 'a': const opts = { data: { stack: 'Hidden' } }; opts.data = { stack: err.stack }; throw createError(opts); default: break; }",
      1,
    ],
    [
      "declare const kind: string; switch (kind) { case 'a': const opts = { data: { stack: err.stack } }; opts.data = { stack: 'Hidden' }; throw createError(opts); default: break; }",
      0,
    ],
  ] as const;
  for (const [body, count] of cases)
    assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', body))).length, count, body);
});

// A computed key held in a readable const names the option it resolves to, so the data and status
// checks follow it.
test('h3 createError resolves computed option keys', () => {
  const h3 = (body: string) => `import { defineEventHandler, createError } from 'h3';
${declarations}export default defineEventHandler(async () => { ${body} });`;
  const stack = 'const key = "data"; throw createError({ statusCode: 500, [key]: { stack: err.stack } });';
  assert.equal(defaultFindingsOf(stackRule, h3(inCatch('load()', stack))).length, 1);
  const database = 'const key = "data"; throw createError({ statusCode: 500, [key]: { error: err.message } });';
  assert.equal(defaultFindingsOf(databaseRule, h3(inCatch('prisma.user.findMany()', database))).length, 1);
  const mapped = 'const key = "statusCode"; throw createError({ [key]: 400, data: { error: err.message } });';
  assert.equal(findingsOf(databaseRule, h3(inCatch('prisma.user.findMany()', mapped))).length, 0);
});
