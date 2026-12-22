import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import * as bundledTs from 'typescript';
import type { Node, SourceFile } from 'typescript';
import { lint, withProgram } from '../../performance/helpers.js';
import { withSyntax } from '../../../lib/shared/analysis/compiler.js';
import { hotPathOf } from '../../../lib/shared/analysis/hot-path-graph.js';
import { assignFindingIds } from '../../../lib/shared/reporting/declared-finding-ids.js';
import { sortByImpactWithinFiles } from '../../../lib/shared/reporting/impact-levels.js';
import { hotPathLabel, hotPathOrder } from '../../../lib/shared/reporting/hot-path.js';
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

test('a longer route through a shared caller cannot hide the shorter request path or its distance', () => {
  const source = `function link(rows: {id: string}[], items: {id: string}[]) { return ${findLoop}; }
    function detour() { return link([], []); }
    function shared() { detour(); return link([], []); }
    function service() { return shared(); }
    export function list(req, res) { res.json(service()); }`;
  assert.deepEqual(rankOf(lint(source, {})), [
    { rank: 'request', reason: 'reachable from a request handler in 3 calls' },
  ]);
});

test('an unchanged file reused by the next build is reranked when another file starts calling it', () => {
  const directory = packagePath('test/performance/virtual-project');
  const helpersFile = path.join(directory, 'helpers.ts');
  const routesFile = path.join(directory, 'routes.ts');
  const helpers = `export function load(rows: {id: string}[], items: {id: string}[]) {\n  return ${findLoop};\n}\n`;
  const options: bundledTs.CompilerOptions = {
    module: bundledTs.ModuleKind.ESNext,
    moduleResolution: bundledTs.ModuleResolutionKind.Bundler,
    noLib: true,
    types: [],
  };
  const host = bundledTs.createCompilerHost(options);
  // A watch build hands the next program the same SourceFile for a file whose text did not change.
  const parsed = new Map<string, SourceFile>();
  const build = (routes: string, oldProgram?: bundledTs.Program) => {
    const texts = new Map([
      [helpersFile, helpers],
      [routesFile, routes],
    ]);
    host.fileExists = (fileName) => texts.has(path.normalize(fileName));
    host.readFile = (fileName) => texts.get(path.normalize(fileName));
    host.getSourceFile = (fileName, languageVersion) => {
      const text = texts.get(path.normalize(fileName));
      if (text === undefined) return undefined;
      const key = `${path.normalize(fileName)}\0${text}`;
      const sourceFile = parsed.get(key) ?? bundledTs.createSourceFile(fileName, text, languageVersion, true);
      parsed.set(key, sourceFile);
      return sourceFile;
    };
    return bundledTs.createProgram([helpersFile, routesFile], options, host, oldProgram);
  };
  const uncalled = build('export {};\n');
  const shared = uncalled.getSourceFile(helpersFile);
  assert.ok(shared);
  const findLookup = (node: Node): Node | undefined =>
    bundledTs.isCallExpression(node) && node.getText(shared).startsWith('items.find')
      ? node
      : node.forEachChild(findLookup);
  const lookup = findLookup(shared);
  assert.ok(lookup);
  withSyntax(bundledTs, () => assert.equal(hotPathOf(lookup, uncalled).rank, 'unknown'));

  const called = build(
    "import { load } from './helpers.js';\nexport function list(req, res) {\n  res.json(load([], []));\n}\n",
    uncalled,
  );
  assert.equal(called.getSourceFile(helpersFile), shared);
  withSyntax(bundledTs, () =>
    assert.deepEqual(hotPathOf(lookup, called), { rank: 'request', reason: 'called from a request handler' }),
  );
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
  // Node's mock restore leaves a symbol-keyed method undefined, which would break `matchAll` for
  // every later test in this file, so the original is put back by hand.
  const matchAllDescriptor = Object.getOwnPropertyDescriptor(RegExp.prototype, Symbol.matchAll);
  const matches = context.mock.method(RegExp.prototype, Symbol.matchAll);
  context.after(() => {
    if (matchAllDescriptor) Object.defineProperty(RegExp.prototype, Symbol.matchAll, matchAllDescriptor);
  });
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
