import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import childProcess, { execFileSync, spawn, spawnSync } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import { describe, test, type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { Finding } from '../../lib/shared/types.js';
import type { FileMap } from '../types/project-files.js';
import { compareOpenApi } from '../../lib/performance/contracts/openapi.js';
import { checkContracts } from '../../lib/performance/contracts/cli.js';

interface ContractsReport {
  scannedFiles: number;
  findings: Finding[];
  incomplete?: true;
}

interface CheckReport {
  reliability: ContractsReport;
  security?: ContractsReport | null;
  _coverage?: Record<string, { status: string; reason?: string }>;
}

interface OrderRequestBody {
  content: Record<string, { schema: { type: string } }>;
  required?: boolean;
}

interface OpenApiOrderDocument {
  openapi: string;
  paths: Record<string, { post: { requestBody: { $ref: string } } }>;
  components: { requestBodies: { Order: OrderRequestBody } };
}

interface SwaggerOrderDocument {
  swagger: string;
  paths: Record<string, { parameters: { $ref: string }[]; post: { parameters?: { $ref: string }[] } }>;
  parameters: Record<string, { name: string; in: string; schema: { type: string }; required: boolean }>;
}

const parseCheckReport = (stdout: string): CheckReport => JSON.parse(stdout);

const BIN = path.join(import.meta.dirname, '..', '..', 'bin', 'loadwise.js');

function git(root: string, ...args: string[]) {
  execFileSync('git', args, { cwd: root, stdio: 'ignore' });
}

function write(root: string, name: string, text: string) {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
}

// A repository whose first commit holds `before`; `after` is then written to the working tree,
// uncommitted.
function repository(context: TestContext, before: FileMap, after: FileMap) {
  const root = tempDirectory(context, 'loadwise-contracts-');
  git(root, 'init', '-q');
  for (const [name, text] of Object.entries(before)) write(root, name, text);
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'old');
  for (const [name, text] of Object.entries(after)) write(root, name, text);
  return root;
}

function contracts(root: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [BIN, 'rel', 'contracts', '--changed-since', 'HEAD', '--json', ...args], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.ok(run.stdout, run.stderr);
  const report: ContractsReport = JSON.parse(run.stdout);
  return { code: run.status, stderr: run.stderr, report };
}

interface SpawnResult {
  status: number | null;
  stdout: string;
  stderr: string;
}

// The describe blocks below run their subtests concurrently, so they need a spawn that does not block
// the event loop.
function spawnAsync(
  file: string,
  args: string[],
  options: { cwd: string; env?: NodeJS.ProcessEnv; encoding?: BufferEncoding },
) {
  return new Promise<SpawnResult>((resolve, reject) => {
    const child = spawn(file, args, { cwd: options.cwd, env: options.env });
    let stdout = '';
    let stderr = '';
    child.stdout.setEncoding('utf8').on('data', (chunk: string) => (stdout += chunk));
    child.stderr.setEncoding('utf8').on('data', (chunk: string) => (stderr += chunk));
    child.on('error', reject);
    child.on('close', (status) => resolve({ status, stdout, stderr }));
  });
}

async function contractsAsync(root: string, ...args: string[]) {
  const run = await spawnAsync(
    process.execPath,
    [BIN, 'rel', 'contracts', '--changed-since', 'HEAD', '--json', ...args],
    {
      cwd: root,
    },
  );
  assert.ok(run.stdout, run.stderr);
  const report: ContractsReport = JSON.parse(run.stdout);
  return { code: run.status, stderr: run.stderr, report };
}

// Git runs by absolute path on Windows behind leading global options (`-c`/`-C` pairs and flags such as
// `--no-optional-locks`), so match by name and skip them.
function gitSubcommand(command: unknown, args: unknown): string[] | undefined {
  if (typeof command !== 'string' || !Array.isArray(args)) return undefined;
  if (
    path
      .basename(command)
      .replace(/\.exe$/i, '')
      .toLowerCase() !== 'git'
  )
    return undefined;
  let start = 0;
  while (String(args[start]).startsWith('-')) start += args[start] === '-c' || args[start] === '-C' ? 2 : 1;
  return args.slice(start);
}

function withUnavailableBaseline(context: TestContext, files: string[], run: () => void): void {
  const originalSpawn = childProcess.spawnSync;
  const targets = new Set(files.map((file) => ':./' + file));
  const mock = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [command, args] = call;
    // Batched reads fail as a whole, so every base text goes through `git show`, where the targets fail.
    if (gitSubcommand(command, args)?.[0] === 'cat-file')
      return { pid: 0, output: [], stdout: Buffer.alloc(0), stderr: '', status: 128, signal: null };
    const [subcommand, revision] = gitSubcommand(command, args) ?? [];
    if (subcommand === 'show' && targets.has(revision.slice(revision.indexOf(':'))))
      return { pid: 0, output: [], stdout: '', stderr: 'baseline blob fixture unavailable', status: 128, signal: null };
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  try {
    run();
  } finally {
    mock.mock.restore();
    syncBuiltinESMExports();
  }
}

const ruleLines = ({ report }: { report: ContractsReport }) =>
  report.findings.map(({ ruleId, file }) => `${ruleId} ${file}`).sort();

test('tRPC contracts compare composed routes and only proven validator changes', (context) => {
  const entry = `
    import { initTRPC } from '@trpc/server';
    import { z } from 'zod';
    const t = initTRPC.create();
    const orders = t.router({
      get: t.procedure.input(z.literal('public')).query(() => null),
      old: t.procedure.query(() => null),
      uncertain: t.procedure.input(customValidator()).query(() => null),
    });
    export const appRouter = t.mergeRouters(t.router({ orders }), t.router({ ping: t.procedure.query(() => 'ok') }));
  `;
  const before = entry.replace("z.literal('public')", 'z.string()');
  const after = entry.replace('old: t.procedure', 'added: t.procedure');
  const root = repository(context, { 'router.ts': before }, { 'router.ts': after });
  const result = contracts(root);
  assert.equal(result.code, 1, result.stderr);
  assert.deepEqual(result.report.findings.map(({ ruleId }) => ruleId).sort(), [
    'api-removed-operation',
    'api-type-changed',
  ]);
  assert.match(result.report.findings[0].message + result.report.findings[1].message, /orders\.old/);
  assert.match(result.stderr, /orders\.uncertain.*unknown/);
});

test('tRPC and Protobuf report removed operations before and after staging file deletions', (context) => {
  const root = repository(
    context,
    {
      'router.ts':
        "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); " +
        'export const appRouter = t.router({ get: t.procedure.query(() => null) });',
      'service.proto': 'syntax = "proto3"; service Orders { rpc Get (Order) returns (Order); }',
    },
    {},
  );
  fs.unlinkSync(path.join(root, 'router.ts'));
  fs.unlinkSync(path.join(root, 'service.proto'));
  const beforeStaging = contracts(root);
  assert.equal(beforeStaging.code, 1, beforeStaging.stderr);
  assert.equal(beforeStaging.report.scannedFiles, 2);
  assert.deepEqual(ruleLines(beforeStaging), [
    'api-removed-operation router.ts',
    'api-removed-operation service.proto',
  ]);
  git(root, 'add', '-u');
  assert.deepEqual(contracts(root), beforeStaging);
});

test('malformed tRPC and Protobuf files report unavailable evidence without claiming missing operations', (context) => {
  const router =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); " +
    'export const appRouter = t.router({ get: t.procedure.query(() => null) });';
  const proto = 'syntax = "proto3"; service Orders { rpc Get (Order) returns (Order); }';
  const root = repository(
    context,
    { 'router.ts': router, 'service.proto': proto },
    {
      'router.ts': router.replace('{ get: t.procedure.query(() => null) });', '{'),
      'service.proto': proto.replace('rpc Get (Order) returns (Order); }', ''),
    },
  );
  const result = contracts(root);
  assert.equal(result.code, 2, result.stderr);
  assert.equal(result.report.incomplete, true);
  assert.deepEqual(result.report.findings, []);
  assert.match(result.stderr, /router\.ts:.*tRPC.*invalid syntax/);
  assert.match(result.stderr, /Skipped service\.proto: Unclosed block/);
});

test('Protobuf contracts compare field numbers and RPCs using revision-local imports', (context) => {
  const service = `syntax = "proto3"; package example; import "types.proto";
    service Orders { rpc Get (Order) returns (Order); rpc Delete (Order) returns (Order); }`;
  const before = 'syntax = "proto3"; package example; message Order { string id = 1; string old = 2; }';
  const after = 'syntax = "proto3"; package example; message Order { int32 id = 1; reserved 2; string added = 3; }';
  const root = repository(
    context,
    { 'service.proto': service, 'types.proto': before },
    { 'service.proto': service.replace('rpc Delete (Order) returns (Order);', ''), 'types.proto': after },
  );
  const result = contracts(root);
  assert.equal(result.code, 1, result.stderr);
  assert.deepEqual(ruleLines(result), ['api-removed-operation service.proto', 'api-type-changed types.proto']);
  fs.unlinkSync(path.join(root, 'types.proto'));
  const missing = contracts(root);
  assert.equal(missing.code, 2, missing.stderr);
  assert.equal(missing.report.incomplete, true);
  assert.match(missing.stderr, /types\.proto.*unavailable/);
  assert.deepEqual(ruleLines(missing), ['api-removed-operation service.proto']);
});

test('malformed Protobuf service members mark incomplete without inventing RPC removals', (context) => {
  const proto =
    'syntax = "proto3"; service Orders { ; option deprecated = true; rpc Get (Order) returns (Order) { option deprecated = true; } }';
  const unaffected = 'syntax = "proto3"; service Health { rpc Check (Status) returns (Status); }';
  const root = repository(
    context,
    { 'service.proto': proto, 'health.proto': unaffected },
    {
      'service.proto': proto.replace('rpc Get', 'rpcx Get'),
      'health.proto': unaffected.replace('rpc Check (Status) returns (Status);', ''),
    },
  );
  const result = contracts(root);
  assert.equal(result.code, 2, result.stderr);
  assert.equal(result.report.incomplete, true);
  assert.match(result.stderr, /service\.proto.*service member/i);
  assert.deepEqual(ruleLines(result), ['api-removed-operation health.proto']);
});

test('Protobuf preserves an RPC with the same qualified name moved to a new file', (context) => {
  const declaration = 'rpc Get (Order) returns (Order);';
  const root = repository(
    context,
    {
      'old.proto': `syntax = "proto3"; package shop; service Orders { ${declaration} rpc Delete (Order) returns (Order); }`,
    },
    {
      'moved.proto': `syntax = "proto3"; package shop; service Orders { ${declaration} }`,
      'other.proto': 'syntax = "proto3"; package other; service Orders { rpc Delete (Order) returns (Order); }',
    },
  );
  fs.unlinkSync(path.join(root, 'old.proto'));
  const result = contracts(root);
  assert.equal(result.code, 1, result.stderr);
  assert.deepEqual(ruleLines(result), ['api-removed-operation old.proto']);
  assert.match(result.report.findings[0].message, /shop\.Orders\.Delete/);
  git(root, 'add', '.');
  assert.deepEqual(contracts(root), result);
});

test('Protobuf recognizes RPC moves between existing files with and without file deletion', (context) => {
  const old =
    'package shop; service Orders { rpc Get (Order) returns (Order); rpc Delete (Order) returns (Order); } service Legacy { rpc Ping (Order) returns (Order); }';
  const survivor = 'package shop; service Bundle {}';
  const root = repository(
    context,
    { 'first.proto': old, 'second.proto': survivor },
    {
      'first.proto': 'package shop; service Legacy { rpc Ping (Order) returns (Order); }',
      'second.proto': survivor + ' service Orders { rpc Get (Order) returns (Order); }',
    },
  );
  const moved = contracts(root);
  assert.equal(moved.code, 1, moved.stderr);
  assert.deepEqual(ruleLines(moved), ['api-removed-operation first.proto']);
  assert.match(moved.report.findings[0].message, /shop\.Orders\.Delete/);

  fs.unlinkSync(path.join(root, 'first.proto'));
  const deleted = contracts(root);
  assert.equal(deleted.code, 1, deleted.stderr);
  assert.equal(deleted.report.findings.length, 2);
  assert.ok(deleted.report.findings.every(({ message }) => !message.includes('shop.Orders.Get')));
  assert.ok(deleted.report.findings.some(({ message }) => message.includes('shop.Legacy.Ping')));
});

test('an existing Protobuf identity in another edited tree does not prove a move', (context) => {
  const source = 'package shop; service Orders { rpc Get (Order) returns (Order); }';
  const root = repository(
    context,
    { 'one/orders.proto': source, 'two/orders.proto': source },
    { 'one/orders.proto': 'package shop; service Orders {}', 'two/orders.proto': source + '\n// unrelated edit' },
  );
  const report = checkContracts({ cwd: root, ref: 'HEAD' });
  assert.deepEqual(ruleLines({ report }), ['api-removed-operation one/orders.proto']);
});

test('Protobuf requires a unique move within the source directory', (context) => {
  const text = 'package shop; service Orders { rpc Get (Order) returns (Order); }';
  const empty = 'package shop; service Orders {}';
  const root = repository(context, { 'one/old.proto': text }, { 'one/old.proto': empty, 'two/new.proto': text });
  const report = () => checkContracts({ cwd: root, ref: 'HEAD' });
  assert.deepEqual(ruleLines({ report: report() }), ['api-removed-operation one/old.proto']);

  write(root, 'one/new.proto', text);
  assert.deepEqual(ruleLines({ report: report() }), []);
  write(root, 'one/another.proto', text);
  assert.deepEqual(ruleLines({ report: report() }), ['api-removed-operation one/old.proto']);
});

test('tRPC recognizes a uniquely matched moved router with revision-local imports', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const router =
    "import { t } from './factory'; export const appRouter = t.router({ get: t.procedure.query(() => null) });";
  const moved = router.replace('./factory', '../factory');
  const root = repository(context, { 'factory.ts': factory, 'router.ts': router }, { 'server/router.ts': moved });
  fs.unlinkSync(path.join(root, 'router.ts'));
  const result = contracts(root);
  assert.equal(result.code, 0, result.stderr);
  assert.deepEqual(result.report.findings, []);

  write(root, 'server/another.ts', moved);
  const ambiguous = contracts(root);
  assert.equal(ambiguous.code, 1, ambiguous.stderr);
  assert.deepEqual(ruleLines(ambiguous), ['api-removed-operation router.ts']);
});

test('tRPC recognizes a new router export in an existing destination but not a pre-existing export', (context) => {
  const router =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const api = t.router({ get: t.procedure.query(() => null) });";
  const destination = 'export const other = 1;';
  const moved = repository(
    context,
    { 'old.ts': router, 'existing.ts': destination },
    { 'existing.ts': destination + '\n' + router },
  );
  fs.unlinkSync(path.join(moved, 'old.ts'));
  assert.deepEqual(checkContracts({ cwd: moved, ref: 'HEAD' }).findings, []);

  const unrelated = repository(
    context,
    { 'old.ts': router, 'existing.ts': router },
    { 'existing.ts': router + '\n' + destination },
  );
  fs.unlinkSync(path.join(unrelated, 'old.ts'));
  const report = checkContracts({ cwd: unrelated, ref: 'HEAD' });
  assert.deepEqual(ruleLines({ report }), ['api-removed-operation old.ts']);
});

test('tRPC only treats a same-file export rename as unchanged when the full route contract matches', (context) => {
  const router =
    "import { initTRPC } from '@trpc/server'; import { z } from 'zod'; const t = initTRPC.create(); export const appRouter = t.router({ get: t.procedure.input(z.string()).query(() => null) });";
  const renamed = router.replace('appRouter', 'renamedRouter');
  const root = repository(context, { 'router.ts': router }, { 'router.ts': renamed });
  const result = contracts(root);
  assert.equal(result.code, 0, result.stderr);
  assert.deepEqual(result.report.findings, []);

  write(root, 'router.ts', renamed.replace('z.string()', 'z.string().min(3)'));
  const narrowed = contracts(root);
  assert.equal(narrowed.code, 1, narrowed.stderr);
  assert.deepEqual(ruleLines(narrowed), ['api-removed-operation router.ts']);
});

test('tRPC distinguishes unavailable router imports from unsupported input validators', (context) => {
  const t = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const entry =
    "import { t } from './factory'; import { orders } from './orders'; export const appRouter = t.router({ orders, old: t.procedure.query(() => null), uncertain: t.procedure.input(custom()).query(() => null) });";
  const orders =
    "import { t } from './factory'; export const orders = t.router({ get: t.procedure.query(() => null) });";
  const root = repository(
    context,
    { 'factory.ts': t, 'app.ts': entry, 'orders.ts': orders },
    { 'orders.ts': 'export const orders = {' },
  );
  const malformed = contracts(root);
  assert.equal(malformed.code, 2, malformed.stderr);
  assert.equal(malformed.report.incomplete, true);
  assert.match(malformed.stderr, /app\.ts:.*orders\.ts.*invalid syntax/);
  fs.unlinkSync(path.join(root, 'orders.ts'));
  write(root, 'app.ts', entry.replace('old: t.procedure.query(() => null), ', ''));
  const missing = contracts(root);
  assert.equal(missing.code, 2, missing.stderr);
  assert.equal(missing.report.incomplete, true);
  assert.match(missing.stderr, /app\.ts:.*orders.*unavailable/);
  assert.ok(
    missing.report.findings.some(({ file, message }) => file === 'app.ts' && message.includes('appRouter.old')),
  );
});

test('tRPC reports missing modules discovered only through a renamed export', (context) => {
  const before =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const appRouter = t.router({ get: t.procedure.query(() => null) });";
  const after = "import { create } from './missing'; export const renamedRouter = create({});";
  const root = repository(context, { 'api.ts': before }, { 'api.ts': after });
  const stderr = context.mock.method(console, 'error', () => {});
  const result = checkContracts({ cwd: root, ref: 'HEAD' });
  assert.equal(result.incomplete, true);
  assert.deepEqual(result.findings, []);
  assert.match(String(stderr.mock.calls[0].arguments[0]), /api\.ts:.*\.\/missing.*unavailable/);
});

test('tRPC compares roots written entirely with factory aliases', (context) => {
  const factory = String.raw`import { \u0069nitTRPC as initialize } from '@trpc/\u0073erver';
      const t = initialize.create(); export const make = t.router, proc = t.procedure;`;
  const before = "import { make, proc } from './factory'; export const api = make({ get: proc.query(() => null) });";
  const root = repository(
    context,
    { 'api.ts': before, 'factory.ts': factory },
    { 'api.ts': before.replace('get:', 'list:') },
  );
  const result = checkContracts({ cwd: root, ref: 'HEAD' });
  assert.deepEqual(ruleLines({ report: result }), ['api-removed-operation api.ts']);
});

test('ordinary TypeScript changes do not read unrelated working-tree source for tRPC discovery', (context) => {
  const root = repository(
    context,
    { 'changed.ts': 'export const before = 1;', 'unchanged.ts': 'export const stable = 1;' },
    { 'changed.ts': 'export const after = 2;' },
  );
  const reads = context.mock.method(fs, 'readFileSync');
  assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, undefined);
  assert.ok(!reads.mock.calls.some(({ arguments: [file] }) => file === path.join(root, 'unchanged.ts')));
});

test('plain marker text in baseline TypeScript does not trigger tRPC discovery', (context) => {
  const root = repository(
    context,
    { 'changed.ts': 'export const before = "@trpc/server";', 'untouched.ts': 'export const stable = 1;' },
    { 'changed.ts': 'export const after = 2;' },
  );
  const reads = context.mock.method(fs, 'readFileSync');
  assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, undefined);
  assert.ok(!reads.mock.calls.some(({ arguments: [file] }) => file === path.join(root, 'untouched.ts')));
});

test('tRPC discovery reuses the batched base text of an initializer instead of showing it again', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const router =
    "import { t } from './factory'; export const appRouter = t.router({ get: t.procedure.query(() => null), old: t.procedure.query(() => null) });";
  const root = repository(
    context,
    { 'factory.ts': factory, 'changed.ts': router },
    { 'changed.ts': router.replace(', old: t.procedure.query(() => null)', '') },
  );
  const shown: string[] = [];
  const batched: string[] = [];
  const originalSpawn = childProcess.spawnSync;
  const spawns = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [command, args, options] = call;
    const [subcommand, revision] = gitSubcommand(command, args) ?? [];
    if (subcommand === 'show') shown.push(String(revision));
    if (subcommand === 'cat-file') batched.push(String(options?.input));
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  let result: ReturnType<typeof checkContracts>;
  try {
    result = checkContracts({ cwd: root, ref: 'HEAD' });
  } finally {
    spawns.mock.restore();
    syncBuiltinESMExports();
  }
  assert.ok(
    batched.some((input) => input.includes(':./factory.ts')),
    'the initializer is read in a batch',
  );
  // A batched text lost on the way would leave the initializer unreadable and the comparison incomplete.
  assert.equal(result.incomplete, undefined);
  // The removed procedure is only found once the router's initializer resolves from the batched base text.
  assert.deepEqual(
    result.findings.map(({ ruleId }) => ruleId),
    ['api-removed-operation'],
  );
  assert.ok(
    batched.some((input) => input.includes(':./changed.ts')),
    'the changed file is still read at the base, in a batch',
  );
  assert.ok(!shown.some((object) => object.endsWith(':./factory.ts')), shown.join(', '));
});

test('unreadable unchanged baseline roots are incomplete when their dependencies change', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const root = repository(
    context,
    {
      'api.ts': "import { t } from './factory'; export const api = t.router({ get: t.procedure.query(() => null) });",
      'factory.ts': factory,
      'api.proto': 'import "types.proto"; service Orders { rpc Get (Order) returns (Order); }',
      'types.proto': 'message Order { string id = 1; }',
    },
    {
      'factory.ts': factory + '\n// changed',
      'types.proto': 'message Order { int32 id = 1; }',
    },
  );
  const stderr = context.mock.method(console, 'error', () => {});
  withUnavailableBaseline(context, ['api.ts', 'api.proto'], () => {
    assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true);
    const notices = stderr.mock.calls.map(({ arguments: [message] }) => String(message));
    assert.ok(notices.some((notice) => /api\.ts.*baseline.*unavailable/i.test(notice)));
    assert.ok(notices.some((notice) => /api\.proto.*baseline.*unavailable/i.test(notice)));
  });
});

test('an unreadable tRPC factory produces incomplete coverage even when neither router inventory can be built', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const entry = "import { t } from './factory'; export const api = t.router({ get: t.procedure.query(() => null) });";
  const root = repository(context, { 'factory.ts': factory, 'api.ts': entry }, { 'api.ts': entry + '\n// changed' });
  const file = path.join(root, 'factory.ts');
  const readFile = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...call: Parameters<typeof readFile>) => {
    if (call[0] === file) throw new Error('worktree fixture unavailable');
    return readFile(...call);
  });
  const stderr = context.mock.method(console, 'error', () => {});
  withUnavailableBaseline(context, ['factory.ts'], () => {
    const result = checkContracts({ cwd: root, ref: 'HEAD' });
    assert.equal(result.incomplete, true);
    assert.ok(
      stderr.mock.calls.some(({ arguments: [message] }) => /api\.ts.*factory.*unavailable/i.test(String(message))),
    );
  });
});

test('an unreadable unchanged worktree router marks its changed dependency comparison incomplete', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const api = "import { t } from './factory'; export const api = t.router({ get: t.procedure.query(() => null) });";
  const root = repository(
    context,
    { 'factory.ts': factory, 'api.ts': api },
    { 'factory.ts': factory + '\n// changed' },
  );
  const file = path.join(root, 'api.ts');
  const readFile = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...call: Parameters<typeof readFile>) => {
    if (call[0] === file) throw new Error('worktree fixture unavailable');
    return readFile(...call);
  });
  const stderr = context.mock.method(console, 'error', () => {});
  assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true);
  assert.ok(
    stderr.mock.calls.some(({ arguments: [message] }) => /api\.ts.*source.*unavailable/i.test(String(message))),
  );
});

test('a malformed tRPC factory is reported even when neither router inventory can be built', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = ;";
  const api = "import { t } from './factory'; export const api = t.router({ get: t.procedure.query(() => null) });";
  const root = repository(
    context,
    { 'factory.ts': factory, 'api.ts': api },
    { 'factory.ts': factory + '\n// changed' },
  );
  const stderr = context.mock.method(console, 'error', () => {});
  assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true);
  assert.ok(
    stderr.mock.calls.some(({ arguments: [message] }) => /api\.ts.*factory\.ts.*invalid syntax/i.test(String(message))),
  );
});

test('a malformed root with a provable imported tRPC factory marks comparison incomplete', (context) => {
  const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const api =
    "import { t } from './factory'; export const api = t.router({ get: t.procedure.query(() => null) }); const broken = ;";
  const root = repository(context, { 'factory.ts': factory, 'api.ts': api }, { 'api.ts': api + '\n// changed' });
  const stderr = context.mock.method(console, 'error', () => {});
  const result = checkContracts({ cwd: root, ref: 'HEAD' });
  assert.equal(result.incomplete, true);
  assert.deepEqual(result.findings, []);
  assert.ok(stderr.mock.calls.some(({ arguments: [message] }) => /api\.ts.*invalid syntax/i.test(String(message))));
});

test('an unrelated malformed helper call is not tRPC factory evidence', (context) => {
  const router =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const api = t.router({});";
  const config = "import { helper } from './helper'; export const value = helper();";
  const helper = 'export const helper = ;';
  const root = repository(
    context,
    { 'api.ts': router, 'config.ts': config, 'helper.ts': helper },
    { 'helper.ts': helper + '\n// changed' },
  );
  const result = checkContracts({ cwd: root, ref: 'HEAD' });
  assert.equal(result.incomplete, undefined);
  assert.deepEqual(result.findings, []);
});

test('an unreadable unchanged Protobuf worktree root marks dependency-only comparison incomplete', (context) => {
  const source = 'import "types.proto"; service Orders { rpc Get (Order) returns (Order); }';
  const root = repository(
    context,
    { 'api.proto': source, 'types.proto': 'message Order { string id = 1; }' },
    { 'types.proto': 'message Order { int32 id = 1; }' },
  );
  const file = path.join(root, 'api.proto');
  const readFile = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...call: Parameters<typeof readFile>) => {
    if (call[0] === file) throw new Error('worktree fixture unavailable');
    return readFile(...call);
  });
  const stderr = context.mock.method(console, 'error', () => {});
  assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true);
  assert.ok(
    stderr.mock.calls.some(({ arguments: [message] }) => /api\.proto.*source.*unavailable/i.test(String(message))),
  );
});

test('Protobuf falls back only when the preferred import is absent', (context) => {
  const api = 'import "types.proto"; message Result { Order value = 1; }';
  const source = 'message Order { string id = 1; }';
  const root = repository(
    context,
    { 'src/api.proto': api, 'src/types.proto': source, 'types.proto': source },
    { 'src/api.proto': api + '\n// changed' },
  );
  const stderr = context.mock.method(console, 'error', () => {});
  withUnavailableBaseline(context, ['src/types.proto'], () => {
    assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true);
    assert.ok(
      stderr.mock.calls.some(({ arguments: [message] }) =>
        /Protobuf import src\/types\.proto is unavailable for comparison in src\/api\.proto/.test(String(message)),
      ),
    );
  });

  const absent = repository(
    context,
    { 'src/api.proto': api, 'types.proto': source },
    { 'src/api.proto': api + '\n// changed' },
  );
  assert.equal(checkContracts({ cwd: absent, ref: 'HEAD' }).incomplete, undefined);
});

test('unreadable changed baseline roots are incomplete while newly added files have no baseline', (context) => {
  const router =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const api = t.router({ get: t.procedure.query(() => null) });";
  const proto = 'syntax = "proto3"; service Orders { rpc Get (Order) returns (Order); }';
  const root = repository(
    context,
    { 'existing.ts': router, 'existing.proto': proto },
    {
      'existing.ts': router.replace('get:', 'list:'),
      'existing.proto': proto.replace('Get', 'List'),
      'new.ts': router,
      'new.proto': proto,
    },
  );
  const stderr = context.mock.method(console, 'error', () => {});
  withUnavailableBaseline(context, ['existing.ts', 'existing.proto'], () => {
    assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true);
    const notices = stderr.mock.calls.map(({ arguments: [message] }) => String(message));
    assert.ok(notices.some((notice) => /existing\.ts.*baseline.*unavailable/i.test(notice)));
    assert.ok(notices.some((notice) => /existing\.proto.*baseline.*unavailable/i.test(notice)));
    assert.ok(notices.every((notice) => !/new\.(ts|proto)/.test(notice)));
  });
});

test('contract imports do not follow canonical checkout paths into excluded directories', (context) => {
  const entry =
    "import { make, proc } from './alias/factory'; export const api = make({ get: proc.query(() => null) });";
  const factory =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const make = t.router, proc = t.procedure;";
  const visibleEntry = entry.replace('export const api', 'export const appRouter');
  const root = repository(
    context,
    { 'api.ts': visibleEntry, 'alias/factory.ts': factory },
    {
      'api.ts': visibleEntry.replace('get:', 'list:'),
    },
  );
  fs.unlinkSync(path.join(root, 'alias', 'factory.ts'));
  fs.rmdirSync(path.join(root, 'alias'));
  for (const directory of ['node_modules/fixture-contracts', '.git/fixture-contracts']) {
    write(root, directory + '/factory.ts', factory);
    fs.symlinkSync(path.join(root, directory), path.join(root, 'alias'), 'junction');
    try {
      assert.equal(checkContracts({ cwd: root, ref: 'HEAD' }).incomplete, true, directory);
    } finally {
      fs.unlinkSync(path.join(root, 'alias'));
    }
  }
});

test('tRPC withholds uncertain runtime wildcard removals but recognizes type-only forwarding', (context) => {
  const route =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const appRouter = t.router({ get: t.procedure.query(() => null) });";
  const root = repository(
    context,
    { 'router.ts': route },
    { 'router.ts': "export * from './routes';", 'routes.ts': route },
  );
  const wildcard = contracts(root);
  assert.equal(wildcard.code, 0, wildcard.stderr);
  assert.equal(wildcard.report.incomplete, undefined);
  assert.deepEqual(wildcard.report.findings, []);
  assert.match(wildcard.stderr, /appRouter router composition is unknown/);
  write(root, 'router.ts', "export type * from './routes';");
  const typeOnly = contracts(root);
  assert.equal(typeOnly.code, 1, typeOnly.stderr);
  assert.deepEqual(ruleLines(typeOnly), ['api-removed-operation router.ts']);
});

test('tRPC ignores unrelated TypeScript parse errors and missing non-router bindings', (context) => {
  const route =
    "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); export const appRouter = t.router({ get: t.procedure.query(() => null) });";
  const withUnrelatedBinding = "import { config } from './missing-config'; export const settings = config;" + route;
  const root = repository(
    context,
    { 'router.ts': withUnrelatedBinding, 'other.ts': 'export const unrelatedRouter = {};' },
    {
      'router.ts': withUnrelatedBinding.replace('() => null', "() => 'ok'"),
      'other.ts': 'export const unrelatedRouter = {',
    },
  );
  const result = contracts(root);
  assert.equal(result.code, 0, result.stderr);
  assert.equal(result.report.incomplete, undefined);
  assert.deepEqual(result.report.findings, []);
});

test('tRPC reads changed router imports and suppresses uncertain removals in dynamic composition', (context) => {
  const setup = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
  const entry =
    "import { t } from './trpc'; import { orders } from './orders'; export const appRouter = t.router({ orders });";
  const oldChild =
    "import { t } from './trpc'; export const orders = t.router({ old: t.procedure.query(() => null) });";
  const newChild = oldChild.replace('old:', 'replacement:');
  const root = repository(
    context,
    { 'trpc.ts': setup, 'app.ts': entry, 'orders.ts': oldChild },
    { 'orders.ts': newChild },
  );
  assert.ok(
    contracts(root).report.findings.some(({ file, message }) => file === 'app.ts' && message.includes('orders.old')),
  );
  write(root, 'app.ts', entry.replace('t.router({ orders })', 't.router({ ...dynamicRoutes })'));
  const uncertain = contracts(root);
  assert.equal(
    uncertain.report.findings.some(({ file }) => file === 'app.ts'),
    false,
  );
  assert.match(uncertain.stderr, /appRouter router composition is unknown/);
});

test('tRPC identifies newly required Zod object fields and allows additive optional fields', (context) => {
  const entry = `
    import { initTRPC } from '@trpc/server';
    import { z } from 'zod';
    const t = initTRPC.create();
    export const appRouter = t.router({
      before: t.procedure.input(z.object({ name: z.string() })).query(() => null),
      optional: t.procedure.input(z.object({ name: z.string() })).query(() => null),
    });
  `;
  const after = entry
    .replace('{ name: z.string() }', '{ name: z.string(), age: z.number() }')
    .replace(
      'optional: t.procedure.input(z.object({ name: z.string() }))',
      'optional: t.procedure.input(z.object({ name: z.string(), age: z.number().optional() }))',
    );
  const repo = repository(context, { 'trpc.ts': entry }, { 'trpc.ts': after });
  const result = contracts(repo);
  assert.equal(result.code, 1, result.stderr);
  assert.equal(result.report.findings.length, 1);
  assert.match(result.report.findings[0].message, /appRouter\.before/);
});

test('Protobuf uses imported wire types on both sides of an unchanged message', (context) => {
  const contract = 'syntax = "proto3"; package example; import "detail.proto"; message Envelope { Detail detail = 1; }';
  const oldDetail = 'syntax = "proto3"; package example; enum Detail { UNKNOWN = 0; }';
  const newDetail = 'syntax = "proto3"; package example; message Detail { string value = 1; }';
  const root = repository(
    context,
    { 'envelope.proto': contract, 'detail.proto': oldDetail },
    { 'detail.proto': newDetail },
  );
  const result = contracts(root);
  assert.equal(result.code, 1, result.stderr);
  assert.deepEqual(ruleLines(result), ['api-type-changed envelope.proto']);
  assert.equal(result.report.scannedFiles, 2);
  assert.match(result.report.findings[0].message, /varint.*length-delimited/);
});

function openApi(overrides = {}) {
  return JSON.stringify(
    {
      openapi: '3.0.0',
      paths: {
        '/users': {
          get: {
            parameters: [{ name: 'limit', in: 'query', schema: { type: 'integer' } }],
            responses: {
              200: {
                content: { 'application/json': { schema: { $ref: '#/components/schemas/User' } } },
              },
            },
          },
          post: {
            requestBody: {
              content: { 'application/json': { schema: { $ref: '#/components/schemas/NewUser' } } },
            },
            responses: { 201: { description: 'created' } },
          },
          delete: { responses: { 204: { description: 'gone' } } },
        },
      },
      components: {
        schemas: {
          User: { type: 'object', properties: { id: { type: 'string' }, email: { type: 'string' } } },
          NewUser: {
            type: 'object',
            required: ['email'],
            properties: { email: { type: 'string' }, role: { type: 'string', enum: ['admin', 'member'] } },
          },
        },
      },
      ...overrides,
    },
    null,
    2,
  );
}

describe('loadwise rel contracts: OpenAPI', { concurrency: true }, () => {
  const linkedContract = (reference: string, schemas: object = {}) =>
    openApi({
      paths: {
        '/orders': {
          post: { requestBody: { content: { 'application/json': { schema: { $ref: reference } } } } },
        },
      },
      components: { schemas },
    });

  test('compares an edited external schema through an unchanged nested reference', async (context) => {
    const schemaFile = 'api/schemas/order fields.json';
    const order = { properties: { quantity: { type: 'number' } } };
    const root = repository(
      context,
      {
        'api/openapi.json': linkedContract('./definitions/request.json#/order'),
        'api/definitions/request.json': '{"order":{"$ref":"../schemas/order%20fields.json"}}',
        [schemaFile]: JSON.stringify(order, null, 2),
      },
      { [schemaFile]: JSON.stringify({ ...order, required: ['quantity'] }, null, 2) },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 1, run.stderr);
    assert.deepEqual(ruleLines(run), [`api-required-input ${schemaFile}`]);
    assert.equal(run.report.findings[0].line, 3);
    assert.match(run.report.findings[0].message, /Request field "quantity" of POST \/orders is now required/);
  });

  test('marks a deleted reference incomplete and preserves findings from other documents', async (context) => {
    const schemaFile = 'schemas/order.json';
    const root = repository(
      context,
      {
        'openapi.json': linkedContract(`./${schemaFile}`),
        'other/openapi.json': openApi(),
        [schemaFile]: '{}',
        'tsconfig.json': '{"files":["a.ts"]}',
        'a.ts': 'export const version = 1;\n',
      },
      { 'other/openapi.json': openApi({ paths: {} }) },
    );
    fs.unlinkSync(path.join(root, schemaFile));
    const run = await contractsAsync(root);
    assert.equal(run.code, 2);
    assert.equal(run.report.incomplete, true);
    assert.equal(run.report.findings.length, 3);
    assert.ok(
      run.report.findings.every(
        ({ file, ruleId }) => file === 'other/openapi.json' && ruleId === 'api-removed-operation',
      ),
    );
    assert.match(run.stderr, /Skipped openapi\.json: incomplete OpenAPI comparison.*schemas\/order\.json/i);

    const combined = await spawnAsync(
      process.execPath,
      [BIN, 'check', '--only', 'rel', '--changed-since', 'HEAD', '--json'],
      {
        cwd: root,
        encoding: 'utf8',
        env: { ...process.env, LOADWISE_AGENT: '0' },
      },
    );
    assert.equal(combined.status, 2, combined.stderr);
    const report = parseCheckReport(combined.stdout);
    assert.equal(report.reliability.incomplete, true);
    assert.deepEqual(report.reliability.findings, run.report.findings);
  });

  test('resolves a referenced path item relative to the file that defines it', async (context) => {
    const endpoint = 'api/paths/order.json';
    const schemaFile = 'api/schemas/order.json';
    const contract = openApi({ paths: { '/orders': { $ref: './paths/order.json' } } });
    const orderSchema = (fields: string[]) =>
      JSON.stringify({ properties: Object.fromEntries(fields.map((field) => [field, { type: 'string' }])) });
    const root = repository(
      context,
      {
        'api/openapi.json': contract,
        [endpoint]: JSON.stringify({
          get: {
            responses: { 200: { content: { 'application/json': { schema: { $ref: '../schemas/order.json' } } } } },
          },
        }),
        [schemaFile]: orderSchema(['id', 'name']),
      },
      { [schemaFile]: orderSchema(['id']) },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 1, run.stderr);
    assert.deepEqual(ruleLines(run), [`api-removed-field ${schemaFile}`]);
    assert.match(run.report.findings[0].message, /Response field "name" of GET \/orders/);
  });

  test('marks a malformed changed entry incomplete while retaining other findings', async (context) => {
    const root = repository(
      context,
      { 'openapi.json': openApi(), 'other/openapi.json': openApi() },
      { 'openapi.json': '{"openapi":', 'other/openapi.json': openApi({ paths: {} }) },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 2);
    assert.equal(run.report.incomplete, true);
    assert.deepEqual(ruleLines(run), Array(3).fill('api-removed-operation other/openapi.json'));
    assert.match(run.stderr, /Skipped openapi\.json: incomplete OpenAPI comparison:/);
  });

  test('marks a missing local pointer and an alias loop incomplete', async (context) => {
    const order = '#/components/schemas/Order';
    const alias = '#/components/schemas/Alias';
    for (const [name, schemas, unresolved] of [
      ['missing pointer', {}, order],
      ['alias loop', { Order: { $ref: alias }, Alias: { $ref: order } }, alias],
    ] as const) {
      await context.test(name, async (nestedContext) => {
        const contract = (definitions: object) => linkedContract(order, definitions);
        const root = repository(
          nestedContext,
          { 'openapi.json': contract({ Order: { type: 'object' } }) },
          { 'openapi.json': contract(schemas) },
        );
        const run = await contractsAsync(root);
        assert.equal(run.code, 2);
        assert.equal(run.report.incomplete, true);
        assert.deepEqual(run.report.findings, []);
        assert.ok(run.stderr.includes(`cannot resolve openapi.json refers to "${unresolved}" in the working tree`));
      });
    }
  });

  test('compares scalar request and response schema type sets at the root', () => {
    const contract = (request: string[], response: string[]) =>
      openApi({
        openapi: '3.1.0',
        components: { schemas: { NewUser: { type: request }, User: { type: response } } },
      });
    const previous = contract(['string', 'null'], ['integer']);
    const stable = contract(['null', 'string'], ['integer']);
    assert.deepEqual(compareOpenApi(previous, stable), []);
    const next = contract(['string'], ['integer', 'null']);
    const findings = compareOpenApi(previous, next);
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      ['api-type-changed', 'api-type-changed'],
    );
    assert.ok(findings.some(({ message }) => message.includes('Request body')));
    assert.ok(findings.some(({ message }) => message.includes('Response body')));
    assert.deepEqual(compareOpenApi(next, previous), []);
  });

  test('bounds cross-file cycles and does not retrieve remote references', async (context) => {
    const root = repository(
      context,
      {
        'openapi.json': linkedContract('./order.json'),
        'order.json': '{"$ref":"./cycle.json"}',
        'cycle.json': '{"$ref":"./order.json"}',
      },
      { 'openapi.json': linkedContract('https://127.0.0.1:1/order.json') },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 2);
    assert.deepEqual(run.report.findings, []);
    assert.match(run.stderr, /comparison base/);
    assert.match(
      run.stderr,
      /Skipped openapi\.json: incomplete OpenAPI comparison.*https:\/\/127\.0\.0\.1:1\/order\.json/i,
    );
  });

  test('reports a missing external JSON Pointer after its target is removed', async (context) => {
    const schemaFile = 'order.json';
    const contract = linkedContract(`./${schemaFile}#/definitions/order~1input`);
    const root = repository(
      context,
      { 'openapi.json': contract, [schemaFile]: '{"definitions":{"order/input":{"type":"object"}}}' },
      { [schemaFile]: '{"definitions":{}}' },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 2);
    assert.equal(run.report.incomplete, true);
    assert.deepEqual(run.report.findings, []);
    assert.match(run.stderr, /order\.json#\/definitions\/order~1input.*working tree/);
    assert.doesNotMatch(run.stderr, /comparison base/);
  });

  test('compares OpenAPI 3.1 type sets in request and response direction', () => {
    const contract = (request: string[], response: string[]) =>
      openApi({
        openapi: '3.1.0',
        components: {
          schemas: {
            NewUser: { properties: { email: { type: request } } },
            User: { properties: { id: { type: response } } },
          },
        },
      });
    const previous = contract(['string', 'null'], ['integer']);
    const stable = contract(['null', 'string'], ['integer']);
    assert.deepEqual(compareOpenApi(previous, stable), []);
    const next = contract(['string'], ['integer', 'null']);
    const findings = compareOpenApi(previous, next);
    assert.equal(findings.length, 2);
    assert.ok(findings.every(({ ruleId }) => ruleId === 'api-type-changed'));
    assert.ok(findings.some(({ message }) => message.includes('Request field "email"')));
    assert.ok(findings.some(({ message }) => message.includes('Response field "id"')));
    assert.deepEqual(compareOpenApi(next, previous), []);
  });

  test('compares named OpenAPI 3.1 webhook operations independently of ordinary paths', () => {
    const before = openApi({
      openapi: '3.1.0',
      webhooks: { userCreated: { post: { responses: { 200: { description: 'ok' } } } } },
    });
    const after = openApi({ openapi: '3.1.0', webhooks: { userCreated: { get: {} }, userUpdated: { post: {} } } });
    const findings = compareOpenApi(before, after);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].ruleId, 'api-removed-operation');
    assert.match(findings[0].message, /Webhook POST userCreated was removed/);
    assert.deepEqual(
      compareOpenApi(after, before).map(({ message }) => message.split(' was removed')[0]),
      ['Webhook GET userCreated', 'Webhook POST userUpdated'],
    );
  });

  test('locates removed OpenAPI webhooks in referenced Path Items', () => {
    const before = openApi({ openapi: '3.1.0', webhooks: { userCreated: { $ref: './hooks.json#/userCreated' } } });
    const after = openApi({ openapi: '3.1.0', webhooks: {} });
    const unresolved: string[] = [];
    const options = {
      entryFile: 'api/openapi.json',
      readDocument: (_side: 'old' | 'new', file: string) =>
        file === 'api/hooks.json' ? JSON.stringify({ userCreated: { post: {} } }) : null,
      onUnresolved: (_side: 'old' | 'new', _file: string, reference: string) => unresolved.push(reference),
    };
    const findings = compareOpenApi(before, after, options);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].file, 'api/hooks.json');
    assert.match(findings[0].message, /Webhook POST userCreated was removed/);
    assert.deepEqual(compareOpenApi(before, before, options), []);
    assert.deepEqual(unresolved, []);
  });

  test('compares both branches of an OpenAPI 3.1 array and object type set', () => {
    const contract = (withFields: boolean, types = ['object', 'array']) =>
      openApi({
        openapi: '3.1.0',
        components: {
          schemas: {
            User: {
              type: types,
              properties: withFields ? { id: { type: 'string' } } : {},
              items: { type: 'object', properties: withFields ? { name: { type: 'string' } } : {} },
            },
          },
        },
      });
    const before = contract(true);
    const after = contract(false);
    const findings = compareOpenApi(before, after);
    assert.equal(findings.length, 2);
    assert.ok(findings.every(({ ruleId }) => ruleId === 'api-removed-field'));
    assert.ok(findings.some(({ message }) => message.includes('"id"')));
    assert.ok(findings.some(({ message }) => message.includes('"[].name"')));
    assert.deepEqual(compareOpenApi(before, contract(true, ['array', 'object'])), []);
  });

  test('flags removed operations, response fields, new required inputs, type changes and removed enum values', async (context) => {
    const next = JSON.parse(openApi());
    delete next.paths['/users'].delete;
    delete next.components.schemas.User.properties.email;
    next.components.schemas.NewUser.required.push('role');
    next.components.schemas.NewUser.properties.role.enum = ['member'];
    next.paths['/users'].get.parameters[0].schema.type = 'string';
    const root = repository(context, { 'openapi.json': openApi() }, { 'openapi.json': JSON.stringify(next, null, 2) });
    const run = await contractsAsync(root);
    assert.equal(run.code, 1);
    assert.deepEqual(ruleLines(run), [
      'api-enum-value-removed openapi.json',
      'api-removed-field openapi.json',
      'api-removed-operation openapi.json',
      'api-required-input openapi.json',
      'api-type-changed openapi.json',
    ]);
    const removed = run.report.findings.find(({ ruleId }) => ruleId === 'api-removed-operation');
    assert.ok(removed?.id);
    assert.match(removed.message, /DELETE \/users was removed\. Clients that call it get 404 or 405/);
    assert.match(removed.id, /^[0-9a-f]{12}$/);
  });

  test('adding a /v2 next to a kept /v1 is not breaking', async (context) => {
    const next = JSON.parse(openApi());
    next.paths['/v2/users'] = structuredClone(next.paths['/users']);
    next.paths['/v2/users'].get.responses[200].content['application/json'].schema = { type: 'object', properties: {} };
    const root = repository(context, { 'openapi.json': openApi() }, { 'openapi.json': JSON.stringify(next) });
    const run = await contractsAsync(root);
    assert.equal(run.code, 0);
    assert.deepEqual(run.report.findings, []);
  });

  test('reports body requiredness including a referenced OpenAPI body and an inherited Swagger body', async (context) => {
    const open: OpenApiOrderDocument = {
      openapi: '3.0.0',
      paths: { '/orders': { post: { requestBody: { $ref: '#/components/requestBodies/Order' } } } },
      components: { requestBodies: { Order: { content: { 'application/json': { schema: { type: 'object' } } } } } },
    };
    const swagger: SwaggerOrderDocument = {
      swagger: '2.0',
      paths: { '/orders': { parameters: [{ $ref: '#/parameters/Order' }], post: {} } },
      parameters: { Order: { name: 'order', in: 'body', schema: { type: 'object' }, required: true } },
    };
    const nextOpen = structuredClone(open);
    nextOpen.components.requestBodies.Order.required = true;
    const nextSwagger = structuredClone(swagger);
    nextSwagger.paths['/orders'].post.parameters = [{ $ref: '#/parameters/Order' }];
    const root = repository(
      context,
      { 'openapi.json': JSON.stringify(open), 'swagger.json': JSON.stringify(swagger) },
      {
        'openapi.json': JSON.stringify(nextOpen),
        'swagger.json': JSON.stringify(nextSwagger),
      },
    );
    const { report } = await contractsAsync(root);
    assert.equal(report.findings.length, 1);
    assert.equal(report.findings[0].ruleId, 'api-required-input');
    assert.match(report.findings[0].message, /request body of POST \/orders is now required/);
  });

  test('additive changes pass, including in a YAML document', async (context) => {
    const next = JSON.parse(openApi());
    next.components.schemas.User.properties.name = { type: 'string' };
    next.components.schemas.NewUser.properties.nickname = { type: 'string' };
    const root = repository(
      context,
      { 'openapi.json': openApi(), 'openapi.yaml': 'openapi: 3.0.0\n' },
      { 'openapi.json': JSON.stringify(next), 'openapi.yaml': 'openapi: 3.0.1\n' },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 0);
    assert.doesNotMatch(run.stderr, /Skipped/);
  });

  const yamlOrders = (extra: string) =>
    [
      'openapi: 3.0.0',
      'paths:',
      '  /orders:',
      '    get:',
      '      responses:',
      "        '200':",
      '          content:',
      '            application/json:',
      '              schema:',
      "                $ref: '#/components/schemas/Order'",
      '    delete:',
      '      responses:',
      "        '204': {description: gone}",
      'components:',
      '  schemas:',
      '    Order:',
      '      type: object',
      '      properties:',
      '        id: {type: string}',
      extra,
      '',
    ].join('\n');

  test('detects a removed field, a removed operation and a changed type in YAML documents', async (context) => {
    const before = yamlOrders('        total: {type: number}');
    const after = yamlOrders('        total: {type: string}')
      .replace("    delete:\n      responses:\n        '204': {description: gone}\n", '')
      .replace('        id: {type: string}\n', '');
    const root = repository(context, { 'openapi.yaml': before }, { 'openapi.yaml': after });
    const { report, code } = await contractsAsync(root);
    assert.equal(code, 1);
    const byRule = Object.fromEntries(report.findings.map((finding) => [finding.ruleId, finding]));
    assert.match(byRule['api-removed-operation'].message, /DELETE \/orders was removed/);
    assert.match(byRule['api-removed-field'].message, /"id"/);
    assert.match(byRule['api-type-changed'].message, /"total".*number to string/);
    assert.equal(byRule['api-removed-operation'].line, 11);
  });

  test('resolves YAML anchors and aliases before comparing', async (context) => {
    const document = (idType: string) =>
      [
        'openapi: 3.0.0',
        'paths:',
        '  /orders:',
        '    get:',
        '      responses:',
        "        '200':",
        '          content:',
        '            application/json:',
        '              schema:',
        '                type: object',
        '                properties:',
        `                  id: &identifier {type: ${idType}}`,
        '                  parent: *identifier',
        '',
      ].join('\n');
    const root = repository(context, { 'openapi.yml': document('string') }, { 'openapi.yml': document('integer') });
    const { report } = await contractsAsync(root);
    const messages = report.findings.map((finding) => finding.message).join('\n');
    assert.match(messages, /"id".*string to integer/);
    assert.match(messages, /"parent".*string to integer/);
  });

  test('compares a document that changes between JSON-style and block YAML at the same path', async (context) => {
    const before = JSON.stringify({
      openapi: '3.0.0',
      paths: { '/a': { get: { responses: { 200: { description: 'ok' } } } } },
    });
    const root = repository(context, { 'openapi.yaml': before }, { 'openapi.yaml': 'openapi: 3.0.0\npaths: {}\n' });
    const { report } = await contractsAsync(root);
    assert.match(report.findings[0].message, /GET \/a was removed/);
  });

  test('reports a malformed YAML document as incomplete instead of throwing', async (context) => {
    const root = repository(
      context,
      { 'openapi.yaml': 'openapi: 3.0.0\npaths: {}\n' },
      { 'openapi.yaml': 'openapi: 3.0.0\npaths: [unclosed\n  key: : :\n' },
    );
    const { code, stderr, report } = await contractsAsync(root);
    assert.equal(code, 2);
    assert.equal(report.incomplete, true);
    assert.match(stderr, /Skipped openapi\.yaml: incomplete OpenAPI comparison: invalid YAML/);
  });

  test('direct and combined checks no longer skip YAML contract documents', async (context) => {
    const firstDocument = 'API drafts/openapi.yaml';
    const secondDocument = 'API samples/swagger.yml';
    const root = repository(
      context,
      {
        'tsconfig.json': '{"files":["a.ts"]}',
        'a.ts': 'export const version = 1;\n',
        [firstDocument]: 'openapi: 3.0.0\n',
        [secondDocument]: 'swagger: "2.0"\n',
      },
      { [firstDocument]: 'openapi: 3.0.1\n', [secondDocument]: 'swagger: "2.0"\ninfo: {}\n' },
    );
    for (const args of [
      ['rel', 'contracts'],
      ['check', '--only', 'rel'],
    ]) {
      const run = await spawnAsync(process.execPath, [BIN, ...args, '--changed-since', 'HEAD'], {
        cwd: root,
        encoding: 'utf8',
        env: { ...process.env, LOADWISE_AGENT: '0' },
      });
      assert.equal(run.status, 0, run.stderr);
      assert.equal(run.stderr.trim(), '');
    }
  });

  test('reports malformed and inherited $ref targets but accepts recursive array schemas', () => {
    const doc = JSON.stringify({
      openapi: '3.0.0',
      paths: {
        '/cycle': {
          get: {
            responses: {
              200: {
                content: {
                  'application/json': {
                    schema: {
                      type: 'object',
                      properties: {
                        badPercent: { $ref: '#/components/schemas/%E0%A4%A' },
                        protoRef: { $ref: '#/toString' },
                        node: { $ref: '#/components/schemas/NodeList' },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
      components: {
        schemas: {
          NodeList: { type: 'array', items: { $ref: '#/components/schemas/NodeList' } },
        },
      },
    });
    const unresolved = new Set<string>();
    assert.deepEqual(
      compareOpenApi(doc, doc, {
        entryFile: 'openapi.json',
        readDocument: () => null,
        onUnresolved: (side, _file, reference) => unresolved.add(`${side}: ${reference}`),
      }),
      [],
    );
    assert.deepEqual([...unresolved].sort(), [
      'new: #/components/schemas/%E0%A4%A',
      'new: #/toString',
      'old: #/components/schemas/%E0%A4%A',
      'old: #/toString',
    ]);
  });

  test('ignores required readOnly properties in request bodies while flagging writable required inputs', () => {
    const baseDoc = (schema: Record<string, unknown>) =>
      JSON.stringify({
        openapi: '3.0.3',
        paths: {
          '/items': {
            post: {
              requestBody: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Item' } } } },
              responses: {
                '200': {
                  description: 'ok',
                  content: { 'application/json': { schema: { $ref: '#/components/schemas/Item' } } },
                },
              },
            },
          },
        },
        components: { schemas: { Item: schema } },
      });
    const oldDoc = baseDoc({ type: 'object', properties: { name: { type: 'string' } } });
    const withReadOnly = baseDoc({
      type: 'object',
      required: ['id'],
      properties: { name: { type: 'string' }, id: { type: 'string', readOnly: true } },
    });
    assert.deepEqual(compareOpenApi(oldDoc, withReadOnly), []);

    const withWritableRequired = baseDoc({
      type: 'object',
      required: ['id'],
      properties: { name: { type: 'string' }, id: { type: 'string' } },
    });
    const findings = compareOpenApi(oldDoc, withWritableRequired);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].ruleId, 'api-required-input');
    assert.equal(findings[0].side, 'new');
    assert.equal(findings[0].line, 1);
    assert.equal(findings[0].column, withWritableRequired.indexOf('"id":{') + '"id":'.length + 1);

    const readOnlyFirst = baseDoc({
      type: 'object',
      required: ['id'],
      allOf: [
        { properties: { name: { type: 'string' }, id: { type: 'string', readOnly: true } } },
        { properties: { id: { type: 'string' } } },
      ],
    });
    const writableFirst = baseDoc({
      type: 'object',
      required: ['id'],
      allOf: [
        { properties: { name: { type: 'string' }, id: { type: 'string' } } },
        { properties: { id: { type: 'string', readOnly: true } } },
      ],
    });
    assert.deepEqual(compareOpenApi(oldDoc, readOnlyFirst), []);
    assert.deepEqual(compareOpenApi(oldDoc, writableFirst), []);

    const oldReadOnly = baseDoc({
      type: 'object',
      required: ['id'],
      properties: { name: { type: 'string' }, id: { type: 'string', readOnly: true } },
    });
    const becameWritable = compareOpenApi(oldReadOnly, withWritableRequired);
    assert.equal(becameWritable.length, 1);
    assert.equal(becameWritable[0].ruleId, 'api-required-input');
    assert.deepEqual(compareOpenApi(oldReadOnly, withReadOnly), []);

    const profile = (readOnly: boolean) =>
      baseDoc({
        type: 'object',
        properties: {
          profile: {
            type: 'object',
            ...(readOnly ? { readOnly } : {}),
            required: ['name'],
            properties: { name: { type: 'string' } },
          },
        },
      });
    assert.deepEqual(compareOpenApi(profile(true), profile(false)), []);

    // readOnly on a root schema is not a property annotation, so it must not make `name` read-only.
    const rootSchema = (readOnly: boolean) =>
      baseDoc({
        type: 'object',
        ...(readOnly ? { readOnly } : {}),
        required: ['name'],
        properties: { name: { type: 'string' } },
      });
    assert.deepEqual(compareOpenApi(rootSchema(true), rootSchema(false)), []);
  });
});

describe('loadwise rel contracts: GraphQL SDL', { concurrency: true }, () => {
  test('removing defaults makes non-null inputs required but keeps nullable inputs optional', async (context) => {
    const old = 'type Query { f(limit: Int! = 1, optional: Int = 1): Int } input Options { active: Boolean! = true }';
    const next = 'type Query { f(limit: Int!, optional: Int): Int } input Options { active: Boolean! }';
    const root = repository(context, { 'schema.graphql': old }, { 'schema.graphql': next });
    const { report } = await contractsAsync(root);
    assert.equal(report.findings.length, 2);
    assert.ok(report.findings.every(({ ruleId }) => ruleId === 'api-required-input'));
    assert.ok(report.findings.some(({ message }) => message.includes('Argument Query.f(limit) lost its default')));
    assert.ok(report.findings.some(({ message }) => message.includes('Input field Options.active lost its default')));
  });

  test('CRLF files with comments report the same changes as LF files', async (context) => {
    const old = '# users\r\ntype Query {\r\n  name: String # shown\r\n}\r\n';
    const next = '# users\r\ntype Query {\r\n  other: String\r\n}\r\n';
    const root = repository(context, { 'schema.graphql': old }, { 'schema.graphql': next });
    const { report } = await contractsAsync(root);
    assert.deepEqual(
      report.findings.map(({ ruleId }) => ruleId),
      ['api-removed-operation'],
    );
  });

  const oldSchema = `
    "A user"
    type Query {
      user(id: ID!, verbose: Boolean = false): User
      users: [User!]!
    }
    type Mutation { rename(id: ID!, name: String): User }
    type User { id: ID! name: String! legacy: String }
    input Filter { name: String }
    enum Role { ADMIN MEMBER }
  `;

  test('flags removed operations, fields and enum values, required arguments and narrowed types', async (context) => {
    const newSchema = `
      type Query {
        user(id: ID!, verbose: Boolean = false, tenant: ID!): User
      }
      type Mutation { rename(id: ID!, name: String!): User }
      type User { id: ID! name: String legacy: String! }
      input Filter { name: String! }
      enum Role { MEMBER }
    `;
    const root = repository(context, { 'schema.graphql': oldSchema }, { 'schema.graphql': newSchema });
    const run = await contractsAsync(root);
    const byRule = (ruleId: string) =>
      run.report.findings.filter((finding: Finding) => finding.ruleId === ruleId).map((f) => f.message);
    assert.equal(run.code, 1);
    assert.match(byRule('api-removed-operation').join(), /Operation Query\.users was removed/);
    assert.match(byRule('api-enum-value-removed').join(), /Role\.ADMIN/);
    assert.equal(byRule('api-required-input').length, 3);
    assert.match(byRule('api-required-input').join('\n'), /Argument Query\.user\(tenant\) is new and non-null/);
    assert.match(byRule('api-required-input').join('\n'), /Input field Filter\.name changed from String to String!/);
    assert.match(byRule('api-type-changed').join('\n'), /Field User\.name changed from String! to String/);
    assert.equal(
      run.report.findings.some(({ line }) => line !== undefined && line < 1),
      false,
    );
  });

  test('safe changes pass: new optional arguments, new fields, stricter output types', async (context) => {
    const newSchema = oldSchema
      .replace('users: [User!]!', 'users(first: Int): [User!]!')
      .replace('legacy: String', 'legacy: String! extra: Int')
      .replace('enum Role { ADMIN MEMBER }', 'enum Role { ADMIN MEMBER GUEST }');
    const root = repository(context, { 'schema.graphql': oldSchema }, { 'schema.graphql': newSchema });
    assert.deepEqual((await contractsAsync(root)).report.findings, []);
  });

  test('query documents are skipped quietly instead of misread', async (context) => {
    const root = repository(context, { 'ops.graphql': 'query A { me { id } }' }, { 'ops.graphql': 'query A { me }' });
    const run = await contractsAsync(root);
    assert.equal(run.code, 0);
    assert.equal(run.stderr, '');
  });
});

const scopedController = `import { Controller, Get } from '@nestjs/common';
import { UserDto } from './dto';
@Controller() export class UsersController { @Get() read(): UserDto { throw new Error(); } }`;

test('DTO resolution checks both direct and inherited imports against the scan root', (context) => {
  const before = {
    'outside.ts': 'export class UserDto { name: string; }',
    'app/users.controller.ts': scopedController.replace('./dto', '../outside'),
    'app/local.controller.ts': scopedController,
    'app/dto.ts': "import { UserDto as Base } from '../outside'; export class UserDto extends Base { id: string; }",
  };
  const root = repository(context, before, {
    'outside.ts': 'export class UserDto {}',
    'app/users.controller.ts': before['app/users.controller.ts'] + '\n// changed',
    'app/dto.ts': before['app/dto.ts'] + '\n// changed',
  });
  const reads = context.mock.method(fs, 'readFileSync');
  const result = checkContracts({ cwd: path.join(root, 'app'), ref: 'HEAD' });
  assert.ok(!reads.mock.calls.some(({ arguments: [file] }) => file === path.join(root, 'outside.ts')));
  assert.deepEqual(result.findings, []);
});

test('DTO resolution skips directories and reports unreadable source without throwing', (context) => {
  const root = repository(
    context,
    {
      'users.controller.ts': scopedController,
      'dto.ts/marker.txt': '',
      'dto/index.ts': 'export class UserDto { name: string; }',
    },
    { 'dto/index.ts': 'export class UserDto {}' },
  );
  const scan = () => checkContracts({ cwd: root, ref: 'HEAD' });
  assert.deepEqual(
    scan().findings.map(({ ruleId }) => ruleId),
    ['api-removed-field'],
  );
  const file = path.join(root, 'dto/index.ts');
  const readFile = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...call: Parameters<typeof readFile>) => {
    if (call[0] === file) throw new Error('fixture permission denied');
    return readFile(...call);
  });
  const stderr = context.mock.method(console, 'error', () => {});
  assert.equal(scan().incomplete, true);
  assert.ok(stderr.mock.calls.some(({ arguments: [message] }) => String(message).includes('dto/index.ts')));
});

describe('loadwise rel contracts: NestJS DTOs', { concurrency: true }, () => {
  const controller = `
    import { Body, Controller, Get, Post } from '@nestjs/common';
    import { CreateUserDto, UserDto } from './dto';
    @Controller('users')
    export class UsersController {
      @Post() create(@Body() body: CreateUserDto): Promise<UserDto> { return null as never; }
      @Get() list(): Promise<UserDto[]> { return null as never; }
    }
  `;
  const oldDto = `
    export class CreateUserDto { email: string; nickname?: string; role: 'a' | 'b'; }
    export class UserDto { id: string; email: string; age: number; }
  `;

  test('flags removed output properties, new required inputs, type changes and removed literals', async (context) => {
    const newDto = `
      export class CreateUserDto { email: string; nickname: string; phone: string; role: 'a'; }
      export class UserDto { id: string; age: string; }
    `;
    const root = repository(
      context,
      { 'src/users.controller.ts': controller, 'src/dto.ts': oldDto },
      { 'src/dto.ts': newDto },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 1);
    const messages = run.report.findings.map(({ ruleId, message }) => `${ruleId}: ${message}`).join('\n');
    assert.match(messages, /api-removed-field: Response property UserDto\.email was removed/);
    assert.match(messages, /api-required-input: Request property CreateUserDto\.nickname is now required/);
    assert.match(messages, /api-required-input: Request property CreateUserDto\.phone is new and required/);
    assert.match(messages, /api-enum-value-removed: Request property CreateUserDto\.role no longer accepts 'b'/);
    assert.match(messages, /api-type-changed: Property UserDto\.age changed type from number to string/);
    assert.equal(run.report.findings.length, 5);
    assert.ok(run.report.findings.every(({ file }) => file === 'src/dto.ts'));
  });

  test('optional additions, optional decorators, unused classes and unchanged DTOs are quiet', async (context) => {
    const newDto = `
      export class CreateUserDto { email: string; @IsOptional() nickname: string; role: 'a' | 'b'; extra?: number; }
      export class UserDto { id: string; email: string; age: number; added: string; }
      export class Unused { gone: string; }
    `;
    const root = repository(
      context,
      {
        'src/users.controller.ts': controller,
        'src/dto.ts': oldDto + 'export class Unused { gone: string; kept: string; }',
      },
      { 'src/dto.ts': newDto },
    );
    assert.deepEqual((await contractsAsync(root)).report.findings, []);
  });
});

describe('loadwise rel contracts: DTO unknown input and inheritance', { concurrency: true }, () => {
  const controller = `
    import { Body, Controller, Post } from '@nestjs/common';
    import { CreateDto } from './dto';
    @Controller('x')
    export class XController {
      @Post() create(@Body() body: CreateDto): void {}
    }
  `;
  const oldDto = 'export class CreateDto { name: string; note?: string; }';
  const newDto = 'export class CreateDto { name: string; }';
  const strictMain = 'app.useGlobalPipes(new ValidationPipe({ whitelist: true, forbidNonWhitelisted: true }));';

  test('a removed request property is breaking when ValidationPipe forbids unknown properties', async (context) => {
    const root = repository(
      context,
      { 'src/x.controller.ts': controller, 'src/dto.ts': oldDto, 'src/main.ts': strictMain },
      { 'src/dto.ts': newDto },
    );
    const run = await contractsAsync(root);
    assert.equal(run.code, 1);
    assert.deepEqual(ruleLines(run), ['api-removed-field src/dto.ts']);
    assert.match(run.report.findings[0].message, /CreateDto\.note was removed .*now get a 400 response/);
  });

  test('without forbidNonWhitelisted a removed request property is not flagged', async (context) => {
    const lenient = 'app.useGlobalPipes(new ValidationPipe({ whitelist: true }));';
    const root = repository(
      context,
      { 'src/x.controller.ts': controller, 'src/dto.ts': oldDto, 'src/main.ts': lenient },
      { 'src/dto.ts': newDto },
    );
    assert.deepEqual((await contractsAsync(root)).report.findings, []);
  });

  test('properties inherited from a base class in a relative import are compared', async (context) => {
    const files = {
      'src/x.controller.ts': controller.replace('./dto', './child'),
      'src/base.ts': 'export class Base { id: string; age: number; }',
      'src/child.ts': 'import { Base } from "./base";\nexport class CreateDto extends Base { name: string; }',
      'src/obsolete.controller.ts': 'export class ObsoleteController {}',
    };
    const root = repository(context, files, { 'src/base.ts': 'export class Base { age: string; extra: string; }' });
    fs.unlinkSync(path.join(root, 'src/obsolete.controller.ts'));
    const messages = (await contractsAsync(root)).report.findings.map(({ message }) => message);
    assert.equal(messages.length, 2);
    assert.match(messages.join('\n'), /Property CreateDto\.age changed type from number to string/);
    assert.match(messages.join('\n'), /CreateDto\.extra is new and required/);
  });
});

describe('loadwise rel contracts: command line and check', { concurrency: true }, () => {
  test('an unresolvable ref exits 2 with a hint', async (context) => {
    const root = repository(context, { 'a.txt': 'x' }, {});
    const run = await spawnAsync(process.execPath, [BIN, 'rel', 'contracts', '--changed-since', 'no-such-ref'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(run.status, 2);
    assert.match(run.stderr, /Cannot resolve git ref `no-such-ref`/);
  });

  test('text output names the file, rule and line; a clean tree prints a zero count', async (context) => {
    const next = JSON.parse(openApi());
    delete next.paths['/users'].delete;
    const root = repository(context, { 'openapi.json': openApi() }, { 'openapi.json': JSON.stringify(next, null, 2) });
    const run = await spawnAsync(process.execPath, [BIN, 'rel', 'contracts', '--changed-since', 'HEAD'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(run.status, 1);
    assert.match(
      run.stdout,
      /^openapi\.json:\d+:\d+ \[api-removed-operation #[0-9a-f]{12}\] Operation DELETE \/users/m,
    );
    assert.match(run.stdout, /1 file\(s\) compared, 1 breaking change\(s\)\./);
  });

  test('check --changed-since adds contract findings to the reliability report', async (context) => {
    const next = JSON.parse(openApi());
    delete next.paths['/users'].delete;
    const root = repository(
      context,
      { 'openapi.json': openApi(), 'tsconfig.json': '{"include":["*.ts"]}', 'a.ts': 'export const a = 1;\n' },
      { 'openapi.json': JSON.stringify(next, null, 2) },
    );
    const run = await spawnAsync(process.execPath, [BIN, 'check', '--changed-since', 'HEAD', '--json'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(run.status, 1, run.stderr);
    const report = parseCheckReport(run.stdout);
    assert.deepEqual(
      report.reliability.findings.map(({ ruleId }) => ruleId),
      ['api-removed-operation'],
    );
  });

  test('combined checks apply workspace, impact, rule and path filters to API contracts', async (context) => {
    const next = JSON.parse(openApi());
    delete next.paths['/users'].delete;
    delete next.components.schemas.User.properties.email;
    const original: FileMap = {
      'package.json': JSON.stringify({ workspaces: ['packages/*'] }),
    };
    const changed: FileMap = {};
    for (const name of ['api', 'other']) {
      const folder = `packages/${name}`;
      original[`${folder}/package.json`] = JSON.stringify({ name });
      original[`${folder}/tsconfig.json`] = '{"include":["*.ts"]}';
      original[`${folder}/app.ts`] = 'export const answer = 42;\n';
      original[`${folder}/openapi.json`] = openApi();
      changed[`${folder}/openapi.json`] = JSON.stringify(next, null, 2);
    }
    const root = repository(context, original, changed);
    const check = async (...args: string[]) =>
      await spawnAsync(
        process.execPath,
        [BIN, 'check', '--only', 'rel,sec', '--changed-since', 'HEAD', '--json', ...args],
        {
          cwd: root,
          encoding: 'utf8',
        },
      );
    const scoped = await check('--workspace', 'other', '--min-impact', 'critical');
    assert.equal(scoped.status, 1, scoped.stderr);
    assert.deepEqual(
      parseCheckReport(scoped.stdout).reliability.findings.map(({ file, ruleId }) => [file, ruleId]),
      [['packages/other/openapi.json', 'api-removed-operation']],
    );
    write(
      root,
      'loadwise.config.json',
      JSON.stringify({
        ignore: ['packages/api/**'],
        rules: { 'api-removed-field': 'warn' },
      }),
    );
    const warnings = await check('--ignore', 'api-removed-operation');
    assert.equal(warnings.status, 0, warnings.stderr);
    assert.deepEqual(
      parseCheckReport(warnings.stdout).reliability.findings.map(({ file, ruleId, level }) => [file, ruleId, level]),
      [['packages/other/openapi.json', 'api-removed-field', 'warn']],
    );
  });

  test('check reports child project contracts relative to the invoking directory in every format', async (context) => {
    const child = 'services/api';
    const contract = `${child}/openapi.json`;
    const next = JSON.parse(openApi());
    delete next.paths['/users'].delete;
    const root = repository(
      context,
      {
        [contract]: openApi(),
        [`${child}/tsconfig.json`]: '{"include":["*.ts"]}',
        [`${child}/a.ts`]: 'export const answer = 1;\n',
      },
      { [contract]: JSON.stringify(next, null, 2) },
    );
    const direct = await contractsAsync(path.join(root, child));
    assert.equal(direct.code, 1, direct.stderr);
    const [finding] = direct.report.findings;
    assert.equal(finding.file, 'openapi.json');

    async function check(...args: string[]) {
      const run = await spawnAsync(process.execPath, [BIN, 'check', child, '--changed-since', 'HEAD', ...args], {
        cwd: root,
        encoding: 'utf8',
      });
      assert.equal(run.status, 1, run.stderr);
      return run.stdout;
    }

    const report = parseCheckReport(await check('--json'));
    assert.deepEqual(report.reliability.findings, [{ ...finding, file: contract }]);
    const sarif = JSON.parse(await check('--format', 'sarif'));
    const [result] = sarif.runs.flatMap((run: { results: unknown[] }) => run.results);
    assert.equal(result.locations[0].physicalLocation.artifactLocation.uri, contract);
    assert.match(await check(), /^services\/api\/openapi\.json:\d+:\d+ /m);
  });

  test('combined source checkers still compare API contracts in a project without a TS config', async (context) => {
    const next = JSON.parse(openApi());
    delete next.paths['/users'].delete;
    const root = repository(context, { 'openapi.json': openApi() }, { 'openapi.json': JSON.stringify(next, null, 2) });
    const run = await spawnAsync(
      process.execPath,
      [BIN, 'check', '--only', 'rel,sec', '--changed-since', 'HEAD', '--json'],
      {
        cwd: root,
        encoding: 'utf8',
      },
    );
    assert.equal(run.status, 1, run.stderr);
    const { reliability, security, _coverage: coverage } = parseCheckReport(run.stdout);
    assert.equal(reliability.findings[0].ruleId, 'api-removed-operation');
    assert.equal(security, null);
    assert.deepEqual(coverage?.security, { status: 'incomplete', reason: 'no-source-config' });
  });
});

test('Protobuf seeds well-known imports and gates incomplete coverage on unresolved type changes', (context) => {
  const base = [
    'syntax = "proto3";',
    'package example;',
    'import "google/protobuf/timestamp.proto";',
    'import "google/api/annotations.proto";',
    'import "other.proto";',
    'message Item {',
    '  google.protobuf.Timestamp created_at = 1;',
    '  int32 count = 2;',
    '  other.Thing thing = 3;',
    '}',
  ].join('\n');

  const commentOnly = repository(context, { 'item.proto': base }, { 'item.proto': `${base}\n// comment` });
  const commentResult = contracts(commentOnly);
  assert.equal(commentResult.code, 0, commentResult.stderr);
  assert.equal(commentResult.report.incomplete, undefined);
  assert.deepEqual(commentResult.report.findings, []);

  const scalarChange = repository(
    context,
    { 'item.proto': base },
    { 'item.proto': base.replace('int32 count = 2;', 'string count = 2;') },
  );
  const scalarResult = contracts(scalarChange);
  assert.equal(scalarResult.code, 1, scalarResult.stderr);
  assert.equal(scalarResult.report.incomplete, undefined);
  assert.deepEqual(ruleLines(scalarResult), ['api-type-changed item.proto']);

  const unresolvedChange = repository(
    context,
    { 'item.proto': base },
    { 'item.proto': base.replace('other.Thing thing = 3;', 'int32 thing = 3;') },
  );
  const unresolvedResult = contracts(unresolvedChange);
  assert.equal(unresolvedResult.code, 2, unresolvedResult.stderr);
  assert.equal(unresolvedResult.report.incomplete, true);
  assert.match(unresolvedResult.stderr, /other\.proto.*unavailable/);
});
