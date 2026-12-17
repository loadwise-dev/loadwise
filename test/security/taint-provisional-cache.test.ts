// A clean result computed from an unfinished or depth-limited return summary is provisional: it is
// kept for one lookup and one summary state, never settled, and never allowed to hide a value.
import assert from 'node:assert/strict';
import test from 'node:test';
import { sinkArgument, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { createTaint } from '../../lib/security/taint/index.js';
import { createResolutionCache } from '../../lib/security/taint/resolution-cache.js';
import { createSummaries } from '../../lib/security/taint/summaries.js';
import * as ts from 'typescript';
import type { Expression, Node, SourceFile } from 'typescript';
import type { ProgramAdapter, TaintResult, TaintState } from '../../lib/shared/types.js';

const state: TaintState = { sinkKind: 'sql', hops: 0 };
const tainted = { parameter: 0, steps: [], hops: 0 } satisfies TaintResult;

// A stand-in for the return summaries: `cut()` is one read of a summary that is not final.
function summaryState() {
  let incompleteEvents = 0;
  const summaries = {
    epoch: 0,
    cut: () => void incompleteEvents++,
    incompleteEvents: () => incompleteEvents,
    summaryDepth: () => 0,
    summaryEpoch: () => summaries.epoch,
  };
  return summaries;
}

// `levels[0]` is the leaf; every other level reads the level below it twice, as `value + value` does.
function diamondChain(size: number): Expression[] {
  return Array.from({ length: size }, () => ts.factory.createIdentifier('level'));
}

test('a miss that leaned on a cut summary is evaluated once per lookup, not once per path', () => {
  for (const size of [8, 16, 32]) {
    const levels = diamondChain(size);
    const summaries = summaryState();
    let evaluations = 0;
    const resolve = createResolutionCache((expression) => {
      evaluations++;
      const below = levels[levels.indexOf(expression) - 1];
      if (!below) return void summaries.cut();
      return resolve(below, state) ?? resolve(below, state);
    }, summaries);
    assert.equal(resolve(levels[size - 1], state), undefined);
    assert.equal(evaluations, size, `${size} levels required ${evaluations} evaluations`);
  }
});

test('a provisional miss is evaluated again once the summary state changes and can then be tainted', () => {
  const [leaf, reader, root] = diamondChain(3);
  const summaries = summaryState();
  let leafEvaluations = 0;
  const resolve = createResolutionCache((expression) => {
    if (expression === leaf) {
      leafEvaluations++;
      summaries.cut();
      // The revised summary state shows a flow the first one missed.
      return summaries.epoch > 0 ? tainted : undefined;
    }
    if (expression === reader) return resolve(leaf, state);
    const before = resolve(reader, state);
    assert.equal(before, undefined);
    summaries.epoch++;
    return resolve(reader, state);
  }, summaries);
  assert.equal(resolve(root, state), tainted);
  assert.equal(leafEvaluations, 2);
});

test('a provisional miss evaluated while the summary state moved is not kept at all', () => {
  const [leaf, root] = diamondChain(2);
  const summaries = summaryState();
  let leafEvaluations = 0;
  const resolve = createResolutionCache((expression) => {
    if (expression === leaf) {
      leafEvaluations++;
      summaries.cut();
      // The state moves during the evaluation: its start and its end saw different summaries.
      if (leafEvaluations === 1) summaries.epoch++;
      return leafEvaluations > 1 ? tainted : undefined;
    }
    assert.equal(resolve(leaf, state), undefined);
    // Even back in the state the evaluation started in, its result mixed two states.
    summaries.epoch--;
    return resolve(leaf, state);
  }, summaries);
  assert.equal(resolve(root, state), tainted);
});

test('a provisional miss and everything that reused it are never settled across lookups', () => {
  const [leaf, reader, root] = diamondChain(3);
  const summaries = summaryState();
  let flows = false;
  const evaluated: Expression[] = [];
  const resolve = createResolutionCache((expression) => {
    evaluated.push(expression);
    if (expression === root) return resolve(leaf, state) ?? resolve(reader, state);
    if (expression === reader) return resolve(leaf, state);
    summaries.cut();
    return flows ? tainted : undefined;
  }, summaries);
  assert.equal(resolve(root, state), undefined);
  // `reader` saw no cut itself: it only reused the leaf's provisional miss.
  assert.deepEqual(evaluated, [root, leaf, reader]);
  flows = true;
  assert.equal(resolve(reader, state), tainted);
  assert.equal(resolve(root, state), tainted);
});

test('a tainted value found during the lookup voids the provisional misses before it', () => {
  const [leaf, source, root] = diamondChain(3);
  const summaries = summaryState();
  let found = false;
  const resolve = createResolutionCache((expression) => {
    if (expression === source) {
      found = true;
      return tainted;
    }
    if (expression === leaf) {
      summaries.cut();
      return found ? tainted : undefined;
    }
    assert.equal(resolve(leaf, state), undefined);
    resolve(source, state);
    return resolve(leaf, state);
  }, summaries);
  assert.equal(resolve(root, state), tainted);
});

const preamble = [
  "import express from 'express';",
  'declare function sink(value: unknown): void;',
  'declare const flag: boolean;',
  'const app = express();',
  // Deeper than the summary depth limit, so `level1` only ever has a summary cut short.
  'const level4 = (value: string) => value;',
  'const level3 = (value: string) => level4(value);',
  'const level2 = (value: string) => level3(value);',
  'const level1 = (value: string) => level2(value);',
];

// `value0` reads a cut summary; each later value reads the one before it twice, so the number of
// paths from the sink to `value0` doubles per level.
function doublingChain(levels: number, leaf: string, last = ''): string {
  const values = [`const value0 = ${leaf};`];
  for (let level = 1; level <= levels; level++)
    values.push(`const value${level} = value${level - 1} + value${level - 1};`);
  const body = `${values.join(' ')} sink(value${levels}${last});`;
  return [...preamble, `app.get('/items', (req, res) => { ${body} });`].join('\n');
}

// The trace of the sink argument and the number of symbol lookups it took, which grows with the
// number of identifier evaluations.
function tracedWithLookups(source: string) {
  return withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const checker = program.getTypeChecker();
    let lookups = 0;
    const observed: ProgramAdapter = {
      ...program,
      getTypeChecker: () => ({
        ...checker,
        getSymbolAtLocation(node: Node) {
          lookups++;
          return checker.getSymbolAtLocation(node);
        },
      }),
    };
    return { trace: createTaint(observed).trace(sinkArgument(sourceFile), 'sql'), lookups };
  });
}

test('values read along many paths above a depth-limited helper are traced in linear time', () => {
  const small = tracedWithLookups(doublingChain(4, "level1('fixed')"));
  const large = tracedWithLookups(doublingChain(16, "level1('fixed')"));
  assert.equal(small.trace, undefined);
  assert.equal(large.trace, undefined);
  // Four times the levels: linear work is about four times the lookups, one walk per path about 4096
  // times. The sizes stay small so that walking every path still ends, and fails here, in seconds.
  assert.ok(large.lookups < small.lookups * 8, `4 levels: ${small.lookups} lookups, 16 levels: ${large.lookups}`);
});

test('a request value below the provisional misses of a depth-limited helper is still reported', () => {
  assert.equal(tracedWithLookups(doublingChain(12, "level1('fixed') + req.query.x")).trace?.label, 'req.query.x');
});

test('a request value above the provisional misses of a depth-limited helper is still reported', () => {
  assert.equal(tracedWithLookups(doublingChain(12, "level1('fixed')", ' + req.query.x')).trace?.label, 'req.query.x');
});

test('a request value passed through the depth-limited helper stays cut the same way on every path', () => {
  // The cut is the documented depth limit, not a cache artifact: every path gives the same answer.
  assert.equal(tracedWithLookups(doublingChain(1, 'level1(req.query.x)')).trace, undefined);
  assert.equal(tracedWithLookups(doublingChain(12, 'level1(req.query.x)')).trace, undefined);
});

test('a miss read from a recursive placeholder does not outlive the revision of that placeholder', () => {
  // For `second`, the recursive call first reads the empty placeholder, and `once` and `twice` reuse
  // that miss; only the revised placeholder shows that `pick(second, first)` returns `second`.
  const source = [
    ...preamble,
    'function pick(first: string, second: string): string {',
    '  const once = flag ? first : pick(second, first);',
    '  const twice = once + once;',
    '  return twice + twice;',
    '}',
    "app.get('/items', (req, res) => { sink(pick('fixed', req.query.x)); });",
  ].join('\n');
  assert.equal(tracedWithLookups(source).trace?.label, 'req.query.x');
});

function callNamed(sourceFile: SourceFile, name: string) {
  let found: ts.CallExpression | undefined;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === name) found ??= node;
    ts.forEachChild(node, visit);
  })(sourceFile);
  if (!found) throw new Error(`no call to ${name}`);
  return found;
}

test('the summary epoch moves when a summary is stored and is its own inside each summary in progress', () => {
  const source = [...preamble, "app.get('/items', (req, res) => { sink(level2(req.query.x)); });"].join('\n');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const summaries = createSummaries(program);
    const epochsInside = new Set<number>();
    const flows = (expression: Expression): boolean => {
      epochsInside.add(summaries.summaryEpoch());
      if (!ts.isCallExpression(expression)) return true;
      const callee = summaries.localCallee(expression);
      return Boolean(callee && summaries.returnSummary(callee, 'sql', flows).length > 0);
    };
    const level2 = summaries.localCallee(callNamed(sourceFile, 'level2'));
    assert.ok(level2);
    const idle = summaries.summaryEpoch();
    assert.deepEqual(summaries.returnSummary(level2, 'sql', flows), [0]);
    // level2, level3 and level4 were each in progress once.
    assert.equal(epochsInside.size, 3);
    assert.ok(!epochsInside.has(idle));
    const stored = summaries.summaryEpoch();
    assert.notEqual(stored, idle);
    // A stored summary answers without changing what any other lookup can see.
    assert.deepEqual(summaries.returnSummary(level2, 'sql', flows), [0]);
    assert.equal(summaries.summaryEpoch(), stored);
  });
});

test('the summary epoch moves when a recursive summary revises its placeholder', () => {
  const source = [
    ...preamble,
    'function swap(first: string, second: string): string { return flag ? first : swap(second, first); }',
    "app.get('/items', (req, res) => { sink(swap('fixed', req.query.x)); });",
  ].join('\n');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const summaries = createSummaries(program);
    const swap = summaries.localCallee(callNamed(sourceFile, 'swap'));
    assert.ok(swap);
    const epochByRound: number[] = [];
    let placeholder: number[] = [];
    const flows = (_expression: Expression, parameterIndex: number): boolean => {
      // The first parameter flows directly; the second only through the recursive call's summary.
      if (parameterIndex === 0) return true;
      placeholder = summaries.returnSummary(swap, 'sql', flows);
      epochByRound.push(summaries.summaryEpoch());
      return placeholder.includes(0);
    };
    assert.deepEqual(summaries.returnSummary(swap, 'sql', flows), [0, 1]);
    // Rounds read the placeholders [], [0] and [0, 1]: each revision is a state of its own.
    assert.equal(epochByRound.length, 3);
    assert.equal(new Set(epochByRound).size, 3);
  });
});

test('a sink traced after a provisional miss gives the same answer as when it is traced first', () => {
  const source = [
    ...preamble,
    'declare function other(value: unknown): void;',
    "app.get('/items', (req, res) => {",
    "  const cut = level1('fixed');",
    '  const shared = cut + cut;',
    '  other(shared + shared);',
    '  sink(shared + req.query.x);',
    '});',
  ].join('\n');
  const labelsInOrder = (order: string[]) =>
    withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
      const taint = createTaint(program);
      const labels: Record<string, string | undefined> = {};
      for (const name of order) labels[name] = taint.trace(sinkArgument(sourceFile, name), 'sql')?.label;
      return { sink: labels.sink, other: labels.other };
    });
  const sinkFirst = labelsInOrder(['sink', 'other']);
  assert.deepEqual(sinkFirst, { sink: 'req.query.x', other: undefined });
  assert.deepEqual(labelsInOrder(['other', 'sink']), sinkFirst);
});
