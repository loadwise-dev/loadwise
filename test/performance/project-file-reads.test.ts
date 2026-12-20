import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import ts from 'typescript';
import { checkCode } from '../../lib/performance/cli/cli-scan.js';
import { describePolicy } from '../../lib/performance/parallel/worker-policy.js';
import { cacheFileStats } from '../../lib/performance/probe-caches.js';
import {
  accessibilityAnalyzer,
  analyzeCliSources,
  analyzeSources,
  performanceAnalyzers,
  preReadSources,
  reliabilityAnalyzers,
} from '../../lib/performance/projects.js';
import {
  excludedBy,
  sourceSweepFiles,
  unscannedJavaScript,
} from '../../lib/performance/analysis/unscanned-javascript.js';

test('a file loaded by several configs is read from disk once per run', (context) => {
  const root = tempDirectory(context, 'loadwise-reads-');
  const compilerOptions = { target: 'ES2022', module: 'NodeNext', skipLibCheck: true, types: [] };
  const files = {
    'shared.ts':
      'export declare const pool: {query(sql: string): Promise<void>};\n' +
      'export async function load(ids: number[]) { for (const id of ids) await pool.query(String(id)); }',
    'first.ts': "import {load} from './shared.js'; export const first = load;",
    'second.ts': "import {load} from './shared.js'; export const second = load;",
    'first.json': JSON.stringify({ compilerOptions, files: ['first.ts'] }),
    'second.json': JSON.stringify({ compilerOptions, files: ['second.ts'] }),
  };
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(root, name), content);
  const shared = path.join(root, 'shared.ts');
  const readFile = ts.sys.readFile;
  let sharedReads = 0;
  ts.sys.readFile = (filename, encoding) => {
    if (path.resolve(filename) === shared) sharedReads += 1;
    return readFile(filename, encoding);
  };
  context.after(() => (ts.sys.readFile = readFile));

  const result = analyzeSources({
    project: [path.join(root, 'first.json'), path.join(root, 'second.json')],
    files: [],
  });

  assert.equal(sharedReads, 1);
  assert.equal(result.scannedFiles, 2);
});

test('one observed stat answers both file probes with TypeScript semantics in either order', (context) => {
  const root = tempDirectory(context, 'loadwise-file-stats-');
  const source = path.join(root, 'source.ts');
  const empty = path.join(root, 'empty.ts');
  fs.writeFileSync(source, 'const label = "é";');
  fs.writeFileSync(empty, '');
  const files = [source, empty, root, path.join(root, 'missing.ts'), path.join(root, 'invalid\0path.ts')];
  const expected = files.map((file) => ({
    file,
    exists: ts.sys.fileExists(file),
    bytes: ts.sys.getFileSize?.(file) ?? 0,
  }));
  const probes = cacheFileStats();
  const stats = context.mock.method(fs, 'statSync');
  for (const { file, exists, bytes } of expected) {
    assert.equal(probes.sizeOf(file), bytes);
    assert.equal(probes.fileExists(file), exists);
    assert.equal(probes.sizeOf(file), bytes);
  }
  assert.deepEqual(
    stats.mock.calls.map(({ arguments: [file] }) => file),
    files,
  );
});

test('prewarmed root sizes retain empty files and retry missing paths on demand', async (context) => {
  const root = tempDirectory(context, 'loadwise-root-stats-');
  const empty = path.join(root, 'empty.ts');
  const missing = path.join(root, 'late.ts');
  fs.writeFileSync(empty, '');
  const probes = cacheFileStats();
  await probes.prewarm(new Set([empty, missing, root]));
  const contents = 'export const label = "é";';
  fs.writeFileSync(missing, contents);
  const stats = context.mock.method(fs, 'statSync');
  assert.equal(probes.fileExists(empty), true);
  assert.equal(probes.sizeOf(empty), 0);
  assert.equal(probes.sizeOf(missing), Buffer.byteLength(contents));
  assert.equal(probes.fileExists(root), false);
  assert.deepEqual(
    stats.mock.calls.map(({ arguments: [file] }) => file),
    [missing, root],
  );
});

test('file probes follow file links and count bytes at the target', (context) => {
  const root = tempDirectory(context, 'loadwise-file-link-');
  const source = path.join(root, 'source.ts');
  const link = path.join(root, 'link.ts');
  const contents = 'const label = "é";';
  fs.writeFileSync(source, contents);
  try {
    fs.symlinkSync(source, link, 'file');
  } catch {
    context.skip('this machine does not allow creating a file link');
    return;
  }
  const probes = cacheFileStats();
  assert.equal(probes.fileExists(link), true);
  assert.equal(probes.sizeOf(link), Buffer.byteLength(contents));
});

test('the Go planner skips bulk reads and sizes each root once per single or shared scan', async (context) => {
  const root = tempDirectory(context, 'loadwise-go-planning-');
  const project = path.join(root, 'tsconfig.json');
  const source = path.join(root, 'source.ts');
  fs.writeFileSync(project, JSON.stringify({ files: ['source.ts'] }));
  fs.writeFileSync(source, '');
  for (const name of ['LOADWISE_ENGINE', 'LOADWISE_ENGINE_BINARY', 'LOADWISE_CONCURRENCY']) {
    const previous = process.env[name];
    context.after(() => {
      if (previous === undefined) delete process.env[name];
      else process.env[name] = previous;
    });
  }
  // Stop at the engine boundary so this test needs no installed binary.
  process.env.LOADWISE_ENGINE_BINARY = path.join(root, 'missing-engine');
  process.env.LOADWISE_CONCURRENCY = 'auto';
  const reads = context.mock.method(fs.promises, 'readFile');
  const stats = context.mock.method(fs, 'statSync');
  const sizes = () =>
    stats.mock.calls.flatMap(({ arguments: [file], result }) =>
      path.resolve(String(file)) === source ? [Number(result?.size)] : [],
    );

  await assert.rejects(checkCode(['--engine', 'go', '-p', project]), /needs the Go engine binary/);
  assert.deepEqual(sizes(), [0]);
  const updated = 'export const label = "é";';
  fs.writeFileSync(source, updated);
  await assert.rejects(checkCode(['--with', 'rel', '-p', project]), /needs the Go engine binary/);
  assert.deepEqual(sizes(), [0, Buffer.byteLength(updated)]);
  stats.mock.resetCalls();
  await assert.rejects(checkCode([source]), /needs the Go engine binary/);
  assert.deepEqual(sizes(), [Buffer.byteLength(updated)]);
  assert.equal(
    reads.mock.calls.some(({ arguments: [file] }) => path.resolve(String(file)) === source),
    false,
  );
});

test('the Go planner bounds concurrent root stats and preserves config order across overlapping projects', async (context) => {
  const root = tempDirectory(context, 'loadwise-root-order-');
  const files = Array.from({ length: 1024 }, (_, index) => `input-${index}.ts`);
  const project = ['first.json', 'second.json'].map((name) => path.join(root, name));
  const overlap = [files[0]];
  const compilerOptions = { allowJs: true, types: [] };
  fs.writeFileSync(project[0], JSON.stringify({ compilerOptions, files }));
  fs.writeFileSync(project[1], JSON.stringify({ compilerOptions, files: overlap }));
  const previous = process.env.LOADWISE_ENGINE;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE;
    else process.env.LOADWISE_ENGINE = previous;
  });
  process.env.LOADWISE_ENGINE = 'go';
  // Simulate regular files without writing a thousand fixtures. Reject them at the scope filter
  // so no source file or engine binary is needed.
  const regular = fs.statSync(project[0]);
  let active = 0;
  let peak = 0;
  const stats = context.mock.method(fs.promises, 'stat', async () => {
    active++;
    peak = Math.max(peak, active);
    await new Promise<void>((resolve) => setImmediate(resolve));
    active--;
    return regular;
  });
  const visited: string[] = [];
  const options = {
    project,
    files: [],
    policy: describePolicy({}, { settingsDirectory: root }),
    onlyFiles(file: string) {
      visited.push(path.basename(file));
      return false;
    },
  };
  const sharedAnalyzers = [...reliabilityAnalyzers, accessibilityAnalyzer];
  for (const analyzers of [performanceAnalyzers, [accessibilityAnalyzer], sharedAnalyzers]) {
    peak = 0;
    visited.length = 0;
    stats.mock.resetCalls();
    await analyzeCliSources({ ...options, analyzers });
    assert.ok(peak > 1 && peak < files.length);
    assert.equal(stats.mock.callCount(), files.length);
    assert.deepEqual(visited, [...files, ...overlap]);
  }

  stats.mock.resetCalls();
  fs.writeFileSync(project[0], JSON.stringify({ compilerOptions: { unknownOption: true }, files }));
  await assert.rejects(
    analyzeCliSources({ ...options, analyzers: sharedAnalyzers }),
    /Unknown compiler option 'unknownOption'/,
  );
  assert.equal(stats.mock.callCount(), 0);
});

test('scoped pre-read omits unchanged roots while the compiler still resolves imported declarations', async (context) => {
  const root = tempDirectory(context, 'loadwise-scoped-reads-');
  const project = path.join(root, 'tsconfig.json');
  const changed = path.join(root, 'changed.ts');
  const dependency = path.join(root, 'dependency.ts');
  const unrelated = path.join(root, 'unrelated.ts');
  fs.writeFileSync(
    project,
    JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] },
      files: ['changed.ts', 'dependency.ts', 'unrelated.ts'],
    }),
  );
  fs.writeFileSync(changed, "import { status } from './dependency.js'; export const result = status;");
  fs.writeFileSync(dependency, "export const status = 'from dependency';");
  fs.writeFileSync(unrelated, 'export const unrelated = 123;');
  const options = { project, files: [], onlyFiles: (file: string) => path.resolve(file) === changed };
  const unfiltered = await preReadSources({ project });
  assert.equal(unfiltered.size, 3);

  const preRead = await preReadSources(options);
  assert.deepEqual(
    [...preRead.keys()].map((filename) => path.basename(filename)),
    ['changed.ts'],
  );
  const explicit = await preReadSources({ ...options, files: [changed, dependency] });
  assert.deepEqual(
    [...explicit.keys()].map((filename) => path.basename(filename)),
    ['changed.ts'],
  );

  const readFile = ts.sys.readFile;
  const reads = new Map<string, number>();
  ts.sys.readFile = (filename, encoding) => {
    const resolved = path.resolve(filename);
    reads.set(resolved, (reads.get(resolved) ?? 0) + 1);
    return readFile(filename, encoding);
  };
  context.after(() => (ts.sys.readFile = readFile));
  const result = analyzeSources({
    ...options,
    preRead,
    analyzers: [
      {
        pillar: 'performance',
        analyzeFile(program, source) {
          const statement = source.statements[1];
          assert.ok(ts.isVariableStatement(statement));
          const checker = program.getTypeChecker();
          const initializer = statement.declarationList.declarations[0].initializer;
          assert.ok(initializer);
          assert.equal(checker.typeToString(checker.getTypeAtLocation(initializer)), '"from dependency"');
          return [];
        },
      },
    ],
  });
  assert.equal(result.scannedFiles, 1);
  assert.equal(reads.get(changed), undefined);
  assert.equal(reads.get(dependency), 1);
  assert.equal(reads.get(unrelated), undefined);
});

test('an uninstalled base config does not hide TSX dependencies of JSX roots', (context) => {
  const root = tempDirectory(context, 'loadwise-inherited-jsx-');
  const project = path.join(root, 'tsconfig.json');
  const component = path.join(root, 'panel.tsx');
  fs.writeFileSync(
    project,
    JSON.stringify({ extends: '@example/tsconfig/web.json', compilerOptions: { types: [] }, files: ['entry.tsx'] }),
  );
  fs.writeFileSync(path.join(root, 'entry.tsx'), "import { Panel } from './barrel'; export const page = <Panel />;");
  fs.writeFileSync(path.join(root, 'barrel.ts'), "export { default as Panel } from './panel';");
  fs.writeFileSync(component, 'export default function Panel() { return <main>Panel</main>; }');
  let componentLoaded = false;
  let jsxSetting: ts.JsxEmit | undefined;
  const result = analyzeSources({
    project,
    files: [],
    analyzers: [
      {
        pillar: 'accessibility',
        analyzeFile(program) {
          componentLoaded =
            program.getSourceFiles?.().some(({ fileName }) => path.resolve(fileName) === component) === true;
          jsxSetting = program.getCompilerOptions().jsx;
          return [];
        },
      },
    ],
  });
  assert.equal(componentLoaded, true);
  assert.equal(jsxSetting, ts.JsxEmit.Preserve);
  assert.equal(result.scannedFiles, 1);
});

test('left-out JavaScript applies inherited exclusions with one directory walk', (context) => {
  const root = tempDirectory(context, 'loadwise-javascript-listing-');
  const project = path.join(root, 'tsconfig.json');
  fs.writeFileSync(project, JSON.stringify({ extends: './base.json', include: ['src/**/*.ts'] }));
  fs.writeFileSync(path.join(root, 'base.json'), JSON.stringify({ exclude: ['ignored/**/*'] }));
  fs.mkdirSync(path.join(root, 'ignored'));
  fs.mkdirSync(path.join(root, 'src'));
  for (const extension of ['.js', '.jsx', '.cjs', '.mjs', '.d.ts']) {
    fs.writeFileSync(path.join(root, 'src', 'entry' + extension), '');
    fs.writeFileSync(path.join(root, 'ignored', 'entry' + extension), '');
  }

  const readDirectory = ts.sys.readDirectory;
  let projectListings = 0;
  ts.sys.readDirectory = (directory, ...args) => {
    if (path.resolve(directory) === root) projectListings += 1;
    return readDirectory(directory, ...args);
  };
  context.after(() => (ts.sys.readDirectory = readDirectory));

  const excluded = excludedBy(project);
  for (const extension of ['.js', '.jsx', '.cjs', '.mjs']) {
    assert.equal(excluded(path.join(root, 'src', 'entry' + extension)), false);
    assert.equal(excluded(path.join(root, 'ignored', 'entry' + extension)), true);
  }
  assert.equal(projectListings, 1);
});

test('a filtered JS fallback skips config globs and shares the folder listing only within its scan', (context) => {
  const root = tempDirectory(context, 'loadwise-sweep-reads-');
  const config = path.join(root, 'tsconfig.json');
  fs.writeFileSync(config, JSON.stringify({ exclude: ['ignored.js'] }));
  fs.writeFileSync(path.join(root, 'source.ts'), '');
  fs.writeFileSync(path.join(root, 'script.js'), '');
  fs.writeFileSync(path.join(root, 'ignored.js'), '');
  const scopes = new Map([[root, { configs: [config], checksLeftOut: true }]]);
  const roots = new Set([root]);
  const filesIn = sourceSweepFiles(scopes, roots);
  const read = context.mock.method(ts.sys, 'readDirectory');
  const filtered = unscannedJavaScript(
    scopes,
    () => false,
    (file) => file.endsWith('.ts'),
    filesIn,
  );
  assert.deepEqual(filtered.files, []);
  assert.equal(read.mock.callCount(), 0);
  const first = filesIn(root);
  fs.writeFileSync(path.join(root, 'later.js'), '');
  assert.equal(filesIn(root), first);
  assert.equal(first.includes('later.js'), false);
  const fresh = unscannedJavaScript(scopes, () => false, undefined, sourceSweepFiles(scopes, roots));
  assert.deepEqual(
    fresh.files,
    ['later.js', 'script.js'].map((file) => path.join(root, file)),
  );
  assert.equal(read.mock.callCount(), 1);
});
