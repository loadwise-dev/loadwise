// Guards that pin a request value before it reaches a sink.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { isGuardedUse, isPathRewrittenBetween } from '../../lib/security/taint/guards.js';
import { withContext, sinkArgument, stubs } from './helpers.js';
import type { SourceFile } from 'typescript';
import type { SecurityRuleContext } from '../../lib/shared/types.js';

// The trace label at sink(), or null when the value is clean; checked with and without the
// installed types.
function tracedLabel(body: string) {
  const source = [
    "import express from 'express';",
    'declare function sink(value: unknown): void;',
    "const ALLOWED = ['name', 'date'];",
    'const app = express();',
    `app.get('/items', (req, res) => { const { sort } = req.query; ${body} });`,
  ].join('\n');
  const labelWith = (files: Record<string, string>) =>
    withContext(
      source,
      files,
      (context: SecurityRuleContext, sourceFile: SourceFile) =>
        context.taint.trace(sinkArgument(sourceFile), 'sql')?.label ?? null,
    );
  const typed = labelWith(stubs.express);
  const untyped = labelWith({});
  assert.ok(untyped === null || untyped === typed, 'traced only without types');
  return typed;
}

test('typeof and Number checks pin a value to a number', () => {
  assert.equal(tracedLabel("if (typeof sort !== 'number') return; sink(sort);"), null);
  assert.equal(tracedLabel("if (typeof sort === 'number') sink(sort);"), null);
  assert.equal(tracedLabel('if (!Number.isInteger(sort)) throw new Error(); sink(sort);'), null);
  assert.equal(tracedLabel("if (typeof sort === 'string') sink(sort);"), 'req.query');
});

test('equality with literals and literal-set includes pin a value', () => {
  assert.equal(tracedLabel("if (sort !== 'asc' && sort !== 'desc') return; sink(sort);"), null);
  assert.equal(tracedLabel("sink(sort === 'asc' ? sort : 'desc');"), null);
  assert.equal(tracedLabel("if (sort === 'asc' || sort === 'desc') sink(sort);"), null);
  assert.equal(tracedLabel("if (['asc', 'desc'].includes(sort)) sink(sort);"), null);
  assert.equal(tracedLabel('if (!ALLOWED.includes(sort)) return; sink(sort);'), null);
  assert.equal(tracedLabel("if (sort === 'asc' || sort.length < 5) sink(sort);"), 'req.query');
  assert.equal(tracedLabel("if (sort !== 'asc') console.log(sort); sink(sort);"), 'req.query');
});

test('switch cases over literals pin the value, default and fallthrough from default do not', () => {
  assert.equal(tracedLabel("switch (sort) { case 'asc': case 'desc': sink(sort); break; }"), null);
  assert.equal(tracedLabel("switch (sort) { case 'asc': sink(sort); break; default: sink(sort); }"), null);
  assert.equal(tracedLabel('switch (sort) { default: sink(sort); }'), 'req.query');
  assert.equal(tracedLabel("switch (sort) { default: case 'asc': sink(sort); }"), 'req.query');
});

test('a guard does not hold when the value is reassigned or the guard comes after the use', () => {
  assert.equal(
    tracedLabel("let value = sort; if (value !== 'asc') return; value = req.query.other; sink(value);"),
    'req.query.other',
  );
  assert.equal(tracedLabel("sink(sort); if (sort !== 'asc') return;"), 'req.query');
});

// Whether the use of `p` inside `sink(p)` is credited as guarded by the allowlist check.
function parameterGuarded(rewrite: string) {
  const source = [
    'declare function sink(value: unknown): void;',
    'function outer(p: string) {',
    `  const rewrite = () => { ${rewrite} };`,
    "  const consumer = () => { if (p === 'safe') { rewrite(); sink(p); } };",
    '  consumer();',
    '}',
  ].join('\n');
  return withContext(source, {}, (context: SecurityRuleContext, sourceFile: SourceFile) => {
    const use = sinkArgument(sourceFile);
    return ts.isIdentifier(use) && isGuardedUse(use, use, context.checker);
  });
}

test('a parameter rewritten by a sibling callback loses its guard', () => {
  assert.equal(parameterGuarded("p = 'other';"), false);
  assert.equal(parameterGuarded('console.log(p);'), true);
});

test('a guard expires only when the checked property or its parent is written before use', () => {
  const written = (statements: string, later = '') =>
    withContext(
      `declare function sink(value: string): void;
       declare let row: { details: { label: string; note: string } };
       const observation = row.details.label;
       ${statements}
       sink(row.details.label);
       ${later}`,
      {},
      (context, sourceFile) => {
        const read = sinkArgument(sourceFile);
        return isPathRewrittenBetween(read, sourceFile.statements[2], read, context.checker);
      },
    );
  assert.equal(written("row.details.label = 'updated';"), true);
  assert.equal(written("row.details = { label: 'updated', note: '' };"), true);
  assert.equal(written("({ label: row.details.label } = { label: 'updated' });"), true);
  assert.equal(written("const alias = row.details; [alias.label] = ['updated'];"), true);
  assert.equal(written("row.details.note = 'updated';"), false);
  assert.equal(written("({ label: row.details.note } = { label: 'updated' });"), false);
  assert.equal(written('', "row.details.label = 'after the use';"), false);
});

test('a guard on a stable binding holds inside arrow callbacks created after it', () => {
  const guard = 'const column = req.query.column; if (!ALLOWED.includes(column)) return;';
  assert.equal(tracedLabel(`${guard} [1, 2].forEach((page) => sink(column + page));`), null);
  assert.equal(tracedLabel(`${guard} [1, 2].forEach(function (page) { sink(column + page); });`), null);
  const createdBeforeGuard =
    'const column = req.query.column; const calls: (() => void)[] = []; for (const page of [1, 2]) { calls.push(() => sink(column)); if (!ALLOWED.includes(column)) return; } calls.forEach((call) => call());';
  assert.equal(tracedLabel(createdBeforeGuard), 'req.query.column');
  const hoisted = `const column = req.query.column; helper(); if (!ALLOWED.includes(column)) return; function helper() { sink(column); }`;
  assert.equal(tracedLabel(hoisted), 'req.query.column');
});

test('a let written only by its initializer keeps its guard; a later plain overwrite replaces its value', () => {
  assert.equal(tracedLabel('let name = req.query.name; if (!ALLOWED.includes(name)) return; sink(name);'), null);
  assert.equal(
    tracedLabel('let name = req.query.name; if (!ALLOWED.includes(name)) return; name = req.query.other; sink(name);'),
    'req.query.other',
  );
  assert.equal(tracedLabel('let id = req.query.id; id = parseInt(String(id), 10); sink(id);'), null);
  assert.equal(
    tracedLabel('let id = req.query.id; if (req.query.flag) id = parseInt(String(id), 10); sink(id);'),
    'req.query.id',
  );
  assert.equal(tracedLabel("let id = 'fixed'; id = req.query.id; sink(id);"), 'req.query.id');
});

test('a plain overwrite does not hide a later write made inside a callback', () => {
  assert.equal(
    tracedLabel(
      "let where = ''; where = 'WHERE active = 1'; Object.keys(req.query).forEach((key) => { where += ' AND ' + key + ' = 1'; }); sink('SELECT * FROM t ' + where);",
    ),
    'req.query',
  );
  assert.equal(
    tracedLabel(
      'let id = req.query.id; id = parseInt(String(id), 10); [1].forEach(() => { id = req.query.other; }); sink(id);',
    ),
    'req.query.id',
  );
});
test('a callback guard supersedes writes made before the callback', () => {
  const setup = 'const row = { name: req.query.name }; row.name = req.query.other;';
  const local = 'const run = () => { if (!ALLOWED.includes(row.name)) return; sink(row.name); }; run();';
  assert.equal(tracedLabel(setup + local), null);
  assert.ok(tracedLabel(setup + 'const run = () => { sink(row.name); }; run();'));
  const sibling = 'const update = () => { row.name = req.query.other; };';
  assert.ok(tracedLabel(setup + sibling + local.replace('sink(row.name)', 'update(); sink(row.name)')));
});
