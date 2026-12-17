import assert from 'node:assert/strict';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { lint, withProgram } from '../helpers.js';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import { findSourceFile } from '../../types/source-files.js';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { rootRelativePath } from '../../../lib/performance/request/node-fs-context.js';
import { reviewFirstOptInConfig } from '../../shared/show-review-first.js';

test('root-relative paths follow changes to the working directory', (context) => {
  const directory = tempDirectory(context);
  const nested = path.join(directory, 'scripts');
  fs.mkdirSync(nested);
  const source = path.join(nested, 'file.ts');
  const cwd = context.mock.method(process, 'cwd', () => directory);
  assert.equal(rootRelativePath(source), 'scripts/file.ts');
  cwd.mock.mockImplementation(() => nested);
  assert.equal(rootRelativePath(source), 'file.ts');
});

function fsLines(source: string) {
  return lint(source)
    .filter((diagnostic) => diagnostic.ruleId === 'node-sync-fs-in-async')
    .map((diagnostic) => diagnostic.line);
}

test('native symbol batches preserve unresolved identifiers and aliases across chunk boundaries', () => {
  const calls = Array.from({ length: 520 }, (_, index) =>
    [0, 255, 256, 511, 519].includes(index) ? 'read("fixture");' : 'unresolved();',
  );
  const source = ['import { readFileSync as read } from "node:fs";', 'async function load() {', ...calls, '}'].join(
    '\n',
  );
  assert.deepEqual(fsLines(source), [3, 258, 259, 514, 522]);
});

test('identifies genuine filesystem imports and reports each blocking call once', () => {
  const source = [
    "import * as disk from 'node:fs';",
    "import fileSystem from 'fs';",
    "import { readFileSync as load } from 'fs';",
    "import nodeFs = require('node:fs');",
    "import { default as system } from 'node:fs';",
    'async function processFile(path: string) {',
    '  load(path);',
    '  disk.statSync(path);',
    "  fileSystem['writeFileSync'](path, 'content');",
    '  nodeFs.readFileSync(path);',
    '  system.statSync(path);',
    '}',
  ].join('\n');
  assert.deepEqual(fsLines(source), [7, 8, 9, 10, 11]);
});

test('limits diagnostics to async execution and ignores same-named user code', () => {
  const source = [
    "import * as disk from 'fs';",
    "import { readFileSync as load } from 'node:fs';",
    "import { readFileSync as elsewhere } from './virtual';",
    'disk.readFileSync("startup");',
    'async function processFile() {',
    '  const other = { readFileSync() {} };',
    '  other.readFileSync(); elsewhere("memory");',
    '  async function shadow(load: Function) { load("memory"); }',
    '  function deferred() { disk.readFileSync("later"); }',
    '  const deferredArrow = () => load("later");',
    '  class Later { field = disk.readFileSync("later"); }',
    '  await disk.promises.readFile("async");',
    '  (() => disk.readFileSync("now"))();',
    '  (function* () { disk.readFileSync("later"); })();',
    '}',
    'class Worker { async run() { load("now"); } }',
  ].join('\n');
  assert.deepEqual(fsLines(source), [13, 16]);
});

test('resolves CommonJS constants and rejects shadowed require or mutable bindings', () => {
  const source = [
    "const disk = require('fs');",
    "const { readFileSync: load } = require('node:fs');",
    "let changeable = require('fs'); changeable = { statSync() {} };",
    'async function run() {',
    "  require('node:fs').statSync('now');",
    "  disk.readFileSync('now');",
    "  load('now');",
    "  changeable.statSync('unverified');",
    '}',
    'async function local(require: (name: string) => any) {',
    "  const disk = require('fs');",
    "  const { readFileSync: load } = require('fs');",
    "  disk.statSync('memory'); load('memory');",
    '}',
  ].join('\n');
  assert.deepEqual(fsLines(source), [5, 6, 7]);
});

test('identifies blocking compression, password derivation, key generation and child processes on async paths', () => {
  const findings = lint(
    [
      "import { gzipSync as compress } from 'node:zlib';",
      "import * as crypto from 'crypto';",
      "const { spawnSync: runChild } = require('child_process');",
      'async function serve(input: string) {',
      '  compress(input);',
      "  crypto.scryptSync(input, 'salt', 32);",
      "  crypto.generateKeyPairSync('ed25519');",
      "  runChild('worker');",
      "  (() => require('node:zlib').brotliDecompressSync(input))();",
      '}',
    ].join('\n'),
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['node-sync-compression-in-async', 5],
      ['node-sync-crypto-in-async', 6],
      ['node-sync-crypto-in-async', 7],
      ['node-sync-process-in-async', 8],
      ['node-sync-compression-in-async', 9],
    ],
  );
});

test('a sync crypto hash in a plain request handler is reported once', () => {
  const findings = lint(
    [
      "import crypto from 'node:crypto';",
      'declare const app: { post(path: string, handler: (req: { body: { password: string } }, res: { json(body: unknown): void }) => void): void };',
      "app.post('/login', (req, res) => {",
      "  const hash = crypto.pbkdf2Sync(req.body.password, 'salt', 100000, 64, 'sha512');",
      '  res.json({ ok: hash.length > 0 });',
      '});',
    ].join('\n'),
  ).filter(({ ruleId }) => ['node-sync-crypto-in-async', 'password-hash-sync-in-async'].includes(ruleId));
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [['node-sync-crypto-in-async', 4]],
  );
  assert.match(findings[0].message, /on every request to this handler\. Make the handler async\./);
});

test('skips startup, asynchronous equivalents, deferred calls and lookalikes across built-ins', () => {
  assert.deepEqual(
    lint(`
    import compression from 'node:zlib';
    import crypto from 'node:crypto';
    import processes from 'node:child_process';
    compression.gzipSync('startup');
    async function run() {
      compression.gzip('value', () => {});
      crypto.scrypt('input', 'salt', 32, () => {});
      processes.spawn('worker');
      const later = () => processes.execSync('later');
      const local = { gzipSync() {} };
      local.gzipSync();
      crypto.gzipSync();
      compression.pbkdf2Sync();
    }
  `),
    [],
  );
});

function classifiedCalls(source: string) {
  return lint(source)
    .filter((finding: Finding) => finding.ruleId.startsWith('node-sync-'))
    .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]);
}

test('local CLI exit and positive debug branches reduce priority without suppressing ordinary request I/O', () => {
  const source = [
    "import {readFileSync as read} from 'node:fs';",
    "async function main() { read('out'); process.exit(0); }",
    'void main();',
    "export async function report() { if (process.env.REPORT_DEBUG_DIR) read('snapshot'); else read('normal'); }",
    "async function handler() { read('response'); process.exit(1); }",
    'server.on("request",handler); handler();',
  ].join('\n');
  assert.deepEqual(classifiedCalls(source), [
    [2, true],
    [4, true],
    [4, false],
    [5, false],
  ]);
});

test('only one-off work in a private process entry point gets startup context', () => {
  const source = [
    "import { readFileSync as read } from 'node:fs';",
    'async function bootstrap() {',
    "  read('config');",
    '  for (const file of paths) read(file);',
    "  server.on('request', async () => read('per-request'));",
    '}',
    'void bootstrap().catch(() => { process.exitCode = 1; });',
    "async function shared() { read('runtime'); }",
    'if (require.main === module) shared();',
    "server.on('request', shared);",
    "async function main() { read('options'); }",
    'if (module === require.main) { main(); }',
    "export async function exported() { read('runtime'); }",
    'exported().catch(() => process.exit(1));',
    "async function ordinary() { read('work'); }",
    'ordinary().catch(reportError);',
    "async function launch() { void startOtherWork(); read('while-running'); }",
    'if (require.main === module) launch();',
    "async function handoff() { void (async () => read('callback'))(); }",
    'if (require.main === module) handoff();',
  ].join('\n');
  assert.deepEqual(classifiedCalls(source), [
    [3, true],
    [4, false],
    [5, false],
    [8, false],
    [11, true],
    [13, false],
    [15, false],
    [17, false],
    [19, false],
  ]);
});

test('one-off fixture work gets context only in direct nonconcurrent unit-test registrations', () => {
  const source = [
    "import { readFileSync as read } from 'node:fs';",
    "import { it as check, beforeAll, describe } from 'vitest';",
    "import nodeTest from 'node:test';",
    "const { test: unit } = require('node:test');",
    "import { test as browserTest } from '@playwright/test';",
    "check('fixture', async () => { read('fixture'); });",
    "beforeAll(async () => { read('suite config'); });",
    "nodeTest('fixture', async () => read('fixture'));",
    "unit('fixtures', async () => { for (const file of paths) read(file); });",
    "unit('concurrent', { concurrency: true }, async () => read('shared'));",
    "browserTest('browser', async () => read('download'));",
    "check('handler', async () => { server.on('request', async () => read('request')); });",
    "describe.concurrent('group', () => { check('case', async () => read('shared')); });",
    "function local(check: Function) { check('name', async () => read('custom')); }",
    "const defaultTest = require('node:test');",
    "defaultTest('fixture', async () => read('setup'));",
    "check('parallel work', async () => { await Promise.all([startWorker(), read('input')]); });",
    "nodeTest({ concurrency: true }, async () => read('shared'));",
    "nodeTest(options, async () => read('unknown'));",
    "describe({ concurrency: true }, () => { nodeTest('nested', async () => read('shared')); });",
    "describe.concurrent.each(cases)('group', () => { check('case', async () => read('shared')); });",
  ].join('\n');
  assert.deepEqual(classifiedCalls(source), [
    [6, true],
    [7, true],
    [8, true],
    [9, false],
    [10, false],
    [11, false],
    [12, false],
    [13, false],
    [14, false],
    [16, true],
    [17, false],
    [18, false],
    [19, false],
    [20, false],
    [21, false],
  ]);
});

test('reports blocking fs work in multer diskStorage callbacks and the helpers they call', () => {
  const multer = {
    'node_modules/@types/multer/index.d.ts': `
      type Callback = (error: Error | null, value: string) => void;
      export interface DiskStorageOptions {
        destination?: string | ((request: unknown, file: unknown, callback: Callback) => void);
        filename?: (request: unknown, file: unknown, callback: Callback) => void;
      }
      export function diskStorage(options: DiskStorageOptions): unknown;`,
  };
  const source = [
    "import { mkdirSync, existsSync } from 'node:fs';",
    "import { diskStorage } from 'multer';",
    "mkdirSync('uploads', { recursive: true });",
    'function uploadDirectory(): string {',
    "  mkdirSync('uploads', { recursive: true });",
    "  return 'uploads';",
    '}',
    "function plainName(): string { return 'file'; }",
    'export const storage = diskStorage({',
    '  destination: (_request, _file, callback) => callback(null, uploadDirectory()),',
    "  filename: (_request, _file, callback) => callback(null, existsSync('x') ? plainName() : 'y'),",
    '});',
    "export const fixed = diskStorage({ destination: 'uploads' });",
  ].join('\n');
  const findings = lint(source, multer).filter((diagnostic) => diagnostic.ruleId === 'node-sync-fs-in-async');
  assert.deepEqual(
    findings.map((diagnostic) => diagnostic.line),
    [10, 11],
  );
  assert.match(
    findings[0].message,
    /`uploadDirectory\(\)` runs fs\.mkdirSync inside the multer `destination` callback/,
  );
});

function fsFindings(source: string) {
  return lint(source).filter((diagnostic) => diagnostic.ruleId === 'node-sync-fs-in-async');
}

function pathFsFindings(fileName: string, source: string, ruleId = 'node-sync-fs-in-async') {
  return withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) => {
    const sourceFile = findSourceFile(program, (candidate) => candidate.fileName.endsWith(fileName));
    return analyzeFile(program, sourceFile).filter((diagnostic) => diagnostic.ruleId === ruleId);
  });
}

test(
  'only direct nonrepeated work in a dedicated Lambda handler gets invocation context',
  { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' },
  () => {
    const reason = (body: string, fileName = 'src/compress-lambda.handler.ts') => {
      const source = "import { gzipSync } from 'node:zlib';\n" + body;
      const findings = pathFsFindings(fileName, source, 'node-sync-compression-in-async');
      assert.equal(findings.length, 1);
      return findings[0].contextualReason;
    };
    const entry = 'export const handler = async (input: string) => { return gzipSync(input); };';
    assert.match(reason(entry) ?? '', /Lambda handler/);
    assert.match(
      reason('export async function handler(input: string) { return gzipSync(input); }', 'src/lambda/handler.ts') ?? '',
      /Lambda handler/,
    );
    assert.equal(reason(entry, 'src/request.handler.ts'), undefined);
    assert.equal(reason(entry.replace('handler', 'helper')), undefined);
    assert.equal(
      reason(entry.replace('input: string', 'req, res').replace('gzipSync(input)', 'gzipSync(req.body)')),
      undefined,
    );
    assert.equal(reason(entry.replace('export ', '')), undefined);
    assert.equal(reason(entry + '\napp.post("/", handler);'), undefined);
    assert.equal(reason(entry.replace('return', 'void processNext(); return')), undefined);
    assert.equal(
      reason(entry.replace('return gzipSync(input)', 'for (const chunk of chunks) gzipSync(chunk)')),
      undefined,
    );
    assert.equal(reason(entry.replace('gzipSync(input)', 'Promise.all([fetch(url), gzipSync(input)])')), undefined);
  },
);

test('sync file calls while configuring the Nest application are contextual', () => {
  const source = [
    "import { existsSync } from 'node:fs';",
    'interface NestExpressApplication { use(handler: unknown): void }',
    'export async function configureExpress(app: NestExpressApplication) {',
    "  if (existsSync('web')) app.use(1);",
    '}',
  ].join('\n');
  assert.ok(fsFindings(source)[0].contextualReason);
});

test('a per-request function named like a one-off task is still reported', () => {
  const source = [
    "import { readFileSync } from 'node:fs';",
    'export async function exportReport(request: { id: string }) {',
    "  return readFileSync(process.env.REPORT_DIR + '/' + request.id);",
    '}',
  ].join('\n');
  assert.equal(fsFindings(source)[0].contextualReason, undefined);
});

test('a sync read in a per-request handler stays at default level', () => {
  const source = [
    "import { readFileSync } from 'node:fs';",
    'export async function renderCertificate(documentId: string) {',
    "  return readFileSync('logo.png');",
    '}',
  ].join('\n');
  assert.equal(fsFindings(source)[0].contextualReason, undefined);
});

// The native fixture only analyzes main.ts, so a path-dependent context can only be checked on the
// JS engine.
test(
  'a sync call in a loop inside a release script is contextual',
  { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' },
  () => {
    const source = [
      "import { existsSync } from 'node:fs';",
      'export async function processPackages(paths: string[]) {',
      '  for (const path of paths) {',
      '    if (existsSync(path)) continue;',
      '  }',
      '}',
    ].join('\n');
    const [finding] = pathFsFindings('packages/release-notes-generator/src/process.ts', source);
    assert.ok(finding.contextualReason);
  },
);

test(
  'a route handler in a file named like a one-off task stays at default level',
  { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' },
  () => {
    const controller = [
      "import { readFileSync } from 'node:fs';",
      "import { Controller, Get } from '@nestjs/common';",
      "@Controller('export')",
      'export class ExportController {',
      '  @Get()',
      "  download() { return readFileSync('template.html', 'utf8'); }",
      '}',
    ].join('\n');
    const [routed] = pathFsFindings('src/export/export.controller.ts', controller);
    assert.equal(routed.contextualReason, undefined);
    const task = [
      "import { readFileSync } from 'node:fs';",
      "export async function run() { return readFileSync('template.html', 'utf8'); }",
    ].join('\n');
    assert.ok(pathFsFindings('src/export/export.controller.ts', task)[0].contextualReason);
  },
);

const projectHandler = [
  "import { readFileSync } from 'node:fs';",
  'export async function handle() {',
  "  await fetch('https://a.test/x');",
  "  return readFileSync('logo.png');",
  '}',
].join('\n');

function scanProject(directory: string, file: string, content = projectHandler) {
  fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"private":true}');
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] },
      include: ['src', 'scripts'],
    }),
  );
  fs.writeFileSync(path.join(directory, file), content);
  // The rules are hidden by default; the test is about how their path context is classified.
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
  return ['perf', 'rel'].flatMap((checker) => {
    const run = spawnSync(process.execPath, [bin, checker, file, '--json', '--include-contextual'], {
      cwd: directory,
      encoding: 'utf8',
      timeout: 120000,
    });
    return JSON.parse(run.stdout).findings;
  });
}

test('a project that itself sits under a folder named scripts or tools keeps request-path findings at default level', (context) => {
  const root = tempDirectory(context, 'loadwise-root-path-');
  const request = scanProject(path.join(root, 'scripts', 'tools', 'app'), 'src/handler.ts');
  assert.deepEqual(request.map((finding: Finding) => finding.ruleId).sort(), [
    'http-call-without-timeout',
    'node-sync-fs-in-async',
  ]);
  assert.deepEqual(
    request.map((finding: Finding) => finding.contextualReason),
    request.map(() => undefined),
  );
  const script = scanProject(path.join(root, 'app'), 'scripts/job.ts');
  assert.ok(script.length > 0 && script.every((finding: Finding) => finding.contextualReason));
});

test('a project nested under a test folder of a larger git repository keeps request-path findings at default level', (context) => {
  const root = tempDirectory(context, 'loadwise-nested-repo-');
  fs.mkdirSync(path.join(root, '.git'));
  const request = scanProject(path.join(root, 'test', 'app'), 'src/handler.ts');
  assert.equal(request.length, 2);
  assert.ok(request.every((finding: Finding) => finding.contextualReason === undefined));
});

test('sequential sync process calls in a one-off CLI build script stay contextual even inside a loop', (context) => {
  const root = tempDirectory(context, 'loadwise-cli-loop-');
  const source = [
    "import { execSync } from 'node:child_process';",
    'async function main() {',
    "  for (const target of ['a', 'b']) execSync(`pnpm build ${target}`);",
    '}',
    'void main();',
  ].join('\n');
  const findings = scanProject(path.join(root, 'app'), 'scripts/build.ts', source).filter(
    (finding: Finding) => finding.ruleId === 'node-sync-process-in-async',
  );
  assert.ok(findings.length > 0 && findings.every((finding: Finding) => finding.contextualReason));
});
