import assert from 'node:assert/strict';
import { test } from 'node:test';
import { withProgram } from '../performance/helpers.js';
import { createSummaries } from '../../lib/security/taint/summaries.js';
import ts from 'typescript';
import type { CallExpression, Node, SignatureDeclaration, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

test('call-site summaries preserve source order and cache resolved calls by declaration', () => {
  const source = "export function record(value: string) { return value; }\nrecord('first');\nrecord('second');";
  withProgram(source, { 'separate.ts': source }, (program: ProgramAdapter, main: SourceFile) => {
    const checker = program.getTypeChecker();
    assert.ok(program.getSourceFiles);
    const sourceFiles = program.getSourceFiles();
    let signatureLookups = 0;
    const summaries = createSummaries({
      getCompilerOptions: () => program.getCompilerOptions(),
      getSourceFiles: () => sourceFiles,
      getTypeChecker: () => ({
        ...checker,
        getResolvedSignature(call: CallExpression) {
          signatureLookups++;
          return checker.getResolvedSignature(call);
        },
      }),
    });
    const separate = sourceFiles.find((file) => file.fileName.endsWith('/separate.ts'));
    assert.ok(separate);
    for (const file of [main, separate]) {
      const [declaration, ...callStatements] = file.statements;
      assert.ok(declaration && ts.isFunctionDeclaration(declaration));
      const calls = callStatements.map((statement) => {
        assert.ok(ts.isExpressionStatement(statement));
        return statement.expression;
      });
      assert.deepEqual(summaries.callSites(declaration), calls);
      const firstLookupCount = signatureLookups;
      assert.deepEqual(summaries.callSites(declaration), calls);
      assert.equal(signatureLookups, firstLookupCount);
    }
  });
});

test('call sites include calls spelled through an import alias', () => {
  const declaration = 'export function consume(value: string) { return value; }';
  const caller = "import { consume as run } from './consume.js';\nrun('first');";
  withProgram(caller, { 'consume.ts': declaration }, (program: ProgramAdapter) => {
    const summaries = createSummaries(program);
    const consume = program
      .getSourceFiles?.()
      .flatMap((file) => file.statements)
      .find((statement) => ts.isFunctionDeclaration(statement) && statement.name?.text === 'consume');
    assert.ok(consume && ts.isFunctionDeclaration(consume));
    assert.equal(summaries.callSites(consume).length, 1);
  });
});

test('named default exports retain local calls and follow re-export aliases', () => {
  const files = {
    'docs.ts': "export default function read(value: string) { return value; } read('local');",
    'index.ts': "export { default as loadDoc } from './docs.js';",
  };
  const source = "import { loadDoc as lookup } from './index.js'; lookup('external');";
  withProgram(source, files, (program: ProgramAdapter) => {
    const summaries = createSummaries(program);
    const fn = firstFunction(program, 'docs.ts');
    assert.equal(summaries.hasNamedCalls(fn), true);
    assert.deepEqual(
      summaries
        .callSites(fn)
        .map((call) => call.getText())
        .sort(),
      ["lookup('external')", "read('local')"],
    );
  });
});

test('an alias imported by two files collects each call once', () => {
  const declaration = 'export function consume(value: string) { return value; }';
  const caller = "import { consume as run } from './consume.js';\nrun('first');";
  const otherCaller = "import { consume as run } from './consume.js';\nrun('second');";
  withProgram(caller, { 'consume.ts': declaration, 'other.ts': otherCaller }, (program: ProgramAdapter) => {
    const summaries = createSummaries(program);
    const consume = program
      .getSourceFiles?.()
      .flatMap((file) => file.statements)
      .find((statement) => ts.isFunctionDeclaration(statement) && statement.name?.text === 'consume');
    assert.ok(consume && ts.isFunctionDeclaration(consume));
    assert.equal(summaries.callSites(consume).length, 2);
  });
});

// The first function written in the virtual file whose name ends with `fileName`.
function firstFunction(program: ProgramAdapter, fileName: string): SignatureDeclaration {
  const file = program.getSourceFiles?.().find((candidate) => candidate.fileName.endsWith(fileName));
  assert.ok(file, `no ${fileName} in the fixture program`);
  let found: SignatureDeclaration | undefined;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isFunctionDeclaration(node) || ts.isFunctionExpression(node) || ts.isArrowFunction(node)) found = node;
    else ts.forEachChild(node, visit);
  })(file);
  assert.ok(found, `no function in ${fileName}`);
  return found;
}

test('call sites include callers of an anonymous default export, module.exports and a local alias', () => {
  const files = {
    'docs.ts': 'export default function (name: string) { return name; }',
    'arrow.ts': 'export default (name: string) => name;',
    'read.js': 'module.exports = function (name) { return name; };',
    'route.js': "const read = require('./read');\nread('first');",
  };
  const caller = [
    'function findRenamed(value: string) { return value; }',
    "import loadDoc from './docs.js';",
    "import loadArrow from './arrow.js';",
    "loadDoc('first');",
    "loadArrow('first');",
    'const lookup = findRenamed;',
    "lookup('second');",
  ].join('\n');
  withProgram(caller, files, (program: ProgramAdapter) => {
    const summaries = createSummaries(program);
    for (const fileName of ['docs.ts', 'arrow.ts', 'read.js', 'main.ts'])
      assert.equal(summaries.callSites(firstFunction(program, fileName)).length, 1, fileName);
  });
});
