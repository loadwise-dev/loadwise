import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { lint, withProgram } from '../../performance/helpers.js';
import { assignFindingIds } from '../../../lib/performance/cli/finding-ids.js';
import { sortByImpactWithinFiles } from '../../../lib/shared/reporting/impact-levels.js';
import { hotPathLabel, hotPathOrder } from '../../../lib/shared/analysis/hot-path.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../temp-project.js';

const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
const lookupRule = 'array-repeated-find';
const findLoop = 'rows.map((row) => items.find((item) => item.id === row.id))';
const rankOf = (findings: Finding[]) =>
  findings.filter((finding: Finding) => finding.ruleId === lookupRule).map((finding: Finding) => finding.hotPath);

// Loaded on use: the native run selects its own compiler before anything binds the TypeScript one.
function lintAs(fileName: string, source: string) {
  return withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) => {
    const target = path.normalize(packagePath('test/performance/virtual-project', fileName));
    const sourceFile = program.getSourceFiles?.().find((candidate) => path.normalize(candidate.fileName) === target);
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile);
  });
}

test('a finding inside a request handler ranks as request', () => {
  const source = `export function list(req, res, rows: {id: string}[], items: {id: string}[]) {\n  res.json(${findLoop});\n}`;
  assert.deepEqual(rankOf(lint(source, {})), [{ rank: 'request', reason: 'inside a request handler' }]);
});

test('a project function called from a request handler ranks as request, and an unreferenced one as unknown', () => {
  const service = `export function link(rows: {id: string}[], items: {id: string}[]) {\n  return ${findLoop};\n}`;
  const route = "import { link } from './main.js';\nexport function list(req, res) {\n  res.json(link([], []));\n}";
  assert.deepEqual(rankOf(lint(service, { 'route.ts': route })), [
    { rank: 'request', reason: 'called from a request handler' },
  ]);
  assert.equal(rankOf(lint(service, {}))[0]?.rank, 'unknown');
});

test('overlapping projects match caller names once per scan and rerank edited callers', async (context) => {
  const service = `export function link(rows: {id: string}[], items: {id: string}[]) { return ${findLoop}; }`;
  const caller = 'export function list(req, res) { res.json(link([], [])); }';
  const source = `${service}\n${caller}`;
  const config = JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] },
    files: ['main.ts'],
  });
  const root = tempProject(context, { 'main.ts': source, 'first.json': config, 'second.json': config });
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;
  const project = ['first.json', 'second.json'].map((file) => path.join(root, file));
  const matches = context.mock.method(RegExp.prototype, Symbol.matchAll);
  const scanFindings = () => {
    const result = scan({ project, files: [] });
    assert.ok('findings' in result);
    return result.findings;
  };
  const original = scanFindings();
  assert.deepEqual(rankOf(original), [{ rank: 'request', reason: 'called from a request handler' }]);
  assert.equal(matches.mock.calls.filter(({ arguments: [text] }) => text === source).length, 1);

  assert.deepEqual(scanFindings(), original);
  assert.equal(matches.mock.calls.filter(({ arguments: [text] }) => text === source).length, 2);

  fs.writeFileSync(path.join(root, 'main.ts'), service);
  const edited = scanFindings();
  assert.equal(rankOf(edited)[0]?.rank, 'unknown');
  assert.equal(matches.mock.calls.filter(({ arguments: [text] }) => text === service).length, 1);
  const lookupId = (findings: Finding[]) =>
    assignFindingIds(findings, root).find((finding) => finding.ruleId === lookupRule)?.id;
  assert.ok(lookupId(original));
  assert.equal(lookupId(edited), lookupId(original));
});

test('a decorated scheduled method ranks as background', () => {
  const source = `declare function Cron(expression: string): any;\nclass Report {\n  @Cron('0 * * * *')\n  run(rows: {id: string}[], items: {id: string}[]) {\n    return ${findLoop};\n  }\n}`;
  assert.equal(rankOf(lint(source, {}))[0]?.rank, 'background');
});

test('paths rank scripts below unknown and tests last', { skip: isNative }, () => {
  const source = `export function link(rows: {id: string}[], items: {id: string}[]) {\n  return ${findLoop};\n}`;
  assert.equal(rankOf(lintAs('scripts/link.ts', source))[0]?.rank, 'script');
  assert.equal(rankOf(lintAs('src/link.spec.ts', source))[0]?.rank, 'test');
  assert.equal(rankOf(lintAs('jobs/link.ts', source))[0]?.rank, 'background');
});

test('equal impact orders by rank and labels only informative ranks', () => {
  const at = (rank: string | undefined): Finding => ({
    file: 'a.ts',
    ruleId: 'rule',
    message: '',
    impactLevel: 'high',
    hotPath: rank ? { rank, reason: '' } : undefined,
  });
  const sorted = sortByImpactWithinFiles([at('test'), at('script'), at(undefined), at('background'), at('request')]);
  assert.deepEqual(
    sorted.map((finding) => finding.hotPath?.rank),
    ['request', 'background', undefined, 'script', 'test'],
  );
  assert.equal(hotPathLabel(at('request')), 'request path');
  assert.equal(hotPathLabel(at('unknown')), undefined);
  assert.equal(hotPathOrder(at('unknown')), hotPathOrder(at(undefined)));
});

test('the rank never changes a finding id', () => {
  const withRank: Finding[] = [
    { file: 'a.ts', line: 1, ruleId: 'rule', message: '', hotPath: { rank: 'request', reason: 'x' } },
  ];
  const withoutRank: Finding[] = [{ file: 'a.ts', line: 1, ruleId: 'rule', message: '' }];
  const root = path.resolve('.');
  assert.equal(assignFindingIds(withRank, root)[0]?.id, assignFindingIds(withoutRank, root)[0]?.id);
});
