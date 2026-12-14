import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import { finishesBeforeCallerContinues } from '../../lib/reliability/callback-completion.js';
import { checkReactBugs } from '../../lib/reliability/react-bugs.js';
import { withProgram } from '../performance/helpers.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import type { SourceFile } from 'typescript';

test('Object.groupBy and Map.groupBy finish the grouping callback, but do not await it', () => {
  const source = `
    const items = [1, 2];
    let total = 0;
    Object.groupBy(items, (item) => total += item);
    Map.groupBy(items, (item) => total += item);
    Object.groupBy(items, async (item) => total += await Promise.resolve(item));
    const deferred = { groupBy(items, callback) { setTimeout(callback, 0); } };
    deferred.groupBy(items, (item) => total += item);
    Map.groupBy(() => total++, (item) => item);
  `;
  withProgram(
    source,
    {},
    (program, sourceFile) => {
      const checker = program.getTypeChecker();
      const finished = sourceFile.statements.flatMap((statement) => {
        if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return [];
        return statement.expression.arguments
          .filter(ts.isArrowFunction)
          .map((callback) => finishesBeforeCallerContinues(callback, checker));
      });
      assert.deepEqual(finished, [true, true, false, false, false, true]);
    },
    { lib: ['lib.es2024.d.ts'] },
  );
});

const reactFixture = {
  'node_modules/react/index.d.ts': 'export declare function useState<T>(value: T): [T, (value: T) => void];',
};

test('unresolved list references cannot prove a mapped callback is awaited', () => {
  const source = `async function run() {
    const tasks = [1].map(async (item) => item);
    await Promise.all(tasks);
  }`;
  withProgram(source, {}, (program, file) => {
    const checker = program.getTypeChecker();
    function findCallback(node: ts.Node): ts.ArrowFunction | undefined {
      return ts.isArrowFunction(node) ? node : ts.forEachChild(node, findCallback);
    }
    const callback = findCallback(file);
    assert.ok(callback);
    assert.equal(finishesBeforeCallerContinues(callback, checker), true);
    const partial = new Proxy(checker, {
      get(target, key) {
        if (key !== 'getSymbolAtLocation') return Reflect.get(target, key);
        return (node: ts.Node) =>
          ts.isIdentifier(node) && node.text === 'tasks' ? undefined : target.getSymbolAtLocation(node);
      },
    });
    assert.equal(finishesBeforeCallerContinues(callback, partial), false);
  });
});
type GroupingScan = (source: string, inspect: (program: ProgramAdapter, file: SourceFile) => void) => void;
const mutationRule = 'react-state-mutated-in-place';

function verifyGroupingFindings(scan: GroupingScan) {
  const source = (call: string, setter = 'setItems(items)') =>
    [
      "import { useState } from 'react';",
      'export function View() {',
      '  const [items, setItems] = useState<number[]>([]);',
      '  function update(grouping) {',
      `    ${call};`,
      `    ${setter};`,
      '  }',
      '  return null;',
      '}',
    ].join('\n');
  const verify = (fixture: string, expected: { ruleId: string; line: number; column: number }[]) => {
    scan(fixture, (program, file) => {
      const findings = checkReactBugs(file, 'main.ts', program.getTypeChecker());
      assert.deepEqual(
        findings
          .filter(({ ruleId }) => ruleId === mutationRule)
          .map(({ ruleId, line, column }) => ({ ruleId, line, column })),
        expected,
        fixture,
      );
    });
  };
  for (const owner of ['Object', 'Map']) {
    const grouping = `${owner}.groupBy([1], (value) => { items.push(value); return value; })`;
    verify(source(grouping), [{ ruleId: mutationRule, line: 6, column: 5 }]);
    verify(source(grouping, 'setItems([...items])'), []);
    verify(source(`${owner}.groupBy([1], async (value) => { await null; items.push(value); return value; })`), []);
  }
  verify(source('grouping.groupBy([1], (value) => { items.push(value); return value; })'), []);
  verify(
    source(
      '({ groupBy(_items: number[], next: (value: number) => number) { setTimeout(() => next(1), 0); } }).groupBy([1], (value) => { items.push(value); return value; })',
    ),
    [],
  );
}

test('resolved grouping reports in-place React writes, with quiet callback controls', () => {
  verifyGroupingFindings((source, inspect) => withProgram(source, reactFixture, inspect, { lib: ['lib.es2024.d.ts'] }));
});

let nativeAvailable = true;
try {
  executable();
} catch {
  nativeAvailable = false;
}

test(
  'native grouping reports in-place React writes, with quiet callback controls',
  { skip: !nativeAvailable },
  async () => {
    const { withNativeFixture } = await import('../performance/native-fixture.js');
    verifyGroupingFindings((source, inspect) =>
      withNativeFixture('main.ts', { ...reactFixture, 'main.ts': source }, inspect, ['es2024']),
    );
  },
);
