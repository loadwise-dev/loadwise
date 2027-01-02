// After-edit hook for AI coding agents: hands the hook call to the installed Loadwise engine.
// `node check-edited-file.mjs [claude|gemini|codex|copilot|cursor|devin|cline-cli|cline]` selects the tool's payload and response format.
// The hook always exits 0, because an agent can read another code as a refused edit. It emits diagnostics only with
// LOADWISE_HOOK_DEBUG=1. The one exception is an installed loadwise too old to check anything, which it reports once.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const resolverPath = 'dist/lib/shared/system/engine-binary.js';
const forwardedSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'];
// The engine reads no larger payload.
const maxInputBytes = 16 * 1024 * 1024;
const readChunkBytes = 64 * 1024;
// A host can hand over a non-blocking pipe, which reports EAGAIN until the payload is written.
const inputPollMilliseconds = 5;
const inputWaitMilliseconds = 5000;
// The argument fields the engine's adapters take a path from, and the file headers of an apply_patch text.
const pathFields = new Set(['file_path', 'path', 'filePath', 'target_file']);
const patchHeader = /^\*\*\* (?:Add File|Update File|Move to): (.+)$/;
const outdatedMessage =
  'Loadwise feedback is incomplete: the loadwise installed in this project is too old for this hook, so edits are not checked. Update it with npm install --save-dev loadwise@latest.';
const postToolUse = (text) => ({ hookSpecificOutput: { hookEventName: 'PostToolUse', additionalContext: text } });
// How each agent reads feedback, as the engine writes it.
const envelopes = {
  claude: (text) => ({ decision: 'block', reason: text }),
  gemini: (text) => ({ hookSpecificOutput: { additionalContext: text } }),
  codex: postToolUse,
  devin: postToolUse,
  copilot: (text) => ({ additionalContext: text }),
  cursor: (text) => ({ additional_context: text }),
  'cline-cli': (text) => ({ context: text }),
  cline: (text) => ({ cancel: false, contextModification: text }),
};

function readInput() {
  const chunks = [];
  let size = 0;
  let deadline = Date.now() + inputWaitMilliseconds;
  try {
    while (size <= maxInputBytes) {
      const chunk = Buffer.allocUnsafe(Math.min(readChunkBytes, maxInputBytes + 1 - size));
      let count;
      try {
        count = fs.readSync(0, chunk, 0, chunk.length, null);
      } catch (error) {
        if (error.code !== 'EAGAIN' || Date.now() >= deadline) throw error;
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, inputPollMilliseconds);
        continue;
      }
      deadline = Date.now() + inputWaitMilliseconds;
      if (!count) return Buffer.concat(chunks, size);
      size += count;
      chunks.push(chunk.subarray(0, count));
    }
  } catch (error) {
    report(`failed reading input: ${error instanceof Error ? error.message : String(error)}`);
    return Buffer.alloc(0);
  }
  return Buffer.alloc(0);
}

// Every file the payload could name, in any agent's shape. More than the engine takes is harmless.
function namedFiles(value, files) {
  if (typeof value === 'string') {
    for (const line of value.split(/\r?\n/)) {
      const header = patchHeader.exec(line.trim());
      if (header) files.push(header[1]);
    }
    // Some hosts send the tool's arguments as a JSON string.
    if (/^\s*[{[]/.test(value)) {
      let parsed;
      try {
        parsed = JSON.parse(value);
      } catch {
        return files;
      }
      namedFiles(parsed, files);
    }
    return files;
  }
  if (typeof value !== 'object' || value === null) return files;
  for (const [key, field] of Object.entries(value)) {
    if (pathFields.has(key) && typeof field === 'string') files.push(field);
    namedFiles(field, files);
  }
  return files;
}

// False only when no checker handles any file of the payload, so there is nothing to start the engine for.
function mayCheck(payload) {
  let list;
  try {
    list = JSON.parse(fs.readFileSync(new URL('./checked-files.json', import.meta.url), 'utf8'));
  } catch {
    return true;
  }
  try {
    const extensions = new Set(list.extensions);
    const markup = new RegExp(list.markup, 'i');
    const dockerfile = new RegExp(list.dockerfile, 'is');
    return namedFiles(payload, []).some(
      (file) =>
        extensions.has(path.extname(file).toLowerCase()) || markup.test(file) || dockerfile.test(path.basename(file)),
    );
  } catch {
    // A payload too deep to walk is the engine's to judge.
    return true;
  }
}

function hasResolver(packageRoot) {
  return fs.existsSync(path.join(packageRoot, resolverPath));
}

function readManifest(directory) {
  try {
    return JSON.parse(fs.readFileSync(path.join(directory, 'package.json'), 'utf8'));
  } catch {
    return undefined;
  }
}

function isRepositoryRoot(directory) {
  return (
    fs.existsSync(path.join(directory, '.git')) ||
    fs.existsSync(path.join(directory, 'pnpm-workspace.yaml')) ||
    readManifest(directory)?.workspaces !== undefined
  );
}

// The folders whose install serves a session started in `start`: up to its repository root, and outside a repository
// up to its project. An install from above either is another project's.
function projectFolders(start) {
  const folders = [];
  for (let directory = path.resolve(start); ; directory = path.dirname(directory)) {
    folders.push(directory);
    if (isRepositoryRoot(directory)) return folders;
    if (path.dirname(directory) === directory) break;
  }
  const project = folders.findIndex((directory) => readManifest(directory) !== undefined);
  return folders.slice(0, Math.max(project, 0) + 1);
}

// The package this script is installed in. A copied standalone hook has none beside it, so it takes the project's.
function installedPackage(start) {
  const beside = fileURLToPath(new URL('../..', import.meta.url));
  if (hasResolver(beside)) return { packageRoot: path.resolve(beside) };
  for (const directory of projectFolders(start)) {
    const candidate = path.join(directory, 'node_modules', 'loadwise');
    if (hasResolver(candidate)) return { packageRoot: fs.realpathSync.native(candidate) };
    const manifest = readManifest(candidate);
    if (manifest?.name === 'loadwise') return { outdated: `${candidate}@${manifest.version}` };
  }
  return {};
}

// Says once for each old install that nothing is being checked, as feedback the agent and its user see.
async function reportOutdated(install) {
  const mode = process.argv[2] ?? 'claude';
  if (!Object.hasOwn(envelopes, mode)) return;
  const { createHash } = await import('node:crypto');
  const { tmpdir } = await import('node:os');
  const digest = createHash('sha256').update(install).digest('hex').slice(0, 32);
  try {
    fs.writeFileSync(path.join(tmpdir(), `loadwise-hook-outdated-${digest}`), '', { flag: 'wx', mode: 0o600 });
  } catch (error) {
    // Without a usable temporary folder, repeating the message is better than never giving it.
    if (error.code === 'EEXIST') return report('outdated local launcher');
  }
  process.stdout.write(JSON.stringify(envelopes[mode](outdatedMessage)));
}

function report(status) {
  if (process.env.LOADWISE_HOOK_DEBUG === '1') process.stderr.write(`Loadwise edit hook: ${status}.\n`);
}

async function main() {
  const input = readInput();
  let payload;
  try {
    payload = JSON.parse(input.toString('utf8'));
  } catch {
    return;
  }
  if (!mayCheck(payload)) return;
  const { packageRoot, outdated } = installedPackage(typeof payload?.cwd === 'string' ? payload.cwd : process.cwd());
  if (outdated) return reportOutdated(outdated);
  if (!packageRoot) return report('no local launcher');
  const { resolveEngineBinary } = await import(pathToFileURL(path.join(packageRoot, resolverPath)).href);
  const { spawn } = await import('node:child_process');
  const binary = resolveEngineBinary({ packageRoot, environment: process.env, cwd: process.cwd() });
  const child = spawn(binary, ['agent-edit-hook', ...process.argv.slice(2)], {
    stdio: ['pipe', 'inherit', 'inherit'],
    windowsHide: true,
    env: { ...process.env, LOADWISE_NODE_PATH: process.execPath, LOADWISE_HOOK_PACKAGE_ROOT: packageRoot },
  });
  // An engine that ends without reading must not fail the hook.
  child.stdin.on('error', () => {});
  child.stdin.end(input);
  const forward = (signal) => child.kill(signal);
  for (const signal of forwardedSignals) process.on(signal, forward);
  await new Promise((resolve) => {
    child.on('error', () => {
      report('could not start');
      resolve();
    });
    child.on('exit', (code) => {
      if (code) report('ended with an error');
      resolve();
    });
  });
  for (const signal of forwardedSignals) process.off(signal, forward);
}

try {
  await main();
} catch (error) {
  // Swallowed on purpose: a checker problem must not interrupt the session.
  report(`could not start: ${error instanceof Error ? error.message : String(error)}`);
}
