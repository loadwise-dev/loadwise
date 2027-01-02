// Environment cases for the packed tarball: unusual project paths, package managers, global installs, older local
// versions, invalid configs, missing optional dependencies, an interrupted scan and the documented command examples.
// Every process is bounded by a timeout; the npm config, cache and prefix are isolated in temp folders.

import fs from 'node:fs';
import path from 'node:path';
import { stripVTControlCharacters } from 'node:util';
import { spawn, spawnSync } from 'node:child_process';
import type { SpawnSyncReturns } from 'node:child_process';
import { packageRoot } from '../lib/shared/package-root.js';
import { compareText } from '../lib/shared/system/compare-text.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { createBoundedCapture } from './bounded-spawn.js';
import { hasStackTrace, isPlaceholder } from './smoke-output-text.js';

const COMMAND_TIMEOUT_MS = 5 * 60 * 1000;
const INTERRUPT_BOUND_MS = 15 * 1000;
const INTERRUPT_DELAY_MS = 1500;
const INTERRUPT_FILE_COUNT = 300;
const MAX_OUTPUT_BYTES = 64 * 1024 * 1024;
const CAPTURE_BYTES = 4 * 1024 * 1024;
const FETCH_RETRIES = 5;
const LONG_PATH_MINIMUM = 200;
// Windows refuses to start a process in a folder past MAX_PATH, and npm fails on its deeper node_modules paths.
const PATH_REFUSAL = /ENAMETOOLONG|EINVAL|ENOENT|path.*too long|MAX_PATH|filename.*too long/i;
const PACKAGE_MANAGERS = ['pnpm', 'yarn', 'bun'] as const;
const EXECUTABLE_SUFFIXES = process.platform === 'win32' ? ['.cmd', '.exe', '.bat', ''] : [''];

export const DOC_SKIP_FILE = path.join(packageRoot, 'scripts', 'doc-command-skips.json');
const DOC_RUN_SUBCOMMANDS = new Set(['check', 'explain', 'perf', 'rel', 'sec', 'maint', 'a11y', 'completion']);
const DOC_UNSAFE_TOKENS = new Set([
  '--fix',
  '--apply',
  '--online',
  '--write-baseline',
  '--baseline',
  '--staged',
  '--uncommitted',
  '--changed-since',
  '--workspace',
  '--config',
  '--loadwise-config',
  '--graph',
  '--policy',
  '--schema',
  '--schema-snapshot',
  '--env-file',
  '--queries',
  '--analyze',
  '--id',
  '--fail-on',
  'db',
  'deps',
  'dockerfile',
  'migrations',
  'polyglot',
  'traces',
  'plan',
  'contracts',
]);
const DOC_FILE_LIKE = /[\\/]|(?:\.[a-z0-9]+$)/i;
const SCAN_SUMMARY = /^Total: \d+ findings?\b/m;

export type RunNpm = (args: readonly string[], cwd: string, env?: NodeJS.ProcessEnv) => SpawnSyncReturns<string>;

export interface EnvironmentContext {
  root: string;
  tarball: string;
  /** The fully installed project of the main smoke run. */
  project: string;
  /** The project installed with --omit=optional. */
  minimal: string;
  fixtures: Readonly<Record<string, string>>;
  runNpm: RunNpm;
  previousVersions: readonly string[];
}

export interface SmokeArguments {
  tarball?: string;
  previousVersions: string[];
}

export function parseSmokeArguments(argv: readonly string[]): SmokeArguments {
  const parsed: SmokeArguments = { previousVersions: [] };
  for (let index = 0; index < argv.length; index++) {
    const argument = argv[index];
    if (argument === '--previous-versions' || argument.startsWith('--previous-versions=')) {
      const value = argument.includes('=') ? argument.slice(argument.indexOf('=') + 1) : argv[++index];
      const versions = value?.split(',').map((version) => version.trim());
      if (!versions || versions.includes(''))
        throw new Error('--previous-versions needs a comma-separated list of versions');
      parsed.previousVersions.push(...versions);
    } else if (!argument.startsWith('--') && parsed.tarball === undefined) {
      parsed.tarball = argument;
    } else {
      throw new Error(`Unknown package smoke argument: ${argument}`);
    }
  }
  for (const version of parsed.previousVersions) {
    if (!/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(version)) throw new Error(`Not a version number: ${version}`);
  }
  return parsed;
}

// ---------------------------------------------------------------------------------------------------------------
// Documented commands: pure helpers

/** Shell-like split that honours single and double quotes; no expansion. */
export function tokenizeCommand(line: string): string[] {
  const tokens: string[] = [];
  let current = '';
  let quote: string | undefined;
  let started = false;
  for (const char of line) {
    if (quote) {
      if (char === quote) quote = undefined;
      else current += char;
    } else if (char === '"' || char === "'") {
      quote = char;
      started = true;
    } else if (/\s/.test(char)) {
      if (started) tokens.push(current);
      current = '';
      started = false;
    } else {
      current += char;
      started = true;
    }
  }
  if (started) tokens.push(current);
  return tokens;
}

// Drops a trailing comment, redirect or pipe so the command that remains is the one the reader types.
function stripShellTail(line: string): string {
  let quote: string | undefined;
  for (let index = 0; index < line.length; index++) {
    const char = line[index];
    if (quote) {
      if (char === quote) quote = undefined;
    } else if (char === '"' || char === "'") {
      quote = char;
    } else if (/\s/.test(line[index - 1] ?? '') && (char === '#' || char === '>' || char === '|')) {
      return line.slice(0, index).trim();
    }
  }
  return line.trim();
}

/** The `loadwise ...` and `npx loadwise ...` lines inside code fences, normalised without prompt, comment or redirect. */
export function extractDocCommands(markdown: string): string[] {
  const commands: string[] = [];
  let inFence = false;
  for (const rawLine of markdown.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (line.startsWith('```')) {
      inFence = !inFence;
      continue;
    }
    if (!inFence) continue;
    const command = stripShellTail(line.replace(/^\$\s+/, ''));
    if (/^(?:npx\s+)?loadwise\s+\S/.test(command)) commands.push(command);
  }
  return commands;
}

export function documentedCommands(root = packageRoot): string[] {
  const files = [path.join(root, 'README.md')];
  const visit = (directory: string): void => {
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      const entryPath = path.join(directory, entry.name);
      if (entry.isDirectory()) visit(entryPath);
      else if (/\.mdx?$/.test(entry.name)) files.push(entryPath);
    }
  };
  visit(path.join(root, 'docs'));
  const found = new Set<string>();
  for (const file of files) for (const command of extractDocCommands(fs.readFileSync(file, 'utf8'))) found.add(command);
  return [...found].sort(compareText);
}

/** The arguments to pass to `loadwise` when the command is safe and offline to run, otherwise the reason it is not. */
export function classifyDocCommand(
  command: string,
  existingFiles: ReadonlySet<string>,
): { args: string[] } | { reason: string } {
  const tokens = tokenizeCommand(command);
  const args = tokens.slice(tokens[0] === 'npx' ? 2 : 1);
  const preview = /^fix --only perf --rule [a-z0-9-]+ --all --dry-run$/.test(args.join(' '));
  if (!preview && !DOC_RUN_SUBCOMMANDS.has(args[0])) return { reason: `${args[0]} is not a read-only offline command` };
  const unsafe = args.find((token) => DOC_UNSAFE_TOKENS.has(token.startsWith('--') ? token.split('=', 1)[0] : token));
  if (unsafe) return { reason: `${unsafe} needs state, network or real files` };
  if (args.some((token) => isPlaceholder(token))) return { reason: 'has a placeholder' };
  const missing = args
    .slice(1)
    .find((token) => !token.startsWith('-') && DOC_FILE_LIKE.test(token) && !existingFiles.has(token));
  if (missing) return { reason: `${missing} is not in the smoke fixture` };
  return { args };
}

export function loadDocSkips(file = DOC_SKIP_FILE): Map<string, string> {
  const parsed: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
  const skips = isRecord(parsed) ? parsed.skips : undefined;
  if (!Array.isArray(skips)) throw new Error(`${file} needs a "skips" array`);
  const map = new Map<string, string>();
  for (const skip of skips) {
    if (typeof skip.command !== 'string' || typeof skip.reason !== 'string' || !skip.reason.trim()) {
      throw new Error(`${file}: every skip needs a command and a reason`);
    }
    map.set(skip.command, skip.reason);
  }
  return map;
}

/** Documented commands that are neither runnable nor skipped, and skips that no document uses any more. */
export function docCommandCoverage(
  commands: readonly string[],
  skips: ReadonlyMap<string, string>,
  existingFiles: ReadonlySet<string>,
): { uncovered: string[]; stale: string[]; runnable: string[] } {
  const documented = new Set(commands);
  const uncovered: string[] = [];
  const runnable: string[] = [];
  for (const command of documented) {
    if ('args' in classifyDocCommand(command, existingFiles)) runnable.push(command);
    else if (!skips.has(command)) uncovered.push(command);
  }
  const stale = [...skips.keys()].filter((command) => !documented.has(command));
  return { uncovered, stale, runnable };
}

// ---------------------------------------------------------------------------------------------------------------
// Process helpers

function describeRun(result: SpawnSyncReturns<string>): string {
  const output = [result.stderr, result.stdout].filter(Boolean).join('\n').trim();
  const status = result.error ? result.error.message : `exit ${result.status ?? result.signal}`;
  return output ? `${status}\n${output.slice(-3000)}` : status;
}

function findExecutable(name: string): string | undefined {
  for (const directory of (process.env.PATH ?? '').split(path.delimiter)) {
    for (const suffix of EXECUTABLE_SUFFIXES) {
      const candidate = path.join(directory.replace(/^"(.*)"$/, '$1'), name + suffix);
      try {
        if (fs.statSync(candidate).isFile()) return candidate;
      } catch {
        // Not here.
      }
    }
  }
  return undefined;
}

function runExecutable(executable: string, args: readonly string[], cwd: string, env: NodeJS.ProcessEnv) {
  const needsCmd = process.platform === 'win32' && /\.(cmd|bat)$/i.test(executable);
  const [command, commandArgs] = needsCmd
    ? ['cmd.exe', ['/d', '/s', '/c', executable, ...args]]
    : [executable, [...args]];
  return spawnSync(command, commandArgs, {
    cwd,
    env,
    encoding: 'utf8',
    timeout: COMMAND_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
    windowsHide: true,
    shell: false,
  });
}

function runNode(args: readonly string[], cwd: string, env: NodeJS.ProcessEnv) {
  return spawnSync(process.execPath, args, {
    cwd,
    env,
    encoding: 'utf8',
    timeout: COMMAND_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
    windowsHide: true,
    shell: false,
  });
}

function isolatedEnvironment(root: string): NodeJS.ProcessEnv {
  const home = path.join(root, 'env-home');
  const prefix = path.join(root, 'env-prefix');
  const cache = path.join(root, 'env-npm-cache');
  const userConfig = path.join(root, 'env-npmrc');
  for (const directory of [home, prefix, cache]) fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(userConfig, '');
  return {
    ...process.env,
    HOME: home,
    USERPROFILE: home,
    APPDATA: home,
    LOCALAPPDATA: home,
    XDG_STATE_HOME: home,
    XDG_CONFIG_HOME: home,
    XDG_CACHE_HOME: home,
    XDG_DATA_HOME: home,
    npm_config_userconfig: userConfig,
    npm_config_cache: cache,
    npm_config_prefix: prefix,
    npm_config_update_notifier: 'false',
    LOADWISE_AGENT: '0',
    LOADWISE_CRASH_REPORTS: '0',
  };
}

function cliOf(project: string): string {
  return path.join(project, 'node_modules', 'loadwise', 'dist', 'bin', 'loadwise.js');
}

// Exit 1 means findings, but it is also how Node and the package managers report their own failures.
export function expectScan(result: SpawnSyncReturns<string>, label: string, json = false): void {
  if (result.status !== 0 && result.status !== 1)
    throw new Error(`${label} should exit 0 or 1: ${describeRun(result)}`);
  if (hasStackTrace(`${result.stderr}\n${result.stdout}`))
    throw new Error(`${label} printed a stack trace: ${describeRun(result)}`);
  if (!json) {
    if (!SCAN_SUMMARY.test(stripVTControlCharacters(result.stdout)))
      throw new Error(`${label} printed no scan summary: ${describeRun(result)}`);
    return;
  }
  try {
    JSON.parse(result.stdout);
  } catch {
    throw new Error(`${label} did not print valid JSON:\n${result.stdout.slice(0, 1000)}`);
  }
}

function logCase(name: string, started: number): void {
  console.log(`ok   ${name} (${((performance.now() - started) / 1000).toFixed(1)} s)`);
}

function installProject(
  context: EnvironmentContext,
  env: NodeJS.ProcessEnv,
  project: string,
  spec: string,
  omit = false,
) {
  fs.mkdirSync(path.join(project, 'src'), { recursive: true });
  if (!fs.existsSync(path.join(project, 'package.json'))) {
    fs.writeFileSync(
      path.join(project, 'package.json'),
      JSON.stringify({ name: 'loadwise-pack-smoke', version: '1.0.0', private: true, type: 'module' }) + '\n',
    );
    for (const [file, text] of Object.entries(context.fixtures)) fs.writeFileSync(path.join(project, file), text);
  }
  return context.runNpm(
    [
      'install',
      spec,
      '--no-audit',
      '--no-fund',
      '--ignore-scripts',
      '--no-package-lock',
      `--fetch-retries=${FETCH_RETRIES}`,
      omit ? '--omit=optional' : '--include=optional',
    ],
    project,
    env,
  );
}

// ---------------------------------------------------------------------------------------------------------------
// Cases

export function longProjectPath(root: string): string {
  // Keep the child short on Windows, but never install into the shared root even when it is already long.
  const segmentLength = Math.max(1, LONG_PATH_MINIMUM - root.length);
  return path.join(root, 'n'.repeat(segmentLength));
}

function checkUnusualPaths(context: EnvironmentContext, env: NodeJS.ProcessEnv): void {
  const cases: [string, string][] = [
    ['spaces', path.join(context.root, 'proj with spaces')],
    ['Unicode', path.join(context.root, 'proj ü 日本')],
    ['long path', longProjectPath(context.root)],
  ];
  for (const [label, project] of cases) {
    const started = performance.now();
    try {
      fs.mkdirSync(project, { recursive: true });
      const install = installProject(context, env, project, context.tarball);
      if (install.status !== 0) throw new Error(describeRun(install));
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      if (label === 'long path' && PATH_REFUSAL.test(message)) {
        console.log(`skipped: long path (${project.length} characters) refused by this OS: ${message.split('\n')[0]}`);
        continue;
      }
      throw new Error(`install into a ${label} project failed: ${message}`);
    }
    if (label === 'long path' && project.length <= LONG_PATH_MINIMUM) {
      throw new Error(`the long path is only ${project.length} characters; the temp folder is too deep`);
    }
    const run = runNode([cliOf(project), 'check', '--json'], project, env);
    expectScan(run, `loadwise check --json in the ${label} project`, true);
    logCase(`loadwise check --json in a ${label} project`, started);
  }
}

function checkPackageManagers(context: EnvironmentContext, env: NodeJS.ProcessEnv): void {
  const project = context.project;
  let started = performance.now();
  expectScan(context.runNpm(['exec', '--no', '--', 'loadwise', 'check'], project, env), 'npx loadwise check');
  logCase('npx loadwise check', started);
  const invocations: Record<(typeof PACKAGE_MANAGERS)[number], string[][]> = {
    pnpm: [
      ['exec', 'loadwise', 'check'],
      ['dlx', context.tarball, 'check'],
    ],
    yarn: [['loadwise', 'check']],
    bun: [['x', '--bun', 'loadwise', 'check']],
  };
  for (const manager of PACKAGE_MANAGERS) {
    const executable = manager === 'bun' ? (findExecutable('bunx') ?? findExecutable('bun')) : findExecutable(manager);
    if (!executable) {
      console.log(`skipped: ${manager} not installed`);
      continue;
    }
    for (const args of invocations[manager]) {
      // pnpm's temporary install lands in a store path that, with the bundled ast-grep.exe, exceeds Windows MAX_PATH.
      if (process.platform === 'win32' && args[0] === 'dlx') {
        console.log('skipped: pnpm dlx on Windows (its install path exceeds MAX_PATH, so ast-grep.exe cannot start)');
        continue;
      }
      started = performance.now();
      const bunx = manager === 'bun' && path.basename(executable).startsWith('bunx');
      const finalArgs = bunx ? ['loadwise', 'check'] : args;
      const label = `${manager} ${finalArgs.join(' ').replace(context.tarball, '<tarball>')}`;
      expectScan(runExecutable(executable, finalArgs, project, env), label);
      logCase(label, started);
    }
  }
}

function checkGlobalInstall(context: EnvironmentContext, env: NodeJS.ProcessEnv): void {
  const started = performance.now();
  const prefix = path.join(context.root, 'global-prefix');
  fs.mkdirSync(prefix, { recursive: true });
  const globalEnv = { ...env, npm_config_prefix: prefix };
  const install = context.runNpm(
    [
      'install',
      '-g',
      '--prefix',
      prefix,
      context.tarball,
      '--no-audit',
      '--no-fund',
      '--ignore-scripts',
      `--fetch-retries=${FETCH_RETRIES}`,
    ],
    context.root,
    globalEnv,
  );
  if (install.status !== 0) throw new Error(`global install into the isolated prefix failed: ${describeRun(install)}`);
  const binary =
    process.platform === 'win32' ? path.join(prefix, 'loadwise.cmd') : path.join(prefix, 'bin', 'loadwise');
  if (!fs.existsSync(binary)) throw new Error(`the global install left no binary at ${binary}`);
  const version = runExecutable(binary, ['--version'], context.root, globalEnv);
  const expected = readPackageVersion();
  if (version.status !== 0 || version.stdout.trim() !== expected) {
    throw new Error(`global loadwise --version expected ${expected}: ${describeRun(version)}`);
  }
  expectScan(runExecutable(binary, ['check', '--json'], context.project, globalEnv), 'global loadwise check', true);
  logCase('global install from the tarball into an isolated prefix', started);
}

function readPackageVersion(): string {
  const manifest: unknown = JSON.parse(fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8'));
  if (!isRecord(manifest) || typeof manifest.version !== 'string') throw new Error('package.json has no version');
  return manifest.version;
}

function checkPreviousVersions(context: EnvironmentContext, env: NodeJS.ProcessEnv): void {
  if (context.previousVersions.length === 0) {
    console.log(
      'skipped: older local versions (pass --previous-versions 0.12.2,0.12.1 to install them from the registry)',
    );
    return;
  }
  const expected = readPackageVersion();
  for (const version of context.previousVersions) {
    const started = performance.now();
    const project = path.join(context.root, `previous-${version}`);
    const install = installProject(context, env, project, `loadwise@${version}`);
    if (install.status !== 0) throw new Error(`install of loadwise@${version} failed: ${describeRun(install)}`);
    const local = context.runNpm(['exec', '--no', '--', 'loadwise', '--version'], project, env);
    if (local.status !== 0 || local.stdout.trim() !== version) {
      throw new Error(`npx loadwise --version should pick the local ${version}: ${describeRun(local)}`);
    }
    const upgrade = installProject(context, env, project, context.tarball);
    if (upgrade.status !== 0) throw new Error(`upgrade from ${version} to the tarball failed: ${describeRun(upgrade)}`);
    const upgraded = context.runNpm(['exec', '--no', '--', 'loadwise', '--version'], project, env);
    if (upgraded.status !== 0 || upgraded.stdout.trim() !== expected) {
      throw new Error(
        `after upgrading from ${version}, npx loadwise --version expected ${expected}: ${describeRun(upgraded)}`,
      );
    }
    expectScan(
      runNode([cliOf(project), 'check', '--json'], project, env),
      `check after upgrading from ${version}`,
      true,
    );
    logCase(`local ${version} wins, then upgrades to the tarball`, started);
  }
}

function checkInvalidConfigs(context: EnvironmentContext, env: NodeJS.ProcessEnv): void {
  const configs: Record<string, string> = {
    'malformed config': '{ "checkers": [',
    'unknown checker': JSON.stringify({ checkers: ['not-a-checker'] }),
    'unknown key': JSON.stringify({ notAKey: true }),
  };
  for (const [label, text] of Object.entries(configs)) {
    const started = performance.now();
    const file = path.join(context.root, `${label.replaceAll(/\W+/g, '-')}.json`);
    fs.writeFileSync(file, text);
    const run = runNode([cliOf(context.project), 'check', '--config', file], context.project, env);
    const output = `${run.stderr}\n${run.stdout}`;
    if (run.status !== 2) throw new Error(`${label} should exit 2: ${describeRun(run)}`);
    if (!output.trim()) throw new Error(`${label} printed no error`);
    if (hasStackTrace(output)) throw new Error(`${label} printed a stack trace:\n${output.slice(0, 1500)}`);
    logCase(`${label} exits 2 with a readable error`, started);
  }
  const started = performance.now();
  expectScan(
    runNode([cliOf(context.minimal), 'check', '--json'], context.minimal, env),
    'check without optional dependencies',
    true,
  );
  logCase('check works after npm install --omit=optional', started);
}

function checkInterruptedScan(context: EnvironmentContext, env: NodeJS.ProcessEnv): Promise<void> {
  const target = path.join(context.root, 'interrupt-target');
  fs.mkdirSync(path.join(target, 'src'), { recursive: true });
  fs.writeFileSync(path.join(target, 'package.json'), JSON.stringify({ name: 'interrupt-target', private: true }));
  const source = context.fixtures['src/orders.ts'];
  for (let index = 0; index < INTERRUPT_FILE_COUNT; index++) {
    fs.writeFileSync(
      path.join(target, 'src', `orders-${index}.ts`),
      `${source}\nexport const marker${index} = ${index};\n`,
    );
  }
  const started = performance.now();
  const scanArgs = [cliOf(context.project), 'check', target, '--json'];
  return new Promise<void>((resolve, reject) => {
    const child = spawn(process.execPath, scanArgs, {
      cwd: context.project,
      env,
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    const stdout = createBoundedCapture(CAPTURE_BYTES);
    const stderr = createBoundedCapture(CAPTURE_BYTES);
    child.stdout.on('data', (chunk: Buffer) => stdout.push(chunk));
    child.stderr.on('data', (chunk: Buffer) => stderr.push(chunk));
    let exited = false;
    let interruptedAt = 0;
    // Windows has no SIGINT delivery to a child: kill() terminates it outright, so this exercises the aborted-run
    // state on disk but not the CLI's own signal handler.
    const interrupt = setTimeout(() => {
      if (exited) return;
      interruptedAt = performance.now();
      child.kill(process.platform === 'win32' ? undefined : 'SIGINT');
    }, INTERRUPT_DELAY_MS);
    const bound = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`the interrupted scan did not exit within ${INTERRUPT_BOUND_MS / 1000} s`));
    }, INTERRUPT_DELAY_MS + INTERRUPT_BOUND_MS);
    child.on('error', reject);
    child.on('close', () => {
      exited = true;
      clearTimeout(interrupt);
      clearTimeout(bound);
      try {
        console.log(
          interruptedAt
            ? `     interrupted scan exited ${((performance.now() - interruptedAt) / 1000).toFixed(1)} s after the signal`
            : '     scan finished before the interrupt; only the follow-up run is verified',
        );
        const leftovers = findPartialFiles([target, String(env.HOME)]);
        if (leftovers.length) throw new Error(`the interrupted scan left partial files: ${leftovers.join(', ')}`);
        expectScan(runNode(scanArgs.slice(0), context.project, env), 'the scan after an interrupted one', true);
        logCase('an interrupted scan leaves nothing that breaks the next run', started);
        resolve();
      } catch (error) {
        reject(error);
      }
    });
  });
}

function findPartialFiles(directories: readonly string[]): string[] {
  const found: string[] = [];
  const visit = (directory: string): void => {
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
      const entryPath = path.join(directory, entry.name);
      if (entry.isDirectory()) visit(entryPath);
      else if (/\.(tmp|partial|lock)$/i.test(entry.name)) found.push(entryPath);
    }
  };
  for (const directory of directories) if (fs.existsSync(directory)) visit(directory);
  return found;
}

function checkDocumentedCommands(context: EnvironmentContext, env: NodeJS.ProcessEnv): void {
  const started = performance.now();
  const existing = new Set(Object.keys(context.fixtures));
  const { uncovered, stale, runnable } = docCommandCoverage(documentedCommands(), loadDocSkips(), existing);
  if (uncovered.length) {
    throw new Error(
      `documented commands are neither run nor listed in scripts/doc-command-skips.json:\n  ${uncovered.join('\n  ')}`,
    );
  }
  if (stale.length) {
    throw new Error(`scripts/doc-command-skips.json lists commands no document shows:\n  ${stale.join('\n  ')}`);
  }
  const failures: string[] = [];
  for (const command of runnable) {
    const classified = classifyDocCommand(command, existing);
    if (!('args' in classified)) continue;
    const run = context.runNpm(
      ['exec', '--offline', '--no', '--', 'loadwise', ...classified.args],
      context.project,
      env,
    );
    const output = `${run.stderr}\n${run.stdout}`;
    const crashed = run.status === 1 && hasStackTrace(output);
    if (crashed || (run.status !== 0 && run.status !== 1))
      failures.push(`${command}: ${describeRun(run).slice(0, 400)}`);
    else if (/unknown option/i.test(output)) failures.push(`${command}: printed "Unknown option"`);
  }
  if (failures.length) throw new Error(`documented commands failed:\n  ${failures.join('\n  ')}`);
  logCase(`${runnable.length} documented commands run, ${loadDocSkips().size} skipped with a reason`, started);
}

type EnvironmentCase = (context: EnvironmentContext, env: NodeJS.ProcessEnv) => void | Promise<void>;

const ENVIRONMENT_CASES: Record<string, EnvironmentCase> = {
  paths: checkUnusualPaths,
  managers: checkPackageManagers,
  global: checkGlobalInstall,
  previous: checkPreviousVersions,
  config: checkInvalidConfigs,
  interrupt: checkInterruptedScan,
  docs: checkDocumentedCommands,
};

/** Runs every case, or only the named ones when debugging a single failure. */
export async function runEnvironmentChecks(context: EnvironmentContext, only?: readonly string[]): Promise<void> {
  const env = isolatedEnvironment(context.root);
  for (const [name, run] of Object.entries(ENVIRONMENT_CASES)) {
    if (!only || only.includes(name)) await run(context, env);
  }
}
