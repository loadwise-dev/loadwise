import assert from 'node:assert/strict';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { createTempDirectory, removeTempDirectory, tempProject } from '../temp-project.js';
import { packagePath } from '../../../lib/shared/package-root.js';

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

interface ReportEvent {
  exitCode: number;
  notes: string;
  report: Record<string, { findings: unknown[] } | undefined>;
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
// The real command, as an agent starts it.
function startServer(directory: string) {
  const child = spawn(process.execPath, [packagePath('dist/bin/loadwise.js'), 'agent', 'mcp', directory], {
    stdio: ['pipe', 'pipe', 'inherit'],
    windowsHide: true,
  });
  const exited = new Promise<number | null>((resolve) => child.once('close', resolve));
  return { input: child.stdin, output: child.stdout, exited };
}

async function exchange(directory: string, lines: readonly (string | JsonRpcRequest)[]): Promise<McpReply[]> {
  const server = startServer(directory);
  let transcript = '';
  server.output.setEncoding('utf8').on('data', (chunk) => (transcript += chunk));
  server.input.end(lines.map((line) => (typeof line === 'string' ? line : JSON.stringify(line)) + '\n').join(''));
  assert.equal(await server.exited, 0);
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
  const server = startServer(project);
  const replies = createInterface({ input: server.output })[Symbol.asyncIterator]();
  context.after(async () => {
    server.input.end();
    await server.exited;
  });
  return async (message: JsonRpcRequest): Promise<McpResult> => {
    server.input.write(JSON.stringify(message) + '\n');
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
  assert.equal(textOf(await send(call(5, 'loadwise_read_report', { id, offset: 0 })), 0), textOf(first, 0));
  assert.equal(event.exitCode, 1);
  assert.doesNotMatch(event.notes, /Loadwise agent review:/);
  assert.deepEqual(Object.keys(event.report), ['performance']);
  assert.equal(event.report['performance']?.findings.length, files.length * 3);
  const [firstFile] = files;
  assert.ok(firstFile);
  assert.equal(await fs.readFile(firstFile, 'utf8'), source);
  assert.equal(textOf(await send(call(6, 'loadwise_list_reports', {})), 0), '{"reports":[]}');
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
  const { input, output, exited } = startServer(project);
  const replies = createInterface({ input: output })[Symbol.asyncIterator]();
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
  assert.equal(await exited, 0);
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
        assert.ok(typeof item === 'object' && item !== null && 'file' in item && typeof item.file === 'string');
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
  const { input, output, exited } = startServer(process.cwd());
  let transcript = '';
  const refused = new Promise<void>((resolve) =>
    output.setEncoding('utf8').on('data', (chunk) => {
      transcript += chunk;
      if (transcript.includes('\n')) resolve();
    }),
  );
  input.write(Buffer.alloc(4 * 1024 * 1024, 'a'));
  input.write('b');
  await refused;
  assert.match(transcript, /exceeds maximum allowed size/);
  const next = Buffer.from('ignored\r\n' + JSON.stringify({ jsonrpc: '2.0', id: 'é', method: 'ping' }));
  const split = next.indexOf('é') + 1;
  input.write(next.subarray(0, split));
  input.end(next.subarray(split));
  assert.equal(await exited, 0);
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

test('an unreadable inbox is reported as an inbox failure', async (context) => {
  const project = tempProject(context, { 'package.json': '{}' });
  const send = openSession(context, project);
  await send(request(1, 'initialize', { protocolVersion: '2025-11-25' }));
  await fs.rm(project, { recursive: true, force: true });
  const listing = await send(call(2, 'loadwise_list_reports', {}));
  assert.equal(listing.isError, true);
  assert.equal(textOf(listing, 0), 'Could not read the private Loadwise inbox for this project.');
});

test('MCP names a workspace selector that matches no package', async (context) => {
  const project = tempProject(context, {
    'package.json': '{"workspaces":["api"]}',
    'api/package.json': '{"name":"api"}',
  });
  const [, reply] = await exchange(project, [
    request(1, 'initialize', { protocolVersion: '2025-11-25' }),
    call(2, 'loadwise_check', { workspace: ['nope'] }),
  ]);
  assert.ok(reply);
  const result = resultOf(reply);
  assert.equal(result.isError, true);
  assert.match(textOf(result, 0), /--workspace nope matches no workspace package\. Available: api\./);
});
