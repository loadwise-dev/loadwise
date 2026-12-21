// Compares `loadwise-engine check` (one Go process) with the Node CLI on the Go engine, per project in a corpus
// folder: stdout, stderr and exit code must match byte for byte. Exit 3 from the engine counts as a fallback, since
// the launcher then runs the Node CLI.
//
//   node scripts/go-engine/check-parity.mjs --corpus <folder> [--mode default|all] [--repos a,b] [--engine <binary>]
//     [--out <folder>] [--refresh-node]
//
// The Node reports are cached under <out>/<mode>/<project>.node.*; --refresh-node reruns them. LOADWISE_CORPUS can
// name the corpus folder instead of --corpus. Exits 1 when any project differs.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..', '..');
const args = process.argv.slice(2);
const option = (name, fallback) => {
  const index = args.indexOf(name);
  return index === -1 ? fallback : args[index + 1];
};
const corpus = option('--corpus', process.env.LOADWISE_CORPUS);
if (!corpus) {
  console.error('usage: check-parity.mjs --corpus <folder> [--mode default|all] [--repos a,b] [--engine <binary>]');
  process.exit(2);
}
const mode = option('--mode', 'default');
const out = path.join(path.resolve(option('--out', path.join(root, '.scratch', 'check-parity'))), mode);
const binaryName = process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine';
const engine = path.resolve(option('--engine', path.join(root, 'engine', 'bin', binaryName)));
const refresh = args.includes('--refresh-node');
const requested = option('--repos', '').split(',').filter(Boolean);
const projects = requested.length
  ? requested
  : fs
      .readdirSync(corpus, { withFileTypes: true })
      .filter((entry) => entry.isDirectory())
      .map((entry) => entry.name);
fs.mkdirSync(out, { recursive: true });

const AGENT_ENV_PREFIXES = [
  'CURSOR_',
  'ANTIGRAVITY_',
  'CLAUDE',
  'CODEX_',
  'OPENCODE_',
  'WINDSURF_',
  'AIDER',
  'CLINE_',
  'ROO_CODE',
  'COPILOT_',
  'GEMINI_CLI',
];
const AGENT_ENV_EXACT = new Set(['LOADWISE_AGENT', 'AI_AGENT']);

function stripAgentEnv(source) {
  const cleaned = {};
  for (const [key, value] of Object.entries(source)) {
    const upper = key.toUpperCase();
    if (AGENT_ENV_EXACT.has(upper) || AGENT_ENV_PREFIXES.some((prefix) => upper.startsWith(prefix))) continue;
    cleaned[key] = value;
  }
  return cleaned;
}

const checkArgs = mode === 'all' ? ['check', '--all-findings'] : ['check'];
const env = {
  ...stripAgentEnv(process.env),
  LOADWISE_ENGINE: 'go',
  LOADWISE_NO_CACHE: '1',
  LOADWISE_GO_CHECK: '0',
  LOADWISE_PACKAGE_ROOT: root,
};

function run(command, commandArgs, cwd, extra = {}) {
  const started = Date.now();
  const result = spawnSync(command, commandArgs, {
    cwd,
    env: { ...env, ...extra },
    encoding: 'utf8',
    maxBuffer: 1 << 30,
    timeout: 900_000,
    windowsHide: true,
  });
  return { stdout: result.stdout ?? '', stderr: result.stderr ?? '', code: result.status, ms: Date.now() - started };
}

function save(prefix, result) {
  fs.writeFileSync(prefix + '.out', result.stdout);
  fs.writeFileSync(prefix + '.err', result.stderr);
  fs.writeFileSync(prefix + '.code', JSON.stringify({ code: result.code, ms: result.ms }));
}

function load(prefix) {
  if (!fs.existsSync(prefix + '.code')) return undefined;
  const { code, ms } = JSON.parse(fs.readFileSync(prefix + '.code', 'utf8'));
  return {
    stdout: fs.readFileSync(prefix + '.out', 'utf8'),
    stderr: fs.readFileSync(prefix + '.err', 'utf8'),
    code,
    ms,
  };
}

function firstDifference(left, right) {
  const leftLines = left.split('\n');
  const rightLines = right.split('\n');
  for (let index = 0; index < Math.max(leftLines.length, rightLines.length); index++) {
    if (leftLines[index] !== rightLines[index])
      return `line ${index + 1}\n    node: ${JSON.stringify(leftLines[index])}\n    go:   ${JSON.stringify(rightLines[index])}`;
  }
  return '';
}

const tally = { identical: 0, fallback: 0, differs: 0 };
for (const project of projects) {
  const cwd = path.join(corpus, project);
  const nodePrefix = path.join(out, project + '.node');
  let node = refresh ? undefined : load(nodePrefix);
  if (!node) {
    node = run(process.execPath, [path.join(root, 'dist', 'bin', 'loadwise.js'), ...checkArgs], cwd);
    save(nodePrefix, node);
  }
  const go = run(engine, checkArgs, cwd, { LOADWISE_CHECK_DEBUG: '1' });
  save(path.join(out, project + '.go'), go);
  let status;
  if (go.code === 3) status = 'fallback';
  else if (go.stdout === node.stdout && go.stderr === node.stderr && go.code === node.code) status = 'identical';
  else status = 'differs';
  tally[status]++;
  let why = '';
  if (status === 'fallback') why = '  ' + go.stderr.trim().split('\n').at(-1);
  if (status === 'differs')
    why = [
      go.code === node.code ? '' : `  exit node ${node.code} go ${go.code}`,
      go.stdout === node.stdout ? '' : `  stdout ${firstDifference(node.stdout, go.stdout)}`,
      go.stderr === node.stderr ? '' : `  stderr ${firstDifference(node.stderr, go.stderr)}`,
    ]
      .filter(Boolean)
      .join('\n');
  console.log(`${project.padEnd(14)} ${status.padEnd(9)} node ${node.ms} ms, go ${go.ms} ms${why ? '\n' + why : ''}`);
}
console.log(JSON.stringify(tally));
if (tally.differs) process.exitCode = 1;
