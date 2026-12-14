// The native checker adapter answers getIndexInfosOfType in the TypeScript 6 shape, so rules that
// read an accumulator's index signature analyse the file instead of skipping it.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import type { SourceFile, Statement, VariableStatement } from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../../lib/shared/types.js';
import type { SourceAnalyzer } from '../../../lib/performance/types/source-analyzer.js';
import type { AnalyzerSkips } from '../../../lib/performance/types/program-scan.js';
import ts from 'typescript';
import { analyzeNative } from '../../../lib/performance/engine/native.js';
import * as compiler from '../../../lib/shared/analysis/compiler.js';

// The native syntax tree has no `ts.isVariableStatement`, so the statement is told apart by its
// shape.
const declaresVariables = (statement: Statement): statement is VariableStatement => 'declarationList' in statement;

const onNativeEngine = process.env.PERF_CHECK_TEST_NATIVE === '1';
const skip = !onNativeEngine && 'runs with PERF_CHECK_TEST_NATIVE=1';
const nativeFixture = onNativeEngine ? await import('../native-fixture.js') : undefined;

test('standalone reliability files need no native program for canonical paths', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-standalone-native-');
  fs.writeFileSync(path.join(directory, 'index.js'), 'try { risky(); } catch (error) {}');
  const result = analyzeNative({
    project: [],
    standaloneScope: [directory],
    analyzers: [{ pillar: 'reliability', analyzeFile: () => [] }],
  });
  assert.ok(!result.fallback);
  assert.equal(result.standaloneCoverage?.checked, 1);
  assert.deepEqual(
    result.findings.map(({ ruleId }) => ruleId),
    ['swallowed-error'],
  );
});

const reduceSource = [
  'type Row = { id: string };',
  'export function byId(rows: Row[]) {',
  '  return rows.reduce<Record<string, Row>>((index, row) => ({ ...index, [row.id]: row }), {});',
  '}',
].join('\n');

test('a typed reduce spread file is analysed on the native engine', { skip }, () => {
  assert.ok(nativeFixture);
  const findings = nativeFixture.lint(reduceSource, {});
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [['reduce-copy-accumulator', 3]],
  );
});

test('getIndexInfosOfType returns key type, value type and readonly flag', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-native-index-infos-');
  const file = path.join(directory, 'index.ts');
  fs.writeFileSync(file, 'export declare const byId: { readonly [id: string]: number };\n');
  const capturedInfos: ReturnType<CheckerAdapter['getIndexInfosOfType']>[] = [];
  const original = compiler.loadSyntax();
  let typeFlags = original.TypeFlags;
  const probe: SourceAnalyzer = {
    pillar: 'performance',
    analyzeFile(program: ProgramAdapter, sourceFile: SourceFile) {
      typeFlags = compiler.loadSyntax().TypeFlags;
      const checker = program.getTypeChecker();
      const [statement] = sourceFile.statements;
      assert.ok(declaresVariables(statement));
      const name = statement.declarationList.declarations[0].name;
      capturedInfos.push(checker.getIndexInfosOfType(checker.getTypeAtLocation(name)));
      return [];
    },
  };
  const result = analyzeNative({ files: [file], analyzers: [probe] });
  assert.equal(compiler.loadSyntax(), original);
  assert.deepEqual(('skippedFiles' in result ? result.skippedFiles : undefined) ?? [], []);
  const [infos] = capturedInfos;
  assert.ok(infos);
  assert.equal(infos.length, 1);
  assert.ok(infos[0].keyType.flags & typeFlags.String);
  assert.ok(infos[0].type.flags & typeFlags.Number);
  assert.equal(infos[0].isReadonly, true);
});

test('native analyzer failures are scoped to their pillar or excluded from completed files', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-native-coverage-');
  const file = path.join(directory, 'index.ts');
  fs.writeFileSync(file, 'export const item = 1;');
  const analyzers: SourceAnalyzer[] = [
    { pillar: 'performance', analyzeFile: () => [] },
    {
      pillar: 'reliability',
      analyzeFile() {
        throw new Error('analyzer failed');
      },
    },
  ];
  const separate: AnalyzerSkips = {};
  const shared = analyzeNative({ files: [file], analyzers, analyzerSkips: separate });
  assert.ok(!shared.fallback);
  assert.equal(shared.scannedFiles, 1);
  assert.equal(shared.skippedFiles, undefined);
  assert.equal(separate.reliability?.[0].reason, 'analyzer failed');
  assert.equal(separate.performance, undefined);
  const single = analyzeNative({ files: [file], analyzers });
  assert.ok(!single.fallback);
  assert.equal(single.scannedFiles, 0);
  assert.equal(single.skippedFiles?.length, 1);
});

test('native missing-base JSX projects preserve JSX and respect the shared batch budget', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-native-batches-');
  const project = path.join(directory, 'tsconfig.json');
  fs.writeFileSync(project, JSON.stringify({ extends: '@missing/base', files: ['one.tsx', 'two.tsx'] }));
  for (const file of ['one.tsx', 'two.tsx'])
    fs.writeFileSync(path.join(directory, file), 'export const view = <div />;');
  const original = process.env.LOADWISE_BATCH_SOURCE_BYTES;
  process.env.LOADWISE_BATCH_SOURCE_BYTES = '1';
  context.after(() => {
    if (original === undefined) delete process.env.LOADWISE_BATCH_SOURCE_BYTES;
    else process.env.LOADWISE_BATCH_SOURCE_BYTES = original;
  });
  const jsx: unknown[] = [];
  const probe: SourceAnalyzer = {
    pillar: 'performance',
    analyzeFile(program) {
      jsx.push(program.getCompilerOptions().jsx);
      return [];
    },
  };
  const result = analyzeNative({ project, analyzers: [probe] });
  assert.ok(!result.fallback);
  assert.equal(result.scannedFiles, 2);
  assert.equal(result.batchedConfigs?.[0].batches, 2);
  assert.deepEqual(jsx, [ts.JsxEmit.Preserve, ts.JsxEmit.Preserve]);
});
