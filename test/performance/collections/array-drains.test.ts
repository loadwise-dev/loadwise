import assert from 'node:assert/strict';
import { test } from 'node:test';
import { checkArrayDrain } from '../../../lib/performance/collections/array-drains.js';
import { isMemberCall } from '../../../lib/shared/analysis/ast-helpers.js';
import { ts } from '../../../lib/shared/analysis/compiler.js';
import { createRuleContext, lint, withProgram } from '../helpers.js';

test('array FIFO drain reports only an unbounded while loop consuming its own queue', () => {
  const findings = lint(`
    function drain(items: string[], unrelated: string[], pair: [string, string], custom: { length: number; shift(): void }) {
      while (items.length > 0) {
        const first = items.shift();
        if (first) first.toUpperCase();
      }
      items.shift();
      while (pair.length) pair.shift();
      while (unrelated.length) items.shift();
      while (custom.length) custom.shift();
      while (items.length) { items.shift(); break; }
      for (let index = 0; index < 1; index++) items.shift();
      let removed = 0;
      while (items.length && removed++ < 3) items.shift();
      const small = ['one', 'two'];
      while (small.length) small.shift();
      while (items.length !== 0) items.shift();
      while (items.length >= 1) items.shift();
      const growing: string[] = [];
      growing.push(...unrelated);
      while (growing.length) growing.shift();
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');

  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [4, 29],
      [17, 40],
      [18, 39],
      [21, 38],
    ],
  );
  assert.ok(findings.every(({ contextualReason, fix }) => contextualReason && !fix));
});

test('FIFO drains accept loose inequality and a length written on the right', () => {
  const findings = lint(`
    function drain(items: string[], unrelated: string[]) {
      while (items.length != 0) items.shift();
      while (0 < items.length) items.shift();
      while (0 !== items.length) items.shift();
      while (1 <= items.length) items.shift();
      while (1 < items.length) items.shift();
      while (0 <= items.length) items.shift();
      while (0 != unrelated.length) items.shift();
      while (items.length != 1) items.shift();
      while (0 == items.length) items.shift();
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [3, 4, 5, 6],
  );
});

test('FIFO drains require an array receiver and keep small fixed work quiet', () => {
  const findings = lint(`
    class Queue {
      length = 1;
      shift: Array<string>['shift'] = () => 'constant time';
    }
    function drain(items: string[], queue: Queue, pair: [string, string], index: number) {
      while (queue.length) queue.shift();
      while (pair.length) pair.shift();
      while (items.length) {
        const item = items.shift();
        console.log(item);
        items.length = 0;
      }
      let consumed = 0;
      while (items.length) {
        items.shift();
        if (++consumed >= 2) break;
      }
      const tiny = items.slice(0, 2);
      while (tiny.length) {
        tiny.shift();
        console.log(tiny[index]);
      }
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(findings, []);
});

test('variadic tuples and arrays exposed to growth remain eligible', () => {
  const findings = lint(`
    function drain(items: [string, ...string[]], more: string[]) {
      while (items.length) items.shift();
      const tiny = more.slice(0, 2);
      tiny[100] = 'grows';
      while (tiny.length) tiny.shift();
      let visited = 0;
      while (more.length) {
        more.shift();
        if (++visited >= 100) break;
      }
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [3, 34],
      [6, 32],
      [9, 14],
    ],
  );
});

test('array bounds follow lexical bindings and account for repopulating a cleared array', () => {
  const findings = lint(`
    function bounded() {
      const tiny = ['one', 'two'];
      while (tiny.length) tiny.shift();
    }
    function mayGrow(more: string[]) {
      const tiny = ['one', 'two'];
      tiny.push(...more);
      while (tiny.length) tiny.shift();
    }
    function refill(items: string[], more: string[]) {
      while (items.length) {
        items.shift();
        items.length = 0;
        items.push(...more);
      }
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [9, 13],
  );
});

test('a skipped terminal clear or a computed mutating call leaves the array unbounded', () => {
  const findings = lint(`
    function maybeContinue(items: string[]) {
      while (items.length) {
        const item = items.shift();
        if (item) continue;
        items.length = 0;
      }
    }
    function pushThroughIndex(items: string[], method: 'push') {
      const tiny = ['one', 'two'];
      tiny[method](...items);
      while (tiny.length) tiny.shift();
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4, 12],
  );
});

test('terminal empty-array replacement and adjacent leading counter guards bound FIFO shifts', () => {
  const findings = lint(`
    function replace(items: string[], other: string[], condition: boolean) {
      while (items.length) {
        const item = items.shift();
        console.log(item);
        items = [];
      }
      while (items.length) {
        items.shift();
        other = [];
      }
      while (items.length) {
        const item = items.shift();
        if (item) continue;
        items = [];
      }
      let checked = 0;
      while (items.length) {
        if (++checked >= 2) break;
        items.shift();
      }
      let visited = 0;
      while (items.length) {
        if (++visited >= 100) break;
        items.shift();
      }
      let maybeVisited = 0;
      while (items.length) {
        if (condition) { if (++maybeVisited >= 2) break; }
        items.shift();
      }
      let before = 0;
      while (items.length) {
        if (++before >= 9) break;
        items.shift();
      }
      let after = 0;
      while (items.length) {
        items.shift();
        if (++after >= 9) break;
      }
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [9, 13, 25, 30, 39],
  );
});

test('whole-array clears suppress only proven inexpensive shifts', () => {
  const findings = lint(`
    function drain(items: string[], other: string[], refill: (queue: string[]) => void) {
      while (items.length) {
        items.shift();
        items.splice(0);
      }
      while (items.length) {
        items.shift();
        items.splice(0, 1);
      }
      while (items.length) {
        items.shift();
        other.splice(0);
      }
      while (items.length) {
        items.length = 0;
        items.shift();
      }
      while (items.length) {
        items.length = 0;
        items.push(...other);
        items.shift();
      }
      while (items.length) {
        items.length = 0;
        const ignored = refill(items), item = items.shift();
      }
      while (items.length) {
        items.length = 0;
        refill(items);
        items.shift();
      }
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [8, 12, 22, 26, 31],
  );
});

test('counter guards in one scope use bounded statement-list work', () => {
  const loopCount = 64;
  const loops = Array.from(
    { length: loopCount },
    (_, index) =>
      `let count${index} = 0;
      while (items.length) {
        items.shift();
        if (++count${index} >= ${index % 2 === 0 ? 2 : 100}) break;
      }`,
  );
  withProgram(`function drain(items: string[]) { ${loops.join('\n')} }`, {}, (program, sourceFile) => {
    const [fn] = sourceFile.statements;
    assert.ok(ts.isFunctionDeclaration(fn) && fn.body);
    const { body } = fn;
    const statements = body.statements;
    const calls = statements.filter(ts.isWhileStatement).map((loop) => {
      assert.ok(ts.isBlock(loop.statement));
      const [shift] = loop.statement.statements;
      assert.ok(ts.isExpressionStatement(shift) && isMemberCall(shift.expression));
      return shift.expression;
    });
    assert.equal(calls.length, loopCount);
    let indexedReads = 0;
    const countedStatements = new Proxy(statements, {
      get(target, key, receiver) {
        if (typeof key === 'string' && /^\d+$/.test(key)) indexedReads++;
        return Reflect.get(target, key, receiver);
      },
    });
    Object.defineProperty(body, 'statements', { value: countedStatements });
    let reports = 0;
    const context = createRuleContext(program, { report: () => reports++ });
    for (const call of calls) checkArrayDrain(call, context);
    assert.equal(reports, loopCount / 2);
    assert.ok(
      indexedReads <= statements.length * 12,
      `read ${indexedReads} entries for ${statements.length} statements`,
    );
  });
});

test('shadowed counter guards share reference lookups across nested scopes', () => {
  const loopCount = 64;
  const blocks = Array.from(
    { length: loopCount },
    (_, index) =>
      `{ let count = 0;
      while (items.length) {
        items.shift();
        if (++count >= ${index % 2 === 0 ? 2 : 100}) break;
      }`,
  );
  withProgram(
    `function drain(items: string[]) { ${blocks.join('\n')} ${'}'.repeat(loopCount)} }`,
    {},
    (program, sourceFile) => {
      const [fn] = sourceFile.statements;
      assert.ok(ts.isFunctionDeclaration(fn) && fn.body);
      const checker = program.getTypeChecker();
      let referenceLookups = 0;
      const countedChecker = new Proxy(checker, {
        get(target, key, receiver) {
          if (key === 'getSymbolAtLocation') {
            return (node: Parameters<typeof checker.getSymbolAtLocation>[0]) => {
              if (ts.isIdentifier(node) && node.text === 'count') referenceLookups++;
              return checker.getSymbolAtLocation(node);
            };
          }
          return Reflect.get(target, key, receiver);
        },
      });
      let reports = 0;
      const context = createRuleContext(program, { checker: countedChecker, report: () => reports++ });
      let scope = fn.body;
      for (let index = 0; index < loopCount; index++) {
        const block = scope.statements[scope.statements.length - 1];
        assert.ok(ts.isBlock(block));
        const [, loop] = block.statements;
        assert.ok(ts.isWhileStatement(loop) && ts.isBlock(loop.statement));
        const [shift] = loop.statement.statements;
        assert.ok(ts.isExpressionStatement(shift) && isMemberCall(shift.expression));
        checkArrayDrain(shift.expression, context);
        scope = block;
      }
      assert.equal(reports, loopCount / 2);
      assert.ok(referenceLookups <= loopCount * 4, `looked up ${referenceLookups} references for ${loopCount} loops`);
    },
  );
});

test('counter guard reference checks retain the enclosing block boundary', () => {
  const findings = lint(`
    function drain(items: string[]) {
      {
        var count = 0;
        while (items.length) {
          items.shift();
          if (++count >= 2) break;
        }
      }
      console.log(count);
      {
        let count = 0;
        while (items.length) {
          items.shift();
          if (++count >= 2) break;
        }
        console.log({ count });
      }
    }
  `).filter(({ ruleId }) => ruleId === 'array-shift-in-fifo-drain');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [14],
  );
});

test('small local drain proofs share traversal across nested declaration scopes', () => {
  const loopCount = 64;
  const blocks = Array.from(
    { length: loopCount },
    (_, index) =>
      `{ const queue = ['first', 'second'];
      while (queue.length) queue.shift();
      ${index % 2 === 0 ? 'const alias = { queue };' : ''}`,
  );
  withProgram(`function drain() { ${blocks.join('\n')} ${'}'.repeat(loopCount)} }`, {}, (program, sourceFile) => {
    const [fn] = sourceFile.statements;
    assert.ok(ts.isFunctionDeclaration(fn) && fn.body);
    let scope = fn.body;
    const calls = [];
    let indexedReads = 0;
    for (let index = 0; index < loopCount; index++) {
      const block = scope.statements[scope.statements.length - 1];
      assert.ok(ts.isBlock(block));
      const [, loop] = block.statements;
      assert.ok(ts.isWhileStatement(loop) && ts.isExpressionStatement(loop.statement));
      assert.ok(isMemberCall(loop.statement.expression));
      calls.push(loop.statement.expression);
      const countedStatements = new Proxy(block.statements, {
        get(target, key, receiver) {
          if (typeof key === 'string' && /^\d+$/.test(key)) indexedReads++;
          return Reflect.get(target, key, receiver);
        },
      });
      Object.defineProperty(block, 'statements', { value: countedStatements });
      scope = block;
    }
    let reports = 0;
    const context = createRuleContext(program, { report: () => reports++ });
    for (const call of calls) checkArrayDrain(call, context);
    assert.equal(reports, loopCount / 2);
    assert.ok(indexedReads <= loopCount * 20, `read ${indexedReads} statement entries for ${loopCount} loops`);
  });
});
