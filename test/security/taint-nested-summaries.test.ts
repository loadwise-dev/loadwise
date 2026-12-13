import assert from 'node:assert/strict';
import test from 'node:test';
import { sinkArgument, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { createTaint } from '../../lib/security/taint/index.js';
import { takeTaintLimitNote } from '../../lib/security/taint/limits.js';
import { createSummaries } from '../../lib/security/taint/summaries.js';
import { ts } from '../../lib/shared/analysis/compiler.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

function callNamed(sourceFile: SourceFile, name: string): CallExpression {
  let found: CallExpression | undefined;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === name) found ??= node;
    ts.forEachChild(node, visit);
  })(sourceFile);
  if (!found) throw new Error(`no call to ${name}`);
  return found;
}

const preamble = [
  "import express from 'express';",
  'declare function sink(value: unknown): void;',
  'declare function other(value: unknown): void;',
  'const app = express();',
];

function route(helpers: string[], body: string): string {
  return [...preamble, ...helpers, `app.get('/items', (req, res) => { ${body} });`].join('\n');
}

function traceBoth(source: string) {
  return withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const taint = createTaint(program);
    return {
      sink: taint.trace(sinkArgument(sourceFile, 'sink'), 'sql'),
      other: taint.trace(sinkArgument(sourceFile, 'other'), 'sql'),
    };
  });
}

function traced(source: string) {
  return withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) =>
    createTaint(program).trace(sinkArgument(sourceFile, 'sink'), 'sql'),
  );
}

test('a wrapper of a local pass-through helper carries the request value to the sink', () => {
  const source = route(
    ['const normalize = (value: string) => value;', 'const clean = (value: string) => normalize(value);'],
    'sink(clean(req.query.x));',
  );
  assert.equal(traced(source)?.label, 'req.query.x');
});

test('a wrapper of a wrapper of a wrapper is followed', () => {
  const source = route(
    [
      'const first = (value: string) => value;',
      'const second = (value: string) => first(value);',
      'const third = (value: string) => second(value);',
    ],
    'sink(third(req.query.x));',
  );
  assert.equal(traced(source)?.label, 'req.query.x');
});

test('an inner helper that returns a number keeps the wrapper clean', () => {
  const source = route(
    ['const toNumber = (value: string) => Number(value);', 'const clean = (value: string) => toNumber(value);'],
    'sink(clean(req.query.x));',
  );
  assert.equal(traced(source), undefined);
});

test('an inner helper that ignores its argument keeps the wrapper clean', () => {
  const source = route(
    ['const fixed = (_value: string) => "constant";', 'const clean = (value: string) => fixed(value);'],
    'sink(clean(req.query.x));',
  );
  assert.equal(traced(source), undefined);
});

test('a wrapper only passes the tainted argument position of its inner helper', () => {
  const source = route(
    [
      'const second = (_first: string, value: string) => value;',
      'const wrap = (value: string) => second(value, "constant");',
    ],
    'sink(wrap(req.query.x));',
  );
  assert.equal(traced(source), undefined);
});

test('direct recursion terminates and stays clean without a base case that returns the value', () => {
  const source = route(['function loop(value: string): string { return loop(value); }'], 'sink(loop(req.query.x));');
  assert.equal(traced(source), undefined);
});

test('mutual recursion terminates and finds the flow from either side regardless of lookup order', () => {
  const helpers = [
    'function ping(value: string, depth: number): string { return depth ? pong(value, depth - 1) : value; }',
    'function pong(value: string, depth: number): string { return ping(value, depth); }',
  ];
  const source = route(helpers, 'other(pong(req.query.x, 2)); sink(ping(req.query.y, 2));');
  const found = traceBoth(source);
  assert.equal(found.other?.label, 'req.query.x');
  assert.equal(found.sink?.label, 'req.query.y');
});

test('mutual recursion with no exit that returns the value stays clean', () => {
  const helpers = [
    'function ping(value: string): string { return pong(value); }',
    'function pong(value: string): string { return ping(value); }',
  ];
  const found = traceBoth(route(helpers, 'other(pong(req.query.x)); sink(ping(req.query.y));'));
  assert.equal(found.other, undefined);
  assert.equal(found.sink, undefined);
});

test('a chain of helpers deeper than the summary limit is counted as a depth limit hit', () => {
  const source = route(
    [
      'const level4 = (value: string) => value;',
      'const level3 = (value: string) => level4(value);',
      'const level2 = (value: string) => level3(value);',
      'const level1 = (value: string) => level2(value);',
    ],
    'sink(level1(req.query.x));',
  );
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    assert.equal(createTaint(program).trace(sinkArgument(sourceFile), 'sql'), undefined);
    assert.match(takeTaintLimitNote()?.message ?? '', /call-chain depth limit 1 time;/);
  });
});

test('a summary cut short by the depth limit is computed once per depth, not once per request', () => {
  const source = route(
    [
      'const level4 = (value: string) => value;',
      'const level3 = (value: string) => level4(value);',
      'const level2 = (value: string) => level3(value);',
      'const level1 = (value: string) => level2(value);',
    ],
    'sink(level1(req.query.x));',
  );
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const summaries = createSummaries(program);
    let computations = 0;
    const flows = (expression: Expression): boolean => {
      computations++;
      if (!ts.isCallExpression(expression)) return true;
      const callee = summaries.localCallee(expression);
      return Boolean(callee && summaries.returnSummary(callee, 'sql', flows).length > 0);
    };
    const level1 = summaries.localCallee(callNamed(sourceFile, 'level1'));
    assert.ok(level1);
    const first = summaries.returnSummary(level1, 'sql', flows);
    const computationsAfterFirst = computations;
    for (let repeat = 0; repeat < 5; repeat++) assert.deepEqual(summaries.returnSummary(level1, 'sql', flows), first);
    assert.equal(computations, computationsAfterFirst);
  });
});

test('a recursive helper that swaps its parameters reports the flow of the swapped argument', () => {
  const source = route(
    ['declare const flag: boolean;', 'function swap(a: string, b: string): string { return flag ? a : swap(b, a); }'],
    "sink(swap('constant', req.query.x));",
  );
  assert.equal(traced(source)?.label, 'req.query.x');
});

test('a chain of callers deeper than the hop limit is counted as a depth limit hit', () => {
  const names = ['one', 'two', 'three', 'four', 'five', 'six'];
  const helpers = names.map((name, index) =>
    index === 0
      ? `function ${name}(value: string) { sink(value); }`
      : `function ${name}(value: string) { ${names[index - 1]}(value); }`,
  );
  const source = route(helpers, 'six(req.query.x);');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    assert.equal(createTaint(program).trace(sinkArgument(sourceFile), 'sql'), undefined);
    assert.match(takeTaintLimitNote()?.message ?? '', /call-chain depth limit \d+ times?;/);
  });
});

test('a helper too long to summarize is counted once and its value is not invented', () => {
  const filler = Array.from({ length: 41 }, () => 'counter++;').join(' ');
  const source = route(
    [`function long(value: string) { let counter = 0; ${filler} return value; }`],
    'sink(long(req.query.x));',
  );
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    const taint = createTaint(program);
    assert.equal(taint.trace(sinkArgument(sourceFile), 'sql'), undefined);
    assert.equal(taint.trace(sinkArgument(sourceFile), 'sql'), undefined);
    assert.match(takeTaintLimitNote()?.message ?? '', /skipped 1 helper function too long to summarize/);
  });
});

test('no limit note appears when the analysis stays within its limits', () => {
  const source = route(['const clean = (value: string) => value;'], 'sink(clean(req.query.x));');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    assert.ok(createTaint(program).trace(sinkArgument(sourceFile), 'sql'));
    assert.equal(takeTaintLimitNote(), undefined);
  });
});

test('a function name shared by thousands of calls caps the call sites it examines', () => {
  const unrelatedCalls = Array.from({ length: 2100 }, () => "get('constant');").join('\n');
  const source = [
    ...preamble,
    'function get(value: string) { sink(value); }',
    unrelatedCalls,
    "app.get('/items', (req, res) => { get(req.query.x); });",
  ].join('\n');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    assert.equal(createTaint(program).trace(sinkArgument(sourceFile), 'sql'), undefined);
    assert.match(takeTaintLimitNote()?.message ?? '', /capped the call sites examined for 1 function;/);
  });
});

test('a function name with a moderate number of calls is searched completely', () => {
  const calls = Array.from({ length: 50 }, () => "get('constant');").join('\n');
  const source = [
    ...preamble,
    'function get(value: string) { sink(value); }',
    calls,
    "app.get('/items', (req, res) => { get(req.query.x); });",
  ].join('\n');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    assert.equal(createTaint(program).trace(sinkArgument(sourceFile), 'sql')?.label, 'req.query.x');
    assert.doesNotMatch(takeTaintLimitNote()?.message ?? '', /capped the call sites/);
  });
});

test('every function sharing a capped name is counted in the call-site note', () => {
  const unrelatedCalls = Array.from({ length: 2100 }, () => "get('constant');").join('\n');
  const source = [
    ...preamble,
    'function get(value: string) { sink(value); }',
    'const store = { get(value: string) { other(value); } };',
    unrelatedCalls,
    "app.get('/items', (req, res) => { get(req.query.x); store.get(req.query.y); });",
  ].join('\n');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    takeTaintLimitNote();
    const taint = createTaint(program);
    taint.trace(sinkArgument(sourceFile, 'sink'), 'sql');
    taint.trace(sinkArgument(sourceFile, 'other'), 'sql');
    assert.match(takeTaintLimitNote()?.message ?? '', /capped the call sites examined for 2 functions;/);
  });
});

test('a nested summary gives the same findings whichever sink is traced first', () => {
  const source = route(
    [
      'const level4 = (value: string) => value;',
      'const level3 = (value: string) => level4(value);',
      'const level2 = (value: string) => level3(value);',
      'const level1 = (value: string) => level2(value);',
    ],
    'other(level2(req.query.y)); sink(level1(req.query.x));',
  );
  const labelsInOrder = (order: string[]) =>
    withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
      const taint = createTaint(program);
      const labels: Record<string, string | undefined> = {};
      for (const name of order) labels[name] = taint.trace(sinkArgument(sourceFile, name), 'sql')?.label;
      return { sink: labels.sink, other: labels.other };
    });
  const sinkFirst = labelsInOrder(['sink', 'other']);
  assert.deepEqual(sinkFirst, { sink: undefined, other: 'req.query.y' });
  assert.deepEqual(labelsInOrder(['other', 'sink']), sinkFirst);
});
test('a wrapper preserves a checked return in a nested summary', () => {
  const source = route(
    [
      'function onlySafe(value: string) { if (!/^[a-z]+$/.test(value)) throw new Error(); return value; }',
      'function wrap(value: string) { return onlySafe(value); }',
    ],
    'sink(wrap(req.query.x));',
  );
  assert.equal(traced(source), undefined);
});
