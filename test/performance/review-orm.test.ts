import assert from 'node:assert/strict';
import test from 'node:test';
import * as ts from 'typescript';
import { withProgram } from './helpers.js';
import { checkRedisCall } from '../../lib/performance/datastores/redis.js';
import { isRepeated } from '../../lib/performance/collections/repeated.js';
import { withSyntax } from '../../lib/shared/analysis/compiler.js';
import type { CallExpression, Node, SourceFile } from 'typescript';
import type { PerformanceRuleContext, ProgramAdapter } from '../../lib/shared/types.js';

// Each rule walk over the fixture visits a node at most once, so a few shared walks stay under this
// multiple of the node count; a rescan for each call exceeds it many times over.
const MAX_WALKS_PER_NODE = 4;

function countNodes(root: Node): number {
  let count = 1;
  ts.forEachChild(root, (child) => {
    count += countNodes(child);
  });
  return count;
}

function checkLoopCalls(sourceFile: SourceFile, check: (call: CallExpression) => void) {
  let checkedCalls = 0;
  let bodyWalks = 0;
  let walkedNodes = 0;
  const forEachChild: typeof ts.forEachChild = (node, visitChild, visitChildren) => {
    walkedNodes++;
    if (ts.isBlock(node) && ts.isForOfStatement(node.parent) && node.parent.statement === node) bodyWalks++;
    return ts.forEachChild(node, visitChild, visitChildren);
  };
  // Only rule walks use the wrapped syntax API. The fixture's walk to dispatch calls is separate.
  withSyntax({ ...ts, forEachChild }, () => {
    (function visit(node: Node): void {
      if (ts.isCallExpression(node)) {
        checkedCalls++;
        check(node);
      }
      ts.forEachChild(node, visit);
    })(sourceFile);
  });
  const walkLimit = MAX_WALKS_PER_NODE * countNodes(sourceFile);
  assert.ok(walkedNodes <= walkLimit, `rules walked ${walkedNodes} nodes, over the limit of ${walkLimit}`);
  return { checkedCalls, bodyWalks, walkedNodes };
}

const CALLS_IN_LOOP = 80;

test('many get calls in one loop do not rescan the loop body for each call', () => {
  const calls = Array.from({ length: CALLS_IN_LOOP }, (_, index) => `  cache.get(ids[${index}]);`).join('\n');
  const source = `const cache = new Map<string, string>();\nfunction run(ids: string[]) { for (const id of ids) {\n${calls}\n} }`;
  withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const checker = program.getTypeChecker();
    let reported = 0;
    const context: PerformanceRuleContext = {
      checker,
      program,
      strictNullChecks: true,
      verbatimModuleSyntax: false,
      fireAndForgetNames: new Set(),
      isPackageType: () => false,
      isRepeated: (node: Node) => isRepeated(node, checker),
      report() {
        reported++;
      },
    };
    const { checkedCalls, bodyWalks } = checkLoopCalls(sourceFile, (call) => checkRedisCall(call, context));
    assert.equal(checkedCalls, CALLS_IN_LOOP);
    assert.equal(bodyWalks, 1);
    assert.equal(reported, 0);
  });
});

import { checkPostgresCall } from '../../lib/performance/datastores/postgres.js';
import { onFailurePath } from '../../lib/performance/query-loops/query-loop-exits.js';

const PG_QUERIES_IN_LOOP = 80;

test('many pg queries in one loop do not rescan the loop body for each query', () => {
  const pgTypes = `interface PgResult { rows: { id: number }[] }
export class Pool { query(input: string, values?: unknown[]): Promise<PgResult>; }`;
  const queries = Array.from(
    { length: PG_QUERIES_IN_LOOP },
    (_, index) => `  await pool.query(sql${index % 10}, [id]);`,
  ).join('\n');
  const source = `import { Pool } from 'pg';\nconst pool = new Pool();\ndeclare const sql0: string, sql1: string, sql2: string, sql3: string, sql4: string, sql5: string, sql6: string, sql7: string, sql8: string, sql9: string;\nasync function run(ids: number[]) { for (const id of ids) {\n${queries}\n} }`;
  withProgram(
    source,
    { 'node_modules/@types/pg/index.d.ts': pgTypes },
    (program: ProgramAdapter, sourceFile: SourceFile) => {
      const checker = program.getTypeChecker();
      let reported = 0;
      const context: PerformanceRuleContext = {
        checker,
        program,
        strictNullChecks: true,
        verbatimModuleSyntax: false,
        fireAndForgetNames: new Set(),
        isRepeated: (node: Node) => isRepeated(node, checker),
        isPackageType: () => true,
        report() {
          reported++;
        },
      };
      const { checkedCalls, bodyWalks } = checkLoopCalls(sourceFile, (call) => checkPostgresCall(call, context));
      assert.equal(checkedCalls, PG_QUERIES_IN_LOOP);
      assert.equal(bodyWalks, 2, 'expected one ordered-SQL walk and one failure-only call-site walk');
      assert.equal(reported, PG_QUERIES_IN_LOOP);
    },
  );
});

test('normal calls in one function share the search for failure-only callers', () => {
  const queries = '  query();\n'.repeat(CALLS_IN_LOOP);
  withProgram(`function run() {\n${queries}}\nrun();`, {}, (_program, sourceFile) => {
    const { checkedCalls, walkedNodes } = checkLoopCalls(sourceFile, (call) => {
      assert.equal(onFailurePath(call), false);
    });
    assert.equal(checkedCalls, CALLS_IN_LOOP + 1);
    assert.ok(walkedNodes > 0, 'expected the search for callers to be counted');
  });
});

import * as findThenCreate from '../../lib/performance/orm/find-then-create.js';

const CREATES_IN_FUNCTION = 80;

test('many creates in one function do not rescan the function text for each create', (testContext) => {
  const prismaClient = `export interface UserDelegate { findFirst(args?: object): Promise<any>; create(args: object): Promise<any>; }
export declare class PrismaClient { user: UserDelegate; }`;
  const creates = Array.from(
    { length: CREATES_IN_FUNCTION },
    (_, index) => `  await prisma.user.create({ data: { email: 'user${index}@example.com', role: 'CUSTOMER' } });`,
  ).join('\n');
  const source = `import { PrismaClient } from '@prisma/client';\ndeclare const prisma: PrismaClient;\nexport async function seed() {\n${creates}\n}`;
  withProgram(
    source,
    { 'node_modules/@prisma/client/index.d.ts': prismaClient },
    (program: ProgramAdapter, sourceFile: SourceFile) => {
      const context: PerformanceRuleContext = {
        checker: program.getTypeChecker(),
        program,
        strictNullChecks: true,
        verbatimModuleSyntax: false,
        fireAndForgetNames: new Set(),
        isPackageType: () => false,
        isRepeated: () => false,
        report() {},
      };
      const owner = sourceFile.statements.find(ts.isFunctionDeclaration);
      assert.ok(owner);
      const readFunctionText = testContext.mock.method(owner, 'getText');
      let checkedCalls = 0;
      (function visit(node: Node): void {
        if (ts.isCallExpression(node)) {
          findThenCreate.check(node, context);
          checkedCalls++;
        }
        ts.forEachChild(node, visit);
      })(owner);
      assert.equal(checkedCalls, CREATES_IN_FUNCTION);
      assert.equal(readFunctionText.mock.callCount(), 1);
    },
  );
});
