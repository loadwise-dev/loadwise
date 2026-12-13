// Hoisted `var` lookups walk each scope once, and an identifier guard regex whose class range spans
// quotes or semicolons is not a closed alphabet.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as typescript from 'typescript';
import { withSyntax } from '../../lib/shared/analysis/compiler.js';
import { findLexicalDeclaration } from '../../lib/security/lexical-declaration.js';
import { isClosedAnchoredRegex } from '../../lib/security/pg-identifier-guards.js';
import { withProgram } from '../performance/helpers.js';
import type { Identifier, Node, NodeArray, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

function referenceNamed(sourceFile: SourceFile, name: string): Identifier {
  let found: Identifier | undefined;
  (function visit(node: Node): void {
    if (typescript.isIdentifier(node) && node.text === name && typescript.isCallExpression(node.parent)) found = node;
    typescript.forEachChild(node, visit);
  })(sourceFile);
  assert.ok(found, `no reference to ${name}`);
  return found;
}

test('a second lookup in the same scope reuses its hoisted var names', () => {
  const source = [
    "const fixed = 'a';",
    'if (fixed) { var hidden = 1; }',
    'function inner() { var local = 2; return local; }',
    'run(alpha);',
    'run(beta);',
    'run(hidden);',
    'run(local);',
    'run(fixed);',
    'declare function run(value: unknown): void;',
  ].join('\n');
  const sourceFile = typescript.createSourceFile('scope.ts', source, typescript.ScriptTarget.Latest, true);
  const lookup = (name: string) => findLexicalDeclaration(referenceNamed(sourceFile, name));
  let childWalks = 0;
  function countingForEachChild<Result>(
    node: Node,
    visitNode: (child: Node) => Result | undefined,
    visitNodes?: (children: NodeArray<Node>) => Result | undefined,
  ): Result | undefined {
    childWalks++;
    return typescript.forEachChild(node, visitNode, visitNodes);
  }
  const countingSyntax = { ...typescript, forEachChild: countingForEachChild };
  const walksPerLookup = withSyntax(countingSyntax, () =>
    ['alpha', 'beta'].map((name) => {
      const before = childWalks;
      lookup(name);
      return childWalks - before;
    }),
  );
  assert.ok(walksPerLookup[0] > 0, 'the first lookup walks the file for hoisted vars');
  assert.equal(walksPerLookup[1], 0);
  assert.deepEqual(lookup('hidden'), { kind: 'other' });
  assert.equal(lookup('local'), undefined);
  assert.equal(lookup('fixed')?.kind, 'const');
});

test('an identifier guard range that spans a quote or semicolon is not a closed alphabet', () => {
  const patterns = [
    '/^[!-~]+$/',
    '/^[#-z]+$/',
    '/^[_-z]+$/',
    '/^[a-z_][a-z0-9_]*$/',
    '/^[A-Za-z0-9_-]+$/',
    '/^[[!-~]&&[A-Z]]+$/v',
    '/^[[!-~]&&[#-z]]+$/v',
  ];
  const source = patterns.map((pattern, index) => `export const pattern${index} = ${pattern};`).join('\n');
  const closed = withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    sourceFile.statements.map((statement) => {
      assert.ok(typescript.isVariableStatement(statement));
      const initializer = statement.declarationList.declarations[0].initializer;
      assert.ok(initializer);
      return isClosedAnchoredRegex(initializer, program.getTypeChecker());
    }),
  );
  assert.deepEqual(closed, [false, false, false, true, true, true, false]);
});
