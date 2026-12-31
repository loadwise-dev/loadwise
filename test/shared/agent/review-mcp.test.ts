import assert from 'node:assert/strict';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import childProcess, { spawnSync } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { PassThrough, Readable, Writable } from 'node:stream';
import { createInterface } from 'node:readline';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { createTempDirectory, removeTempDirectory, tempProject } from '../temp-project.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { overflowMessage } from '../../../lib/shared/reporting/spawn-checker.js';
import { isRecord } from '../../../lib/shared/system/is-record.js';

interface JsonRpcRequest {
  jsonrpc: '2.0';
  id: number | undefined;
  method: string;
  params: object | undefined;
}

interface McpText {
  text: string;
}

/**
 * The members of an MCP result that these tests read; which ones exist depends on the method
 * called.
 */
interface McpResult {
  isError?: boolean;
  content?: McpText[];
  tools?: { name: string; annotations: { readOnlyHint: boolean } }[];
  supportedVersions?: string[];
  protocolVersion?: string;
  resultType?: string;
  _meta?: Record<string, { name: string } | undefined>;
}

interface McpReply {
  id?: number | null;
  result?: McpResult;
  error?: { code: number };
}

interface ReportPage {
  id: string;
  text: string;
  nextOffset: number | null;
  totalLength: number;
}

interface ReceiptEvent {
  version: number;
  command: string;
  directory: string;
  report: unknown;
}

interface Receipt {
  id: string;
  file: string;
  event: ReceiptEvent;
}

interface ReportEvent {
  exitCode: number;
  notes: string;
  report: Record<string, { findings: unknown[] } | undefined>;
}

interface ReportListing {
  reports: { id: string }[];
}

function replyAt(replies: readonly McpReply[], index: number): McpReply {
  const reply = replies[index];
  assert.ok(reply);
  return reply;
}

function resultOf(reply: McpReply): McpResult {
  assert.ok(reply.result);
  return reply.result;
}

function errorCodeOf(reply: McpReply): number {
  assert.ok(reply.error);
  return reply.error.code;
}

function textOf(result: McpResult, index: number): string {
  const item = result.content?.[index];
  assert.ok(item);
  return item.text;
}
import { runReviewMcp } from '../../../lib/shared/agent/review-mcp.js';
import { savePendingReview, pendingReviews } from '../../../lib/shared/agent/pending-review.js';
import {
  checkerHistory,
  enableHistory,
  historyReport,
  saveReviewOutcomes,
} from '../../../lib/shared/fix/fix-history.js';

async function exchange(directory: string, lines: readonly (string | JsonRpcRequest)[]): Promise<McpReply[]> {
  let transcript = '';
  const output = new Writable({
    write(chunk, _encoding, done) {
      transcript += chunk;
      done();
    },
  });
  const input = Readable.from(lines.map((line) => (typeof line === 'string' ? line : JSON.stringify(line)) + '\n'));
  assert.equal(await runReviewMcp(directory, input, output), 0);
  return transcript
    .trimEnd()
    .split('\n')
    .map((line): McpReply => JSON.parse(line));
}

const request = (id: number | undefined, method: string, params?: object): JsonRpcRequest => ({
  jsonrpc: '2.0',
  id,
  method,
  params,
});
const call = (id: number, name: string, args: object): JsonRpcRequest =>
  request(id, 'tools/call', { name, arguments: args });

function openSession(context: TestContext, project: string) {
  const input = new PassThrough();
  const output = new PassThrough();
  const replies = createInterface({ input: output })[Symbol.asyncIterator]();
  const server = runReviewMcp(project, input, output);
  context.after(async () => {
    input.end();
    await server;
    output.end();
  });
  return async (message: JsonRpcRequest): Promise<McpResult> => {
    input.write(JSON.stringify(message) + '\n');
    const { value } = await replies.next();
    assert.ok(value);
    return JSON.parse(value).result;
  };
}

// A null report stays pending until cancelled. No actual checker or process-tree command is run.
function mockedChecks(context: TestContext, reports: (object | null)[]) {
  const commands: string[][] = [];
  const stopped: number[] = [];
  let cancel = () => {};
  const synchronous = context.mock.method(childProcess, 'spawnSync', () => ({ status: 0 }));
  const spawn = context.mock.method(childProcess, 'spawn', (command: string, args: string[]) => {
    if (path.basename(command) === 'taskkill.exe') {
      const completion = new EventEmitter();
      queueMicrotask(() => {
        cancel();
        completion.emit('close', 0);
      });
      return completion;
    }
    const index = commands.length;
    commands.push(args);
    const child = Object.assign(new EventEmitter(), {
      pid: process.platform === 'win32' ? 12345 : undefined,
      exitCode: null,
      signalCode: null,
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      kill: () => queueMicrotask(cancel),
    });
    const report = reports[index];
    cancel = () => {
      stopped.push(index);
      // Node marks the child as signalled before exit listeners check if it is still alive.
      Object.assign(child, { signalCode: 'SIGTERM' });
      child.emit('exit', null, 'SIGTERM');
      child.emit('close', null, 'SIGTERM');
    };
    if (report !== null)
      queueMicrotask(() => {
        if (report instanceof Error) {
          child.emit('error', report);
          child.emit('close', -1, null);
          return;
        }
        child.stdout.write(JSON.stringify(report ?? {}));
        Object.assign(child, { exitCode: 0 });
        child.emit('exit', 0, null);
        child.emit('close', 0, null);
      });
    return child;
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    synchronous.mock.restore();
    syncBuiltinESMExports();
  });
  return { commands, stopped, release: () => cancel() };
}

test('MCP cancellation stops the matching scan, drops a queued scan and allows a retry', async (context) => {
  const { commands, stopped, release } = mockedChecks(context, [null, { performance: { findings: [] } }]);
  const input = new PassThrough();
  const output = new PassThrough();
  const replies: McpReply[] = [];
  output.on('data', (chunk) => replies.push(JSON.parse(chunk.toString())));
  const server = runReviewMcp(tempProject(context), input, output);
  const write = (message: JsonRpcRequest) => input.write(JSON.stringify(message) + '\n');
  const cancel = (requestId: number | string) => write(request(undefined, 'notifications/cancelled', { requestId }));
  const tick = () => new Promise<void>((resolve) => setImmediate(resolve));
  try {
    write(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
    write(call(2, 'loadwise_check', { checkers: ['performance'] }));
    await tick();
    assert.equal(commands.length, 1);
    cancel('2');
    write(request(3, 'ping'));
    await tick();
    assert.deepEqual(stopped, []);
    assert.deepEqual(
      replies.map(({ id }) => id),
      [1, 3],
    );
    write(call(4, 'loadwise_check', { checkers: ['reliability'] }));
    cancel(4);
    cancel(2);
    write(call(5, 'loadwise_check', { checkers: ['performance'] }));
    await tick();
    assert.deepEqual(stopped, [0]);
    assert.equal(commands.length, 2);
    assert.deepEqual(
      commands.map((args) => args[args.indexOf('--only') + 1]),
      ['perf', 'perf'],
    );
    assert.deepEqual(
      replies.map(({ id }) => id),
      [1, 3, 5],
    );
    assert.equal(resultOf(replies[2]).isError, false);
  } finally {
    if (!stopped.length) release();
    input.end();
    await server;
    output.end();
  }
});

test('MCP reports a failed scan and runs the next queued check', async (context) => {
  const { commands, stopped } = mockedChecks(context, [
    new Error('mock spawn failure'),
    { performance: { findings: [] } },
  ]);
  const log = context.mock.method(process.stderr, 'write', () => true);
  const replies = await exchange(tempProject(context), [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_check', { checkers: ['performance'] }),
    call(3, 'loadwise_check', { checkers: ['performance'] }),
  ]);
  assert.deepEqual(
    replies.map(({ id }) => id),
    [1, 2, 3],
  );
  assert.equal(resultOf(replies[1]).isError, true);
  assert.ok(log.mock.calls.some((entry) => String(entry.arguments[0]).includes('mock spawn failure')));
  assert.equal(resultOf(replies[2]).isError, false);
  assert.equal(commands.length, 2);
  assert.deepEqual(stopped, []);
});

test('MCP batch limits apply before scan and cancellation registration', async (context) => {
  const { commands } = mockedChecks(context, [{}]);
  const cancel = request(undefined, 'notifications/cancelled', { requestId: 2 });
  const scan = call(2, 'loadwise_check', {});
  const replies = await exchange(tempProject(context), [
    request(1, 'initialize', { protocolVersion: '2025-03-26' }),
    JSON.stringify([scan, ...Array(32).fill(cancel)]),
    JSON.stringify([scan, cancel, request(3, 'ping')]),
    call(4, 'loadwise_check', {}),
  ]);
  assert.equal(errorCodeOf(replies[1]), -32600);
  assert.deepEqual(replies[2], [{ jsonrpc: '2.0', id: 3, result: {} }]);
  assert.equal(replies[3].id, 4);
  assert.equal(commands.length, 1);
});

test('queued MCP checks cannot replace unread scan pages, including after a retry or a gap', async (context) => {
  const report = { performance: { findings: [{ message: '🧭'.repeat(16000) }] } };
  const { commands } = mockedChecks(context, [report, {}]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  const [first, blocked] = await Promise.all([
    send(call(2, 'loadwise_check', {})),
    send(call(3, 'loadwise_check', {})),
  ]);
  const page: ReportPage = JSON.parse(textOf(first, 0));
  assert.ok(page.nextOffset);
  assert.equal(blocked.isError, true);
  assert.ok(textOf(blocked, 0).includes(page.id));
  assert.ok(textOf(blocked, 0).includes(String(page.nextOffset)));
  assert.match(textOf(first, 1), /nextOffset/);
  assert.match(textOf(first, 1), /agent history/);
  assert.match(textOf(first, 1), /agent verify/);
  const read = (offset: number) => send(call(4, 'loadwise_read_report', { id: page.id, offset }));
  await read(page.totalLength - 1);
  assert.equal((await send(call(5, 'loadwise_check', {}))).isError, true);
  const middle: ReportPage = JSON.parse(textOf(await read(page.nextOffset), 0));
  assert.ok(middle.nextOffset);
  assert.deepEqual(JSON.parse(textOf(await read(0), 0)), page);
  const retry = await send(call(6, 'loadwise_check', {}));
  assert.equal(retry.isError, true);
  assert.ok(textOf(retry, 0).includes(String(middle.nextOffset)));
  assert.equal(commands.length, 1);
  const last: ReportPage = JSON.parse(textOf(await read(middle.nextOffset), 0));
  assert.equal(last.nextOffset, null);
  assert.deepEqual(JSON.parse(page.text + middle.text + last.text).report, report);
  assert.equal((await send(call(7, 'loadwise_check', {}))).isError, false);
  assert.equal(commands.length, 2);
});

test('discarding unread MCP pages requires the current scan id and a successful replacement', async (context) => {
  const report = { performance: { findings: [{ message: 'a'.repeat(15000) }] } };
  const { commands } = mockedChecks(context, [report, {}, {}]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  const scan = (args: object) => send(call(2, 'loadwise_check', args));
  const first = await scan({});
  const page: ReportPage = JSON.parse(textOf(first, 0));
  for (const discardReportId of [false, '', 'wrong-id']) {
    assert.equal((await scan({ discardReportId })).isError, true);
  }
  assert.equal((await scan({ discardReportId: page.id, limit: -1 })).isError, true);
  assert.equal((await scan({})).isError, true);
  assert.equal(commands.length, 1);
  assert.equal((await scan({ discardReportId: page.id })).isError, false);
  assert.equal((await scan({ discardReportId: page.id })).isError, true);
  assert.equal(commands.length, 2);
});

test('MCP keeps the last page retryable until the next successful check', async (context) => {
  const report = { reliability: { findings: [{ message: 'r'.repeat(18000) }] } };
  mockedChecks(context, [report, {}]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  const first: ReportPage = JSON.parse(textOf(await send(call(2, 'loadwise_check', {})), 0));
  assert.ok(first.nextOffset);
  const read = () => send(call(3, 'loadwise_read_report', { id: first.id, offset: first.nextOffset }));
  const last = await read();
  const retry = await read();
  assert.equal(retry.isError, false);
  assert.deepEqual(retry, last);
  const final: ReportPage = JSON.parse(textOf(last, 0));
  assert.equal(final.nextOffset, null);
  assert.deepEqual(JSON.parse(first.text + final.text).report, report);
  await send(call(4, 'loadwise_check', {}));
  assert.equal((await read()).isError, true);
});

test('oversized MCP reports give recovery instructions without forwarding scanner diagnostics', async (context) => {
  const overflow = overflowMessage(['check', '--json']).trimEnd();
  mockedChecks(context, [new Error('private diagnostic\n' + overflow)]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  const result = await send(call(2, 'loadwise_check', {}));
  assert.equal(result.isError, true);
  assert.match(textOf(result, 0), /loadwise check --json.*same scope.*agent verify/);
  assert.doesNotMatch(textOf(result, 0), /private diagnostic/);
});

test('a one-rule MCP summary preserves every finding across many Unicode pages', async (context) => {
  const findings = Array.from({ length: 2000 }, (_, index) => ({
    id: String(index),
    file: `src/📦-${index}.ts`,
    ruleId: `rule-${index % 10}`,
    impactLevel: 'high',
    message: '📦'.repeat(index % 31),
  }));
  const report = { performance: { findings } };
  mockedChecks(context, [report]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  let page: ReportPage = JSON.parse(textOf(await send(call(2, 'loadwise_check', { limit: 1 })), 0));
  let document = page.text;
  const { id } = page;
  while (page.nextOffset !== null) {
    assert.equal(page.nextOffset, document.length);
    const reply = await send(call(3, 'loadwise_read_report', { id, offset: page.nextOffset }));
    page = JSON.parse(textOf(reply, 0));
    assert.ok(page.text.length > 0);
    document += page.text;
  }
  assert.equal(document.length, page.totalLength);
  assert.deepEqual(JSON.parse(document).report, report);
});

test('large MCP checks summarize reported findings without truncating the pages', async (context) => {
  const findings = Array.from({ length: 75 }, (_, index) => ({
    ruleId: index < 60 ? 'first' : 'second',
    impactLevel: index < 50 ? 'critical' : 'high',
    message: 'x'.repeat(160),
  }));
  const report = {
    reliability: { findings },
    performance: null,
    accessibility: null,
    _coverage: {
      reliability: { status: 'incomplete', exitCode: 2 },
      accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' },
    },
  };
  const { commands } = mockedChecks(context, [report]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  for (const invalid of [{ minImpact: 'huge' }, { limit: 0 }, { limit: 1.5 }, { limit: 1000 }]) {
    assert.equal((await send(call(2, 'loadwise_check', invalid))).isError, true);
  }
  const first = await send(call(3, 'loadwise_check', { uncommitted: true, minImpact: 'high', limit: 1 }));
  assert.equal(first.isError, false);
  assert.equal(commands.length, 1);
  assert.ok(commands[0].includes('--uncommitted'));
  assert.equal(commands[0][commands[0].indexOf('--min-impact') + 1], 'high');
  const summary = JSON.parse(textOf(first, 2));
  assert.deepEqual(summary.byChecker, { reliability: 75 });
  assert.deepEqual(summary.incompleteCheckers, ['performance', 'reliability']);
  assert.deepEqual(summary.notApplicableCheckers, ['accessibility']);
  assert.deepEqual(summary.byImpact, { critical: 50, high: 25 });
  assert.deepEqual(summary.topRules, [{ ruleId: 'first', count: 60 }]);
  assert.equal(summary.distinctRules, 2);
  const page: ReportPage = JSON.parse(textOf(first, 0));
  assert.equal(page.text.length, 12000);
  assert.ok(page.nextOffset);
  const last = await send(call(4, 'loadwise_read_report', { id: page.id, offset: page.nextOffset }));
  assert.deepEqual(JSON.parse(page.text + JSON.parse(textOf(last, 0)).text).report, report);
});

test('MCP summary skips oversized rule IDs without losing shorter rules or skipped coverage', async (context) => {
  const report = { reliability: { findings: [{ ruleId: 'r'.repeat(16000) }, { ruleId: 'short' }], skippedFiles: 1 } };
  mockedChecks(context, [report]);
  const send = openSession(context, tempProject(context));
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  const first = await send(call(2, 'loadwise_check', {}));
  const summary = textOf(first, 2);
  assert.ok(summary.length < 12000);
  assert.equal(JSON.parse(summary).distinctRules, 2);
  assert.deepEqual(JSON.parse(summary).topRules, [{ ruleId: 'short', count: 1 }]);
  assert.deepEqual(JSON.parse(summary).incompleteCheckers, ['reliability']);
  assert.ok(JSON.parse(textOf(first, 0)).nextOffset);
});

test('an active session can scan its project, read all pages and keep project files intact', async (context) => {
  const base = process.platform === 'win32' ? path.join(os.tmpdir(), 'AI-Work') : os.tmpdir();
  await fs.mkdir(base, { recursive: true });
  const project = createTempDirectory('loadwise-mcp-scan-', base);
  context.after(() => removeTempDirectory(project));
  await fs.writeFile(path.join(project, 'tsconfig.json'), '{}');
  await fs.writeFile(path.join(project, 'loadwise.config.json'), reviewFirstOptInConfig);
  const source = await fs.readFile(packagePath('examples/slow.ts'), 'utf8');
  const files = Array.from({ length: 10 }, (_, index) => path.join(project, `example-${index}.ts`));
  await Promise.all(files.map((file) => fs.writeFile(file, source)));
  const send = openSession(context, project);
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  for (const invalid of [{ directory: '..' }, { online: true }, { checkers: [] }, { checkers: ['--fix'] }]) {
    assert.equal((await send(call(2, 'loadwise_check', invalid))).isError, true);
  }
  const first = await send(call(3, 'loadwise_check', { checkers: ['performance'] }));
  assert.equal(first.isError, false);
  assert.match(textOf(first, 1), /false positives, skipped coverage/);
  assert.match(textOf(first, 1), /let the user decide before editing/);
  let page: ReportPage = JSON.parse(textOf(first, 0));
  assert.ok(page.nextOffset !== null && page.nextOffset > 0);
  let document = page.text;
  const { id } = page;
  while (page.nextOffset !== null) {
    const reply = await send(call(4, 'loadwise_read_report', { id, offset: page.nextOffset }));
    page = JSON.parse(textOf(reply, 0));
    document += page.text;
  }
  const event: ReportEvent = JSON.parse(document);
  assert.equal(textOf(await send(call(5, 'loadwise_read_report', { id, offset: 0 })), 0), textOf(first, 0));
  assert.equal(event.exitCode, 1);
  assert.doesNotMatch(event.notes, /Loadwise agent review:/);
  assert.deepEqual(Object.keys(event.report), ['performance']);
  assert.equal(event.report['performance']?.findings.length, files.length * 3);
  const [firstFile] = files;
  assert.ok(firstFile);
  assert.equal(await fs.readFile(firstFile, 'utf8'), source);
  assert.deepEqual(await pendingReviews(project), []);
  const [, foreign] = await exchange(project, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_read_report', { id }),
  ]);
  assert.ok(foreign);
  assert.equal(resultOf(foreign).isError, true);
});

test('MCP reports the same editor dismissal as the CLI', async (context) => {
  const project = tempProject(context, {
    'tsconfig.json': '{"compilerOptions":{"jsx":"preserve"}}',
    'card.tsx': 'export const Card = () => <img src="logo.png"/>;',
    '.loadwise/dismissed.json': '[{"file":"card.tsx","ruleId":"a11y-img-missing-alt"}]',
  });
  const send = openSession(context, project);
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  const result = await send(call(2, 'loadwise_check', { checkers: ['accessibility'] }));
  assert.equal(result.isError, false);
  const event: ReportEvent = JSON.parse(textOf(result, 0));
  assert.equal(event.exitCode, 0);
  assert.deepEqual(event.report['accessibility']?.findings, []);
  assert.match(event.notes, /Dismissed 1 finding via \.loadwise\/dismissed\.json/);
});

test('a ping sent during a running scan is answered before the scan finishes', async (context) => {
  const project = tempProject(context, {
    'tsconfig.json': '{}',
    'example.ts': await fs.readFile(packagePath('examples/slow.ts'), 'utf8'),
  });
  const input = new PassThrough();
  const output = new PassThrough();
  const replies = createInterface({ input: output })[Symbol.asyncIterator]();
  const server = runReviewMcp(project, input, output);
  const nextId = async () => {
    const { value } = await replies.next();
    assert.ok(value);
    return JSON.parse(value).id;
  };
  input.write(JSON.stringify(request(1, 'initialize', { protocolVersion: '2025-11-25' })) + '\n');
  assert.equal(await nextId(), 1);
  input.write(JSON.stringify(call(2, 'loadwise_check', { checkers: ['performance'] })) + '\n');
  input.write(JSON.stringify(request(3, 'ping')) + '\n');
  assert.deepEqual([await nextId(), await nextId()], [3, 2]);
  input.end();
  assert.equal(await server, 0);
  output.end();
});

test('MCP paginates the same workspace-scoped changed-line findings as the offline CLI', async (context) => {
  const source = await fs.readFile(packagePath('examples/slow.ts'), 'utf8');
  const project = tempProject(context, {
    'package.json': '{"workspaces":["packages/*"]}',
    'packages/app/package.json': '{"name":"app"}',
    'packages/app/tsconfig.json': '{"include":["*.ts"]}',
    'packages/app/existing.ts': source,
    'loadwise.config.json': reviewFirstOptInConfig,
    'packages/other/package.json': '{"name":"other"}',
    'packages/other/tsconfig.json': '{"include":["*.ts"]}',
    'packages/other/existing.ts': source,
    'packages/broken/package.json': '{malformed unrelated workspace',
  });
  const outside = tempProject(context, { 'package.json': '{"name":"outside"}', 'tsconfig.json': '{}' });
  function git(...args: string[]) {
    const result = spawnSync('git', args, { cwd: project, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  git('init', '-q');
  git('add', '.');
  git('-c', 'user.email=test@example.invalid', '-c', 'user.name=Test', 'commit', '-qm', 'base');
  const changed = Array.from({ length: 10 }, (_, index) => `changed-${index}.ts`);
  for (const file of changed) await fs.writeFile(path.join(project, 'packages', 'app', file), source);
  await fs.writeFile(path.join(project, 'packages', 'other', 'outside-scope.ts'), source);
  git('add', '--', 'packages/app/changed-0.ts');

  const send = openSession(context, project);
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  for (const invalid of [
    { staged: true, changedSince: 'HEAD' },
    { staged: 'true' },
    { changedSince: '--help' },
    { changedSince: ' ' },
    { workspace: [] },
    { workspace: [outside] },
  ]) {
    assert.equal((await send(call(2, 'loadwise_check', invalid))).isError, true);
  }

  const scope = { checkers: ['performance'], workspace: ['app'] };
  async function readReport(first: McpResult): Promise<ReportEvent> {
    assert.equal(first.isError, false, textOf(first, 0));
    const initial: ReportEvent | ReportPage = JSON.parse(textOf(first, 0));
    if ('report' in initial) return initial;
    let page = initial;
    const { id } = page;
    let document = page.text;
    while (page.nextOffset !== null) {
      const next = await send(call(4, 'loadwise_read_report', { id, offset: page.nextOffset }));
      assert.equal(next.isError, false, textOf(next, 0));
      page = JSON.parse(textOf(next, 0));
      document += page.text;
    }
    return JSON.parse(document);
  }
  const first = await send(call(3, 'loadwise_check', { ...scope, uncommitted: true }));
  assert.equal(first.isError, false, textOf(first, 0));
  const page: ReportPage = JSON.parse(textOf(first, 0));
  assert.ok(page.nextOffset !== null && page.nextOffset > 0, textOf(first, 0));
  const event = await readReport(first);
  const direct = spawnSync(
    process.execPath,
    [
      packagePath('dist/bin/loadwise.js'),
      'check',
      '--json',
      '--only',
      'perf',
      '--uncommitted',
      '--workspace',
      './packages/app',
    ],
    { cwd: project, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(direct.status, 1, direct.stderr);
  assert.equal(event.exitCode, direct.status);
  assert.deepEqual(event.report, JSON.parse(direct.stdout));

  function fileNames(report: ReportEvent): Set<string> {
    const items = report.report.performance?.findings;
    assert.ok(items?.length);
    return new Set(
      items.map((item) => {
        assert.ok(isRecord(item) && typeof item.file === 'string');
        return path.basename(item.file);
      }),
    );
  }
  assert.deepEqual(fileNames(event), new Set(changed));
  const staged = await readReport(await send(call(5, 'loadwise_check', { ...scope, staged: true })));
  assert.deepEqual(fileNames(staged), new Set(['changed-0.ts']));
  const since = await readReport(
    await send(call(6, 'loadwise_check', { ...scope, changedSince: 'HEAD@{0 seconds ago}' })),
  );
  assert.deepEqual(fileNames(since), new Set(changed));
});

test('MCP rejects a declared workspace linked outside the configured project', async (context) => {
  const project = tempProject(context, { 'package.json': '{"workspaces":["linked"]}' });
  const outside = tempProject(context, { 'package.json': '{malformed outside workspace', 'tsconfig.json': '{}' });
  await fs.symlink(outside, path.join(project, 'linked'), process.platform === 'win32' ? 'junction' : 'dir');
  const [, reply] = await exchange(project, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_check', { workspace: ['linked'] }),
  ]);
  assert.ok(reply);
  const result = resultOf(reply);
  assert.equal(result.isError, true);
  assert.match(textOf(result, 0), /Workspace packages must stay within the configured project/);
});

test('paginated handoffs, history and verification retain partial outcomes and checker identity', async (context) => {
  const project = tempProject(context, {});
  const variable = process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
  const previous = process.env[variable];
  process.env[variable] = tempProject(context, {}, { isolate: false });
  context.after(() => {
    if (previous === undefined) delete process.env[variable];
    else process.env[variable] = previous;
  });
  enableHistory(project);
  const applied = { checker: 'perf', id: 'same', ruleId: 'array-repeated-membership', message: 'Use a set' };
  const failed = { checker: 'perf', id: 'refused', reason: 'File changed during review' };
  const other = { checker: 'rel', id: 'same', ruleId: 'floating-promise' };
  const receipt = checkerHistory(project, project, 'perf');
  assert.ok(receipt);
  receipt.begin();
  receipt.accept(applied);
  receipt.finish([], [failed]);
  saveReviewOutcomes(project, [{ ...applied, status: 'verified', evidence: 'Compared the previous implementation.' }]);
  const event = {
    version: 1,
    command: 'fix',
    directory: project,
    exitCode: 2,
    notes: 'ملاحظة 🧭'.repeat(3100),
    report: { applied: [applied], manual: [], pendingReview: [], failed: [failed] },
  };
  const file = await savePendingReview(project, JSON.stringify(event));
  const id = path.basename(path.dirname(file));
  const send = openSession(context, project);
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  let document = '';
  let offset: number | null = 0;
  while (offset !== null) {
    const result = await send(call(2, 'loadwise_read_report', { id, offset }));
    const page: ReportPage = JSON.parse(textOf(result, 0));
    document += page.text;
    assert.ok(page.nextOffset === null || page.nextOffset > offset);
    offset = page.nextOffset;
  }
  assert.deepEqual(JSON.parse(document), event);
  await fs.writeFile(path.join(project, 'paged.json'), document);
  await fs.writeFile(path.join(project, 'history.json'), JSON.stringify(historyReport(project, [])));
  await fs.writeFile(
    path.join(project, 'scan.json'),
    JSON.stringify({
      reliability: { findings: [other] },
      _coverage: { reliability: { status: 'incomplete', exitCode: 2 } },
    }),
  );
  const verify = async (decisions: object[]) => {
    await fs.writeFile(path.join(project, 'outcomes.json'), JSON.stringify({ outcomes: decisions }));
    const result = spawnSync(
      process.execPath,
      [
        packagePath('dist/bin/loadwise.js'),
        'agent',
        'verify',
        '--outcomes',
        'outcomes.json',
        'history.json',
        'scan.json',
        'paged.json',
        file,
      ],
      { cwd: project, encoding: 'utf8' },
    );
    assert.equal(result.status, 1, result.stderr);
    return JSON.parse(result.stdout);
  };
  const missing = await verify([]);
  assert.equal(missing.expected, 3);
  assert.equal(missing.reviewed, 0);
  assert.equal(missing.missing.length, 3);
  const current = await verify(
    [applied, failed, other].map(({ checker, id }) => ({
      checker,
      id,
      status: 'deferred',
      evidence: 'Review the remaining changes against the full project.',
    })),
  );
  assert.equal(current.reviewed, 3);
  assert.equal(current.complete, false);
  assert.deepEqual(current.unavailable, [{ source: 'scan.json', checker: 'rel' }]);
  assert.ok(current.failedApplications.some(({ reason }: { reason: string }) => reason === failed.reason));
});

test('MCP processes mixed line endings within a single chunk in order', async () => {
  const messages = [1, 2, 3, 4].map((id) => JSON.stringify(request(id, 'ping')));
  const replies = await exchange(process.cwd(), [
    messages[0] + '\r' + messages[1] + '\n' + messages[2] + '\r\n' + messages[3],
  ]);
  assert.deepEqual(
    replies.map(({ id }) => id),
    [1, 2, 3, 4],
  );
});

test('MCP rejects an oversized line before its newline, drains it and accepts a split UTF-8 message', async () => {
  const input = new PassThrough();
  let transcript = '';
  const output = new Writable({
    write(chunk, _encoding, done) {
      transcript += chunk;
      done();
    },
  });
  const server = runReviewMcp(process.cwd(), input, output);
  const limit = 4 * 1024 * 1024;
  input.write(Buffer.alloc(limit, 'a'));
  input.write('b');
  await new Promise<void>((resolve) => setImmediate(resolve));
  const beforeNewline = transcript;
  const next = Buffer.from('ignored\r\n' + JSON.stringify({ jsonrpc: '2.0', id: 'é', method: 'ping' }));
  const split = next.indexOf('é') + 1;
  input.write(next.subarray(0, split));
  input.end(next.subarray(split));
  assert.equal(await server, 0);
  assert.match(beforeNewline, /exceeds maximum allowed size/);
  const replies = transcript.trimEnd().split('\n');
  assert.equal(replies.length, 2);
  assert.equal(JSON.parse(replies[1]).id, 'é');
});

test('MCP trims Git refs before rejecting option-like arguments', async () => {
  const replies = await exchange(process.cwd(), [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_check', { changedSince: '  --help  ' }),
  ]);
  const result = resultOf(replyAt(replies, 1));
  assert.equal(result.isError, true);
  assert.match(textOf(result, 0), /changedSince must be a nonempty Git ref/);
});

test('MCP negotiates the client protocol and keeps notifications and diagnostics out of stdout', async () => {
  const replies = await exchange(process.cwd(), [
    '{',
    request(1, 'tools/list'),
    request(2, 'initialize', { protocolVersion: '2025-06-18' }),
    request(undefined, 'notifications/initialized'),
    request(3, 'tools/list'),
    request(4, 'ping'),
    request(5, 'unrecognized'),
    call(6, 'run_fix', {}),
    request(7, 'initialize', { protocolVersion: 'unknown' }),
  ]);
  assert.equal(replies.length, 8);
  assert.equal(errorCodeOf(replyAt(replies, 0)), -32700);
  assert.equal(errorCodeOf(replyAt(replies, 1)), -32002);
  assert.equal(resultOf(replyAt(replies, 2)).protocolVersion, '2025-06-18');
  assert.deepEqual(
    resultOf(replyAt(replies, 3)).tools?.map((tool) => tool.name),
    ['loadwise_check', 'loadwise_list_reports', 'loadwise_read_report'],
  );
  assert.deepEqual(resultOf(replyAt(replies, 4)), {});
  assert.equal(errorCodeOf(replyAt(replies, 5)), -32601);
  assert.equal(errorCodeOf(replyAt(replies, 6)), -32602);
  assert.equal(resultOf(replyAt(replies, 7)).protocolVersion, '2025-11-25');
});

test('modern MCP clients discover read-only tools and call them without an initialize handshake', async () => {
  const key = 'io.modelcontextprotocol/protocolVersion';
  const meta = { _meta: { [key]: '2026-07-28' } };
  const replies = await exchange(process.cwd(), [
    request(1, 'server/discover', meta),
    request(5, 'ping', meta),
    request(2, 'tools/list', meta),
    request(3, 'tools/call', { ...meta, name: 'loadwise_read_report', arguments: { id: '../another' } }),
    request(4, 'server/discover', { _meta: { [key]: 'unknown' } }),
  ]);
  // A tool call is answered after the requests that arrive while it runs, so replies are matched by id.
  const [discover, tools, callResult, unsupported] = [1, 2, 3, 4].map((id) => replies.find((reply) => reply.id === id));
  assert.ok(discover && tools && callResult && unsupported);
  const ping = replies.find((reply) => reply.id === 5);
  assert.ok(ping);
  assert.equal(resultOf(ping).resultType, 'complete');
  assert.ok(resultOf(discover).supportedVersions?.includes('2026-07-28'));
  assert.equal(resultOf(discover)._meta?.['io.modelcontextprotocol/serverInfo']?.name, 'loadwise');
  assert.equal(resultOf(tools).resultType, 'complete');
  assert.ok(resultOf(tools).tools?.every((tool) => tool.annotations.readOnlyHint));
  assert.equal(resultOf(callResult).isError, true);
  assert.equal(errorCodeOf(unsupported), -32022);
});

test('tools read only original validated receipts from the configured package without consuming them', async (context) => {
  const base = process.platform === 'win32' ? path.join(os.tmpdir(), 'AI-Work') : os.tmpdir();
  await fs.mkdir(base, { recursive: true });
  const scratch = createTempDirectory('loadwise-mcp-', base);
  const variable = process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
  const previous = process.env[variable];
  process.env[variable] = scratch;
  context.after(() => {
    if (previous === undefined) delete process.env[variable];
    else process.env[variable] = previous;
    removeTempDirectory(scratch);
  });
  const selectedProject = path.join(scratch, 'selected');
  const otherProject = path.join(scratch, 'other');
  const projects = [selectedProject, otherProject];
  const receipts: Receipt[] = [];
  for (const directory of projects) {
    await fs.mkdir(directory);
    await fs.writeFile(path.join(directory, 'package.json'), '{}');
    const event: ReceiptEvent = {
      version: 1,
      command: 'fix',
      directory,
      report: { applied: [{ text: 'line one\nline two' }] },
    };
    const receipt = await savePendingReview(directory, JSON.stringify(event));
    receipts.push({ id: path.basename(path.dirname(receipt)), file: receipt, event });
  }
  const [local, foreign] = receipts;
  assert.ok(local && foreign);
  const [, list, read, outside, traversal, extra] = await exchange(selectedProject, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_list_reports', {}),
    call(3, 'loadwise_read_report', { id: local.id }),
    call(4, 'loadwise_read_report', { id: foreign.id }),
    call(5, 'loadwise_read_report', { id: foreign.file }),
    call(6, 'loadwise_list_reports', { directory: otherProject }),
  ]);
  assert.ok(list && read && outside && traversal && extra);
  assert.deepEqual(JSON.parse(textOf(resultOf(list), 0)), { reports: [{ id: local.id }] });
  assert.deepEqual(JSON.parse(textOf(resultOf(read), 0)), local.event);
  assert.ok([outside, traversal, extra].every((reply) => resultOf(reply).isError));
  assert.deepEqual(await pendingReviews(selectedProject), [local.file]);
  const large = { ...local.event, report: { note: '🥘'.repeat(9000) } };
  const largeFile = await savePendingReview(selectedProject, JSON.stringify(large));
  const id = path.basename(path.dirname(largeFile));
  const initialize = request(1, 'initialize', { protocolVersion: '2025-11-25' });
  const [, ordered, first] = await exchange(selectedProject, [
    initialize,
    call(2, 'loadwise_list_reports', {}),
    call(3, 'loadwise_read_report', { id }),
  ]);
  assert.ok(ordered && first);
  const listing: ReportListing = JSON.parse(textOf(resultOf(ordered), 0));
  assert.deepEqual(
    listing.reports.map((report) => report.id),
    [id, local.id],
  );
  const firstPage: ReportPage = JSON.parse(textOf(resultOf(first), 0));
  const openFile = fs.open;
  const openSpy = context.mock.method(fs, 'open', openFile);
  const [, cachedFirst, split, invalid, cachedLast] = await exchange(selectedProject, [
    initialize,
    call(2, 'loadwise_read_report', { id }),
    call(3, 'loadwise_read_report', { id, offset: JSON.stringify(large).indexOf('🥘') + 1 }),
    call(4, 'loadwise_read_report', { id, offset: firstPage.totalLength }),
    call(5, 'loadwise_read_report', { id, offset: firstPage.nextOffset }),
  ]);
  assert.ok(cachedFirst && split && invalid && cachedLast);
  assert.ok(resultOf(split).isError && resultOf(invalid).isError);
  assert.equal(openSpy.mock.calls.filter(({ arguments: [file] }) => file === largeFile).length, 1);
  openSpy.mock.restore();
  assert.deepEqual(
    JSON.parse(JSON.parse(textOf(resultOf(cachedFirst), 0)).text + JSON.parse(textOf(resultOf(cachedLast), 0)).text),
    large,
  );
  const [, second, negative, beyond] = await exchange(selectedProject, [
    initialize,
    call(2, 'loadwise_read_report', { id, offset: firstPage.nextOffset }),
    call(3, 'loadwise_read_report', { id, offset: -1 }),
    call(4, 'loadwise_read_report', { id, offset: firstPage.totalLength }),
  ]);
  assert.ok(second && negative && beyond);
  const secondPage: ReportPage = JSON.parse(textOf(resultOf(second), 0));
  assert.equal(secondPage.nextOffset, null);
  assert.deepEqual(JSON.parse(firstPage.text + secondPage.text), large);
  assert.ok(resultOf(negative).isError && resultOf(beyond).isError);
  await fs.copyFile(foreign.file, local.file);
  const [, replaced] = await exchange(selectedProject, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_read_report', { id: local.id }),
  ]);
  assert.ok(replaced);
  assert.equal(resultOf(replaced).isError, true);

  // Start the emoji run at an odd UTF-16 offset, where the old 12000-unit cut splits it, whatever the temp path length.
  const emojiOffset = JSON.stringify({ ...local.event, report: { note: '🥘' } }).indexOf('🥘');
  const shifted = { ...local.event, report: { note: (emojiOffset % 2 === 1 ? '' : 'a') + '🥘'.repeat(9000) } };
  assert.equal(JSON.stringify(shifted).indexOf('🥘') % 2, 1);
  const shiftedFile = await savePendingReview(selectedProject, JSON.stringify(shifted));
  const shiftedId = path.basename(path.dirname(shiftedFile));
  const [, shiftedFirst] = await exchange(selectedProject, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_read_report', { id: shiftedId }),
  ]);
  assert.ok(shiftedFirst);
  const shiftedFirstPage: ReportPage = JSON.parse(textOf(resultOf(shiftedFirst), 0));
  assert.ok(!/[\uD800-\uDBFF]$/.test(shiftedFirstPage.text));
  const [, shiftedSecond] = await exchange(selectedProject, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_read_report', { id: shiftedId, offset: shiftedFirstPage.nextOffset }),
  ]);
  assert.ok(shiftedSecond);
  const shiftedSecondPage: ReportPage = JSON.parse(textOf(resultOf(shiftedSecond), 0));
  assert.ok(!/^[\uDC00-\uDFFF]/.test(shiftedSecondPage.text));
  assert.deepEqual(JSON.parse(shiftedFirstPage.text + shiftedSecondPage.text), shifted);
});

test('an unreadable inbox is reported as an inbox failure', async (context) => {
  const project = tempProject(context, { 'package.json': '{}' });
  const send = openSession(context, project);
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  await fs.rm(project, { recursive: true, force: true });
  const listing = await send(call(2, 'loadwise_list_reports', {}));
  assert.equal(listing.isError, true);
  assert.equal(textOf(listing, 0), 'Could not read the private Loadwise inbox for this project.');
});
