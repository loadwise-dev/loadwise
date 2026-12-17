import assert from 'node:assert/strict';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { PassThrough, Readable, Writable } from 'node:stream';
import { createInterface } from 'node:readline';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { createTempDirectory, removeTempDirectory, tempProject } from '../temp-project.js';
import { packagePath } from '../../../lib/shared/package-root.js';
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
  assert.equal((await send(call(5, 'loadwise_read_report', { id, offset: 0 }))).isError, true);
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
  const [, cachedFirst, cachedLast] = await exchange(selectedProject, [
    initialize,
    call(2, 'loadwise_read_report', { id }),
    call(3, 'loadwise_read_report', { id, offset: firstPage.nextOffset }),
  ]);
  assert.ok(cachedFirst && cachedLast);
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
