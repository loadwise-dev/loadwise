import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { tempDirectory, tempProject } from '../../shared/temp-project.js';
import assert from 'node:assert/strict';
import type { Node, SourceFile } from 'typescript';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import type { PerformancePolicy } from '../../../lib/performance/types/performance-policy.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { ts, withSyntax } from '../../../lib/performance/engine/compiler.js';
import { forEachSourceCandidate } from '../../../lib/performance/engine/native-checker.js';
import { executable, requireNative } from '../../../lib/performance/engine/native-runtime.js';
import nativeSyntax from '../../../lib/performance/engine/native-syntax.js';
import { validateParallelReads } from '../../../lib/performance/query-loops/parallel-reads.js';
import { loopNames } from '../../../lib/performance/site-fixes/service-loop-ast.js';
import { packageRoot } from '../../../lib/shared/package-root.js';
import { withNativeFixture } from '../native-fixture.js';

const root = packageRoot;
const bin = path.join(root, 'dist/bin/loadwise.js');
const [major, minor] = process.versions.node.split('.').map(Number);
let skip = major < 22 || (major === 22 && minor < 13) ? 'native requires Node 22.13+' : false;
try {
  if (!skip) executable();
} catch {
  skip = 'optional native compiler is absent';
}

const bindingSource = `for (const [first, , { nested: [value = 1, ...remaining] }] of records) {
    const { key: renamed, options: { ready = false }, ...properties } = first;
    const [, last] = remaining;
  }`;

function verifyLoopBindingNames(file: SourceFile): void {
  const [loop] = file.statements;
  assert.ok(ts.isForOfStatement(loop) && ts.isVariableDeclarationList(loop.initializer));
  const names = loopNames(loop.initializer.declarations[0].name, loop.statement);
  assert.deepEqual([...names], ['first', 'value', 'remaining', 'renamed', 'ready', 'properties', 'last']);
}

test('service-loop edit names cover nested bindings, defaults, rest and holes in bundled syntax', () => {
  verifyLoopBindingNames(ts.createSourceFile('bindings.ts', bindingSource, ts.ScriptTarget.Latest, true));
});

test('service-loop edit names cover nested bindings, defaults, rest and holes in native syntax', { skip }, () => {
  withNativeFixture('bindings.ts', { 'bindings.ts': bindingSource }, (_program, file) => verifyLoopBindingNames(file));
});

test('array binding holes preserve per-item and invariant JSON checks on both engines', { skip }, (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"files":["rows.cjs"]}',
    'rows.cjs': [
      'exports.changed = (rows, expected) => rows.filter(([, value]) =>',
      '  JSON.stringify(value) !==',
      '  JSON.stringify(expected));',
    ].join('\n'),
  });
  for (const engine of ['native', 'js']) {
    const scan = spawnSync(process.execPath, [bin, 'perf', '--engine', engine, '--json'], {
      cwd: directory,
      encoding: 'utf8',
    });
    assert.equal(scan.status, 1, scan.stderr);
    const report: { findings: Finding[]; skippedFiles?: unknown[] } = JSON.parse(scan.stdout);
    assert.deepEqual(report.skippedFiles ?? [], []);
    const findings = report.findings.filter((finding) => finding.ruleId === 'json-stringify-in-loop');
    assert.deepEqual(
      findings.map((finding) => finding.line),
      [3],
      engine,
    );
  }
});

test('perf on the default and native engines scans a Vue-only project without falling back', { skip }, (context) => {
  const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
  for (const tsconfig of [
    { compilerOptions: { strict: true }, include: ['src'] },
    { compilerOptions: { strict: true, allowJs: true }, include: ['src'] },
    { compilerOptions: { strict: true }, files: [] },
  ]) {
    const directory = tempDirectory(context, 'loadwise-native-vue-');
    fs.mkdirSync(path.join(directory, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(directory, 'package.json'),
      JSON.stringify({ name: 'vueonly', dependencies: { vue: '^3.4.0' } }),
    );
    fs.writeFileSync(path.join(directory, 'tsconfig.json'), JSON.stringify(tsconfig));
    fs.writeFileSync(
      path.join(directory, 'src', 'App.vue'),
      '<template>\n  <ul><li v-for="item in items">{{ item }}</li></ul>\n</template>\n<script setup>\nconst items = [1, 2];\n</script>\n',
    );
    for (const args of [
      ['perf', '--json'],
      ['perf', '--engine', 'native', '--json'],
    ]) {
      const scan = spawnSync(process.execPath, [bin, ...args], { cwd: directory, encoding: 'utf8' });
      assert.equal(scan.status, 1, scan.stderr);
      assert.doesNotMatch(scan.stderr, /cannot load this project/i);
      const report: { findings: Finding[] } = JSON.parse(scan.stdout);
      assert.ok(report.findings.some((finding) => finding.ruleId === 'vue-v-for-missing-key'));
    }
  }
});

// Nodes of the native SDK carry the index of their slot in the encoded syntax tree.
function nativeIndexOf(node: Node): number {
  assert.ok('index' in node && typeof node.index === 'number');
  return node.index;
}

test('native candidate walk visits the same syntax nodes in compiler order', { skip }, () => {
  const { SyntaxKind } = requireNative('typescript/ast');
  const { API } = requireNative('typescript/sync');
  const kinds = new Set([
    SyntaxKind.CallExpression,
    SyntaxKind.NewExpression,
    SyntaxKind.ReturnStatement,
    SyntaxKind.TaggedTemplateExpression,
    SyntaxKind.BinaryExpression,
  ]);
  const cases = {
    'component.tsx': `@decorate(factory())
      class Widget {
        render(view = new View(init())) {
          const item = view?.read?.(key());
          return <Pane prop={item ?? fallback()}>{items.map(row => <span>{row.value = read()}</span>)}</Pane>;
        }
      }`,
    'example.js': `/** @param {import('./schema').Item} item
      * @example calculate(fn(), new View()); value = 1;
      */
      function run(item) { return item?.refresh?.(prepare(item)) ?? new Result(); }
      /** @type {typeof import('./metadata')} */
      const metadata = getMetadata();`,
    'unicode.ts': 'const label = "مرحبا 🌍"; items[lookup(label)] = build(new Item(label));',
  };
  const api = new API({ tsserverPath: executable() });
  try {
    for (const [name, contents] of Object.entries(cases)) {
      const retained = api.createSourceFile(name, contents);
      try {
        const indexed: number[] = [];
        const recursive: number[] = [];
        forEachSourceCandidate(retained.sourceFile, (node: Node) => indexed.push(nativeIndexOf(node)));
        function visit(node: Node) {
          if (kinds.has(node.kind)) recursive.push(nativeIndexOf(node));
          node.forEachChild(visit);
        }
        visit(retained.sourceFile);
        assert.ok(recursive.length > 0, name);
        assert.deepEqual(indexed, recursive, name);
      } finally {
        retained.dispose();
      }
    }
  } finally {
    api.close();
  }
});

test('native frontend and phase 5 dispatch visits only the selected syntax in compiler order', { skip }, () => {
  const { API } = requireNative('typescript/sync');
  const { SyntaxKind } = requireNative('typescript/ast');
  const frontendAndPhase5Kinds = new Set([
    SyntaxKind.ImportDeclaration,
    SyntaxKind.CallExpression,
    SyntaxKind.JsxOpeningElement,
    SyntaxKind.JsxSelfClosingElement,
    SyntaxKind.ClassDeclaration,
    SyntaxKind.FunctionDeclaration,
    SyntaxKind.ArrowFunction,
    SyntaxKind.FunctionExpression,
    SyntaxKind.MethodDeclaration,
    SyntaxKind.ForStatement,
    SyntaxKind.ForOfStatement,
    SyntaxKind.ForInStatement,
    SyntaxKind.WhileStatement,
  ]);
  const sources = {
    'view.tsx': 'import { Cafe } from "./cafe"; export function Page() { return <Cafe data={{now: getTime()}} />; }',
    'worker.ts': 'export async function run(rows: string[]) { for (const row of rows) send(JSON.stringify(row)); }',
  };
  const api = new API({ tsserverPath: executable() });
  try {
    for (const [file, text] of Object.entries(sources)) {
      const retained = api.createSourceFile(file, text);
      try {
        const expected: number[] = [];
        let recursiveVisits = 0;
        function visit(node: Node): void {
          recursiveVisits++;
          if (frontendAndPhase5Kinds.has(node.kind)) expected.push(nativeIndexOf(node));
          node.forEachChild(visit);
        }
        visit(retained.sourceFile);
        const dispatched: number[] = [];
        forEachSourceCandidate(
          retained.sourceFile,
          () => {},
          (node) => dispatched.push(nativeIndexOf(node)),
        );
        assert.ok(dispatched.length < recursiveVisits, file);
        assert.deepEqual(dispatched, expected, file);
      } finally {
        retained.dispose();
      }
    }
  } finally {
    api.close();
  }
});

const viewSource = `import { useEffect } from 'react';
export function Page() {
  useEffect(() => { window.addEventListener('keydown', () => {}); }, []);
  useEffect(() => { setInterval(() => {}, 100); }, []);
  return <main />;
}`;
const workerSource = `import { fetchUser, fetchPosts } from '@app/reads';
export async function render(rows: string[], id: string) {
  const user = await fetchUser(id);
  const posts = await fetchPosts(id);
  const matched = rows.filter(row => JSON.stringify(row) !== JSON.stringify(posts));
  return [user, matched.filter(row => JSON.stringify(row) !== JSON.stringify(user))];
}`;
const nativeDependencies = {
  'node_modules/react/index.d.ts': 'export function useEffect(handle: () => void, deps: unknown[]): void;',
  'node_modules/@app/reads/index.d.ts': [
    'export function fetchUser(id: string): Promise<string>;',
    'export function fetchPosts(id: string): Promise<string>;',
  ].join('\n'),
};

type ScanRoute = 'indexed' | 'split' | 'recursive';

function measureNativeScan(file: string, text: string, route: ScanRoute, policy?: PerformancePolicy) {
  return withNativeFixture(
    file,
    { ...nativeDependencies, [file]: text },
    (adapter, source) => {
      let visits = 0;
      let fullFileCandidates = 0;
      let usedCandidates = false;
      const syntax: typeof nativeSyntax = {
        ...nativeSyntax,
        forEachChild(node, visit) {
          if (node.getSourceFile() === source) visits++;
          return nativeSyntax.forEachChild(node, visit);
        },
      };
      const program: ProgramAdapter = {
        ...adapter,
        forEachSourceCandidate:
          route !== 'recursive'
            ? (file, core, full) => {
                usedCandidates = true;
                adapter.forEachSourceCandidate?.(
                  file,
                  (node) => {
                    visits++;
                    core(node);
                  },
                  full &&
                    ((node) => {
                      visits++;
                      fullFileCandidates++;
                      full(node);
                    }),
                );
              }
            : undefined,
      };
      // A visitor supplied by the caller uses a core candidate pass and the separate full-file walks.
      const splitVisitor: ProgramAdapter['forEachSourceCandidate'] = (file, visit) =>
        program.forEachSourceCandidate?.(file, visit);
      const start = performance.now();
      const findings = withSyntax(syntax, () =>
        analyzeFile(program, source, policy, route === 'split' ? splitVisitor : undefined),
      );
      const elapsedMs = performance.now() - start;
      return {
        findings,
        elapsedMs,
        visits,
        materialized: source.nodes.filter(Boolean).length,
        fullFileCandidates,
        usedCandidates,
      };
    },
    ['es2022', 'dom'],
  );
}

test('native full-file dispatch preserves ordered findings and leaves control routes intact', { skip }, (context) => {
  const parallelReads = validateParallelReads([{ from: '@app/reads', exports: ['fetchUser', 'fetchPosts'] }]);
  const cases = [
    { file: 'view.tsx', text: viewSource, rule: 'react-missing-cleanup', expected: 2, dispatch: true },
    { file: 'worker.ts', text: workerSource, rule: 'json-stringify-in-loop', expected: 2, dispatch: true },
    {
      file: 'worker.ts',
      text: workerSource,
      rule: 'known-reads-awaited-serially',
      expected: 1,
      dispatch: false,
      policy: { parallelReads },
    },
    { file: 'view.test.tsx', text: viewSource, rule: 'react-missing-cleanup', expected: 0, dispatch: false },
  ];
  for (const { file, text, rule, expected, dispatch, policy } of cases) {
    const indexed = measureNativeScan(file, text, 'indexed', policy);
    const recursive = measureNativeScan(file, text, 'recursive', policy);
    assert.deepEqual(indexed.findings, recursive.findings, file);
    assert.equal(indexed.findings.filter(({ ruleId }) => ruleId === rule).length, expected, file);
    assert.equal(indexed.fullFileCandidates > 0, dispatch, file);
    assert.equal(indexed.usedCandidates, !policy, file);
    if (!dispatch) continue;
    const split = measureNativeScan(file, text, 'split', policy);
    assert.deepEqual(indexed.findings, split.findings, file);
    for (const [route, sample] of [
      ['indexed', indexed],
      ['split', split],
      ['recursive', recursive],
    ] as const) {
      context.diagnostic(
        `${file} ${route}: ${sample.visits} visits, ${sample.materialized} materialized, ${sample.elapsedMs.toFixed(2)} ms`,
      );
    }
    assert.ok(indexed.visits < recursive.visits, file);
    assert.ok(indexed.materialized <= recursive.materialized, file);
    assert.ok(indexed.visits < split.visits, file);
    assert.ok(indexed.materialized <= split.materialized, file);
  }
});

test(
  'native compiler passes the shared filesystem, pooling, PostgreSQL, Prisma and collection rule fixtures',
  { skip },
  () => {
    const suites = [
      'request/node-fs',
      'datastores/pooling',
      'datastores/postgres',
      'datastores/pg-integrity',
      'orm/prisma',
      'orm/prisma-integrity',
      'query-loops/dependent-writes',
      'orm/drizzle',
      'orm/orm-queries',
      'async/awaits',
      'query-loops/parallel-reads',
      'collections/sort-extreme',
      'collections/collections',
    ].map((name) => path.join(import.meta.dirname, '..', name + '.test.js'));
    const env: NodeJS.ProcessEnv = { ...process.env, PERF_CHECK_TEST_NATIVE: '1' };
    delete env.NODE_TEST_CONTEXT;
    // The excluded test instruments TS5 watch-program reuse. Native runs are one-shot.
    const result = spawnSync(
      process.execPath,
      [
        '--test',
        '--test-concurrency=1',
        '--test-reporter=tap',
        '--test-skip-pattern=a rebuilt program checks writes again',
        ...suites,
      ],
      {
        cwd: root,
        encoding: 'utf8',
        env,
      },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /# pass [1-9]\d*/);
  },
);

test('native CLI covers clean and flagged files, overlapping configs, and invalid inputs', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-native-test-');
  const inputs = {
    'flag.ts':
      'export function check(keys: string[], payload: string) { const ids: string[] = JSON.parse(payload); return keys.map(key => ids.includes(key)); }',
    'clean.ts': 'export const message = "ok";',
    'types.d.ts': 'export declare const label: string;',
    'bad.ts': 'export const broken = ;',
    'one.json': '{"compilerOptions":{"target":"ES2022"},"files":["flag.ts"]}',
    'two.json': '{"compilerOptions":{"target":"ES2022"},"files":["flag.ts","clean.ts","types.d.ts"]}',
    'tsconfig.json': '{"files":[],"references":[{"path":"./one.json"},{"path":"./two.json"}]}',
    'removed.json': '{"compilerOptions":{"moduleResolution":"classic"},"files":["flag.ts"]}',
  };
  for (const [name, contents] of Object.entries(inputs)) fs.writeFileSync(path.join(directory, name), contents);
  const run = (args: readonly string[]) =>
    spawnSync(process.execPath, [bin, 'perf', ...args, '--json'], { cwd: directory, encoding: 'utf8' });
  const native = run(['--native', '-p', '.']);
  assert.equal(native.status, 1, native.stderr);
  const { engine, ...nativeReport } = JSON.parse(native.stdout);
  const { engine: defaultEngine, ...defaultReport } = JSON.parse(run(['-p', '.']).stdout);
  assert.equal(engine, 'native');
  assert.equal(defaultEngine, 'js');
  assert.deepEqual(nativeReport, defaultReport);
  assert.equal(nativeReport.scannedFiles, 2);
  assert.equal(nativeReport.findings.length, 1);
  assert.equal(run(['--native', 'clean.ts']).status, 0);
  assert.equal(run(['--native', 'flag.ts']).status, 1);
  for (const args of [['bad.ts'], ['missing.ts'], ['-p', 'removed.json'], ['-p', 'missing.json']]) {
    const result = run(['--native', ...args]);
    assert.equal(result.status, 2, result.stdout);
    assert.ok(result.stderr.trim());
  }
});

test(
  'native CLI attaches the same site fixes as the JS compiler, including builders that reuse rule helpers',
  { skip },
  (context) => {
    const directory = tempDirectory(context, 'loadwise-native-fix-');
    const inputs = {
      'serial.ts': [
        'declare function first(): Promise<number>;',
        'declare function second(): Promise<number>;',
        'export async function load() {',
        '  const [left, right] = [await first(), await second()];',
        "  const response = await fetch('https://example.test/data');",
        '  return [left, right, response];',
        '}',
      ].join('\n'),
      'tsconfig.json': '{"compilerOptions":{"target":"ES2022","lib":["ES2022","DOM"]},"files":["serial.ts"]}',
    };
    for (const [name, contents] of Object.entries(inputs)) fs.writeFileSync(path.join(directory, name), contents);
    const run = (checker: string, args: readonly string[]) =>
      spawnSync(process.execPath, [bin, checker, ...args, '--json'], { cwd: directory, encoding: 'utf8' });
    const fixedRules = ['perf', 'rel'].flatMap((checker) => {
      const { engine, ...nativeReport } = JSON.parse(run(checker, ['--native', '-p', '.']).stdout);
      const { engine: defaultEngine, ...defaultReport } = JSON.parse(run(checker, ['-p', '.']).stdout);
      assert.equal(engine, 'native');
      assert.equal(defaultEngine, 'js');
      assert.deepEqual(nativeReport, defaultReport);
      return nativeReport.findings.filter((finding: Finding) => finding.fix).map((finding: Finding) => finding.ruleId);
    });
    assert.deepEqual(fixedRules.sort(), ['http-call-without-timeout', 'serial-awaits-in-literal']);
  },
);

test('a missing `types` entry is noted on stderr instead of aborting the native scan', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-native-types-');
  const compilerOptions = { types: ['vitest/globals'], module: 'commonjs', target: 'es2022' };
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), JSON.stringify({ compilerOptions, include: ['index.ts'] }));
  fs.writeFileSync(path.join(directory, 'index.ts'), 'export const answer = 42;\n');
  const result = spawnSync(process.execPath, [bin, 'perf', '--engine', 'native', '-p', 'tsconfig.json', '--json'], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /Note: type libraries not installed \(vitest\/globals\)/);
  assert.equal(JSON.parse(result.stdout).scannedFiles, 1);
});

test(
  'native CLI reports mutable crash listener files and Angular templates like the JS engine',
  { skip },
  (context) => {
    const directory = tempDirectory(context, 'loadwise-native-parity-');
    const inputs = {
      'tsconfig.json': JSON.stringify({
        compilerOptions: {
          target: 'es2022',
          module: 'commonjs',
          strict: true,
          experimentalDecorators: true,
          types: [],
        },
        include: ['src'],
      }),
      'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
      'src/node.d.ts': 'declare const process: { on(event: string, listener: (error: unknown) => void): void };',
      'src/handler.ts': [
        'let onCrash = (error: unknown) => { console.error(error); };',
        "process.on('uncaughtException', onCrash);",
        'export async function run(work: () => Promise<void>) { try { await work(); } catch {} }',
      ].join('\n'),
      'src/widget.ts': [
        "import { Component } from '@angular/core';",
        "@Component({ selector: 'app-widget', templateUrl: './widget.html' })",
        'export class Widget {}',
      ].join('\n'),
      'src/widget.html': '<li *ngFor="let item of items">{{ item }}</li>',
    };
    for (const [name, contents] of Object.entries(inputs)) {
      const file = path.join(directory, name);
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, contents);
    }

    function scan(checker: string, engine: string) {
      const result = spawnSync(process.execPath, [bin, checker, '-p', '.', '--engine', engine, '--json'], {
        cwd: directory,
        encoding: 'utf8',
      });
      assert.equal(result.status, 1, result.stderr);
      const report: { findings: Finding[]; skippedFiles?: unknown[] } = JSON.parse(result.stdout);
      assert.deepEqual(report.skippedFiles ?? [], [], checker);
      return report.findings.map(({ ruleId, file, line }) => ({ ruleId, file: file && path.basename(file), line }));
    }

    for (const [checker, expected] of [
      ['rel', { ruleId: 'swallowed-error', file: 'handler.ts', line: 3 }],
      ['perf', { ruleId: 'angular-ngfor-missing-trackby', file: 'widget.ts', line: 2 }],
    ] as const) {
      const native = scan(checker, 'native');
      assert.deepEqual(native, scan(checker, 'js'), checker);
      assert.ok(
        native.some(
          ({ ruleId, file, line }) => ruleId === expected.ruleId && file === expected.file && line === expected.line,
        ),
        JSON.stringify(native),
      );
    }
  },
);
