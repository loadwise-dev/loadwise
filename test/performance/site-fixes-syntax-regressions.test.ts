import assert from 'node:assert/strict';
import test from 'node:test';
import { Script } from 'node:vm';
import ts from 'typescript';
import type { Finding, SiteFixBuilder } from '../../lib/shared/types.js';
import backend from '../../lib/performance/site-fixes/backend-mastery-fixes.js';
import collections from '../../lib/performance/site-fixes/collections.js';
import frontend from '../../lib/performance/site-fixes/frontend-fixes.js';
import guard from '../../lib/performance/site-fixes/guard-queries.js';
import http from '../../lib/performance/site-fixes/http-timeouts.js';
import integrity from '../../lib/performance/site-fixes/integrity.js';
import literals from '../../lib/performance/site-fixes/literal-awaits.js';
import query from '../../lib/performance/site-fixes/query-shapes.js';
import queues from '../../lib/performance/site-fixes/queue-loops.js';
import small from '../../lib/performance/site-fixes/small-rewrites.js';
import streams from '../../lib/performance/site-fixes/streams.js';
import sync from '../../lib/performance/site-fixes/sync-calls.js';

const builders: Record<string, SiteFixBuilder> = {
  ...backend,
  ...collections,
  ...frontend,
  ...guard,
  ...http,
  ...integrity,
  ...literals,
  ...query,
  ...queues,
  ...small,
  ...streams,
  ...sync,
};

function rewrite(ruleId: string, text: string, anchor: string, evidence: Partial<Finding> = {}): string | undefined {
  const sourceFile = ts.createSourceFile('src/handler.ts', text, ts.ScriptTarget.Latest, true);
  const offset = text.indexOf(anchor);
  assert.ok(offset >= 0, anchor);
  const node = ts.getTokenAtPosition(sourceFile, offset);
  const result = builders[ruleId]({
    sourceFile,
    node,
    text,
    finding: { ruleId, message: '', collectionKind: 'array', ...evidence },
    load: () => null,
  });
  if (!result?.edits) return;
  let fixed = text;
  for (const edit of [...result.edits].sort((left, right) => right.start - left.start)) {
    fixed = fixed.slice(0, edit.start) + edit.text + fixed.slice(edit.end);
  }
  return fixed;
}

test('Prisma existence builder skips dynamic options and existing projections', () => {
  const fix = (options: string) =>
    rewrite('prisma-count-for-existence', `(await prisma.user.count(${options})) > 0`, 'count', { idField: 'id' });
  assert.ok(fix('{ where }'));
  for (const options of ['filter', '{ select: { id: true } }', '{ ...options }', "{ ['select']: fields }"]) {
    assert.equal(fix(options), undefined, options);
  }
});

test('Drizzle scope builder declines joins even when a stale finding describes a simple query', () => {
  const fix = (suffix: string) =>
    rewrite('drizzle-scope-unverified', `await db.select().from(invoices)${suffix};`, 'select', {
      message: 'Constrain the effective WHERE using eq(invoices.tenantId, <authorized scope>).',
      verifiedScopeField: 'tenantId',
    });
  assert.ok(fix(''));
  assert.equal(fix('.leftJoin(customers, condition)'), undefined);
  assert.equal(fix('.innerJoin(customers, condition)'), undefined);
});

test('the HTTP builder cannot insert a timeout between an unbraced if and its else', () => {
  const source = `import http from 'node:http';
    if (ready) var req = http.request({ host: 'a.test' });
    else { const req = existing; req.on('error', handle); }`;
  assert.equal(rewrite('http-call-without-timeout', source, 'request'), undefined);
});

test('sorting a copy requires matching source array evidence before reducing the original', () => {
  for (const copy of ['[...values]', 'Array.from(values)']) {
    const source = `const low = ${copy}.sort((first, second) => first - second)[0];`;
    const rule = 'numeric-sort-for-extreme';
    assert.equal(rewrite(rule, source, 'sort'), undefined);
    assert.equal(rewrite(rule, source, 'sort', { verifiedArraySource: 'other' }), undefined);
    assert.ok(rewrite(rule, source, 'sort', { verifiedArraySource: 'values' }));
  }
});

test('effect cleanup separates a semicolonless last statement and preserves fetch signals', () => {
  const fetchRule = 'react-fetch-in-effect-no-abort';
  const effect = (body: string) => `useEffect(() => { ${body} }, [])`;
  for (const [rule, body, anchor] of [
    [fetchRule, 'fetch(url)', 'fetch'],
    ['dom-listener-without-cleanup', "window.addEventListener('load', handler)", 'addEventListener'],
  ]) {
    const fixed = rewrite(rule, effect(body), anchor);
    assert.ok(fixed);
    assert.match(fixed, /return \(\) =>/);
    assert.doesNotThrow(() => new Script(fixed));
  }
  for (const option of ['signal', '"signal": existing', "['signal']: existing", '...options']) {
    assert.equal(rewrite(fetchRule, effect(`fetch(url, { ${option} })`), 'fetch'), undefined);
  }
});

test('a request that may write gets no abort controller, as aborting it can cancel the write', () => {
  const effect = (options: string) =>
    `useEffect(() => { fetch(url, { ${options} }).catch((error) => { if (error.name === 'AbortError') return; throw error; }); }, [id])`;
  for (const options of ["method: 'POST'", 'method: "delete"', 'method: verb', 'method', "'method': `PUT`"]) {
    assert.equal(rewrite('react-fetch-in-effect-no-abort', effect(options), 'fetch'), undefined, options);
  }
  for (const options of ["method: 'GET'", "cache: 'no-store'"]) {
    assert.match(rewrite('react-fetch-in-effect-no-abort', effect(options), 'fetch') ?? '', /controller\.abort\(\)/);
  }
});

test('the inserted abort controller takes the effect body indentation', () => {
  const nested = `useEffect(() => {\n    if (id) {\n      fetch(url);\n    }\n  }, [id]);`;
  assert.match(
    rewrite('react-fetch-in-effect-no-abort', nested, 'fetch') ?? '',
    /\{\n {4}const controller = new AbortController\(\);\n {4}if/,
  );
  const tabs = `useEffect(() => {\n\t\tfetch(url);\n\t}, []);`;
  assert.match(
    rewrite('react-fetch-in-effect-no-abort', tabs, 'fetch') ?? '',
    /\{\n\t\tconst controller = new AbortController\(\);/,
  );
});

test('optional subscriptions short-circuit before the inserted pipe', () => {
  for (const receiver of ['obs$', 'obs$.pipe(filter)']) {
    const source = `import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
class Screen { constructor() { ${receiver}?.subscribe(handle); } }`;
    const fixed = rewrite('angular-subscribe-without-cleanup', source, 'subscribe');
    assert.ok(fixed?.includes(`${receiver}?.pipe(takeUntilDestroyed())`));
  }
});

test('new imports respect executable headers, BOMs and directives', () => {
  for (const header of ['#!/usr/bin/env node\n', '\uFEFF', '"use strict"\n']) {
    const server = rewrite('express-missing-compression', header + 'const app = express()\napp.listen(80)', 'listen');
    assert.ok(server);
    assert.ok(server.startsWith(header + 'import compression'));
    assert.match(server, /express\(\)\napp\.use\(compression\(\)\);/);
    const stream = rewrite(
      'stream-pipe-unhandled-error',
      header + 'async function run() { input.pipe(out); }',
      'input',
    );
    assert.ok(stream?.startsWith(header + 'import { pipeline }'));
  }
  const carriageReturn = rewrite('express-missing-compression', 'const app = express()\rapp.listen(80)', 'listen');
  assert.ok(carriageReturn?.includes('express(); app.use(compression());'));
});

const retryRule = 'retry-without-backoff';
const retryLoop = (body: string) =>
  `for (let attempt=0; attempt<3; attempt++) { try { fetch(url) } catch (error) { ${body} } }`;

test('retry delays keep comments and separate single-line logging statements', () => {
  for (const body of ['console.warn(error)', '/* keep this note */', '\n  // keep this note\n']) {
    const fixed = rewrite(retryRule, `async function run() { ${retryLoop(body)} }`, 'fetch');
    assert.ok(fixed);
    assert.match(fixed, /await new Promise/);
    if (body.includes('keep')) assert.match(fixed, /keep this note/);
    assert.doesNotThrow(() => new Script(fixed));
  }
});

test('an async outer function does not allow await inside a static block', () => {
  const block = (body: string) => `async function run() { class Job { static { ${body} } } }`;
  assert.equal(rewrite(retryRule, block(retryLoop('')), 'fetch'), undefined);
  assert.equal(rewrite('stream-pipe-unhandled-error', block('input.pipe(out)'), 'input'), undefined);
});

test('bulk queue mapping never moves await into a synchronous mapper', () => {
  const rule = 'queue-add-in-loop';
  const loop = "for (const id of ids) { await queue.add('job', await build(id)); }";
  const map = "await Promise.all(ids.map(async id => queue.add('job', await build(id))))";
  for (const body of [loop, map]) assert.equal(rewrite(rule, `async function run() { ${body} }`, 'add'), undefined);
});

test('bcrypt edits skip annotated sync callbacks and class initialization inside callbacks', () => {
  const rule = 'password-hash-sync-in-async';
  const hash = 'bcrypt.hashSync(value, 10)';
  for (const callback of [
    `(value): string => ${hash}`,
    `value => class { field = ${hash}; }`,
    `value => class { static { ${hash}; } }`,
  ]) {
    const text = `import * as bcrypt from 'bcrypt'; async function run() { return values.map(${callback}); }`;
    assert.equal(rewrite(rule, text, 'hashSync'), undefined);
  }
});

test('a guard cache needs a non-static method receiver, including through lexical arrows', () => {
  const rule = 'guard-query-per-request';
  const lookup = 'repo.findOneBy({ id })';
  const source = (member: string) => `class Guard {\n  ${member}\n}\n`;
  for (const member of [`static run() { return ${lookup}; }`, `run() { function load() { return ${lookup}; } }`]) {
    assert.equal(rewrite(rule, source(member), 'findOneBy'), undefined);
  }
  const fixed = rewrite(rule, source(`run() { return () => ${lookup}; }`), 'findOneBy');
  assert.ok(fixed?.includes('this.getOrLoadRepo('));
});

test('a comma expression remains a single Promise.all operand in arrays and hoisted objects', () => {
  for (const literal of [
    '[await first(), await (log(), second())]',
    '{ x: await first(), y: await (log(), second()) }',
  ]) {
    const text = `async function run() {\n  return ${literal};\n}`;
    const fixed = rewrite('serial-awaits-in-literal', text, 'first');
    assert.ok(fixed?.includes('Promise.all([first(), (log(), second())])'));
  }
});
