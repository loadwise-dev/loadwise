import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const subcommands = [
  'init',
  'instructions',
  'prompt',
  'pending',
  'history',
  'verify',
  'triage',
  'forget',
  'verdicts',
  'mcp',
] as const;

export const agentCommands = subcommands.map((command) => `agent ${command}`);

const MCP_TIMEOUT_MS = 30_000;
const PROTOCOL_VERSION = '2025-11-25';

export function mcpArguments(project: string, config: string): string[] {
  const server = JSON.parse(config);
  assert.equal(server.type, 'stdio');
  assert.ok(path.isAbsolute(server.command), 'Expected an absolute MCP command');
  const executable = fs.realpathSync.native(server.command);
  assert.equal(executable, fs.realpathSync.native(process.execPath), 'Wrong Node executable');
  const cli = path.join(project, 'node_modules', 'loadwise', 'dist', 'bin', 'loadwise.js');
  assert.deepEqual(server.args, [cli, 'agent', 'mcp', project]);
  return server.args;
}

function checkMcp(project: string, config: string): void {
  const args = mcpArguments(project, config);
  const requests = [
    {
      id: 1,
      method: 'initialize',
      params: { protocolVersion: PROTOCOL_VERSION, capabilities: {}, clientInfo: { name: 'pack-smoke', version: '1' } },
    },
    { method: 'notifications/initialized' },
    { id: 2, method: 'tools/list' },
  ];
  const response = spawnSync(process.execPath, args, {
    cwd: project,
    env: { ...process.env, HOME: project, USERPROFILE: project, LOCALAPPDATA: project, XDG_STATE_HOME: project },
    encoding: 'utf8',
    timeout: MCP_TIMEOUT_MS,
    input: requests.map((request) => JSON.stringify({ jsonrpc: '2.0', ...request })).join('\n') + '\n',
  });
  if (response.error) throw response.error;
  assert.equal(response.status, 0, response.stderr);
  verifyMcpOutput(response.stdout);
}

export function verifyMcpOutput(stdout: string): void {
  const messages = stdout
    .trim()
    .split(/\r?\n/)
    .map((line) => JSON.parse(line));
  const handshake = messages.find((message) => message.id === 1)?.result;
  assert.equal(handshake?.serverInfo?.name, 'loadwise');
  assert.equal(handshake?.protocolVersion, PROTOCOL_VERSION);
  const tools = messages.find((message) => message.id === 2)?.result?.tools;
  assert.ok(Array.isArray(tools), 'MCP tools/list must return a tools array');
  for (const name of ['loadwise_check', 'loadwise_list_reports', 'loadwise_read_report']) {
    assert.ok(
      tools.some((tool) => tool?.name === name),
      'Missing packaged MCP tool ' + name,
    );
  }
}

export function verifyVerdictOutput(listing: string, stats: string): void {
  assert.ok(Array.isArray(JSON.parse(listing).verdicts), 'Expected a verdicts array');
  const report = JSON.parse(stats);
  assert.ok(Array.isArray(report.rules), 'Expected a rules array');
  assert.ok(Array.isArray(report.modelSuggestions), 'Expected a modelSuggestions array');
}

export function checkAgentCommands(
  project: string,
  run: (args: string[], expected?: number, cwd?: string) => string,
): void {
  const fixture = fs.mkdtempSync(path.join(project, 'agent-fixture-'));
  fs.writeFileSync(path.join(fixture, 'package.json'), '{"private":true}');
  const agent = (command: (typeof subcommands)[number], ...options: string[]) =>
    run(['agent', command, ...options], 0, fixture);

  const starter = JSON.parse(agent('init', '--print-config'));
  assert.deepEqual(starter.rules, {});
  agent('init', '--write-config');
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(fixture, 'loadwise.config.json'), 'utf8')), starter);
  for (const mode of ['ask', 'auto']) {
    agent('init', '--mode', mode, '--tools', 'codex', '--no-edit-hooks', '--no-mcp');
    assert.ok(fs.readFileSync(path.join(fixture, 'AGENTS.md'), 'utf8').includes('Mode: ' + mode));
    assert.equal(fs.readFileSync(path.join(fixture, 'CLAUDE.md'), 'utf8').trim(), '@AGENTS.md');
  }
  assert.match(agent('instructions'), /loadwise agent verify/);
  assert.match(agent('prompt', '--pr', '--checkers', 'perf'), /loadwise check --only perf --changed-since/);
  assert.ok(Array.isArray(JSON.parse(agent('pending')).files));
  const history = JSON.parse(agent('history', 'sec'));
  assert.ok(Array.isArray(history.runs) && Array.isArray(history.reviews));

  fs.writeFileSync(path.join(fixture, 'outcomes.json'), JSON.stringify({ outcomes: [] }));
  fs.writeFileSync(path.join(fixture, 'report.json'), JSON.stringify({ scannedFiles: 1, findings: [] }));
  const result = JSON.parse(agent('verify', '--checker', 'sec', '--outcomes', 'outcomes.json', 'report.json'));
  assert.equal(result.complete, true);
  // Triage scans, and a directory with no sources makes every checker incomplete (exit 2).
  fs.writeFileSync(path.join(fixture, 'index.js'), 'export const answer = 42;\n');
  assert.ok(Array.isArray(JSON.parse(agent('triage', '--json')).findings));
  agent('forget');
  verifyVerdictOutput(agent('verdicts', 'list', '--json'), agent('verdicts', 'stats', '--json'));
  checkMcp(project, agent('mcp', project, '--print-config'));
}
