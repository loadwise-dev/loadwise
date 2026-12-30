// One synchronous way to run git. Callers keep their own limits and error wording; this module fixes the shared
// parts: UTF-8 text, a hidden Windows console, a clear signal when git is missing, the trusted executable, and the
// hardening that keeps an untrusted repository from starting programs.
import { execFile, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { promisify } from 'node:util';
import { childEnvironment } from './child-environment.js';
import { errorCode } from './error-code.js';
import { fileKey } from './file-key.js';
import { isPathInsideOrEqual } from './path-inside.js';
import { killOrphanedDescendants } from './windows-orphans.js';
import { gitRootFromExecutable } from './windows-orphans-script.js';

interface GitRunOptions {
  /** Kills git after this long. Undefined keeps Node's default of no timeout. */
  timeoutMs?: number;
  /** Largest stdout or stderr accepted. Undefined keeps Node's default of 1 MiB. */
  maxBuffer?: number;
  /** Text written to git's stdin. */
  input?: string;
  /**
   * Starts git in `directory` instead of passing `-C directory`. A missing directory then fails the
   * spawn itself with ENOENT, which reads as git missing, where `-C` lets git report it.
   */
  useCwd?: boolean;
}

interface GitResult {
  /** Git ran and exited with status 0. */
  ok: boolean;
  /** The exit status, or null when git could not start, timed out or overflowed its buffer. */
  status: number | null;
  stdout: string;
  stderr: string;
  /** Why git did not run to completion (spawn, timeout, buffer or signal), or why it refuses the repository. */
  error?: Error;
  /** The spawn failed with ENOENT: git is not on PATH (or, with `useCwd`, the directory is missing). */
  notFound: boolean;
}

// A repository can be an untrusted archive whose files name programs that read-only commands would start:
// `core.fsmonitor` runs on any diff, status or ls-files that refreshes the index; a hook such as `post-index-change`
// (in .git/hooks or a configured `core.hooksPath`) runs when a porcelain diff rewrites a stat-dirty index; and a
// worktree diff runs status inside each submodule, which reads that submodule's own config and filters, so every
// such command gets `--ignore-submodules=all` (see withSubmodulesIgnored). The hooks path points below this process's own executable, a regular file, so no hook can exist there on any platform.
// `diff.external` and textconv are neutralized by the callers' own --no-ext-diff and --no-textconv; pagers need a
// terminal. Ssh, proxy, credential and upload-pack settings apply only when git fetches, which a read-only command
// does only to fill in a blob a partial clone left out; scans disable lazy fetching in every partial clone.
// Filters the repository's own config defines are
// neutralized per directory below. Optional locks stop read-only commands from rewriting the index.
const hardeningWithRealHooksPath = ['--no-optional-locks', '-c', 'core.fsmonitor=false'];
const hardeningConfig = [...hardeningWithRealHooksPath, '-c', `core.hooksPath=${process.execPath}`];
// `rev-parse` never writes the index, so it starts no hook, and `--git-path hooks` must name the repository's real
// hooks folder for the pre-commit hook installer. It passes no file through a filter and reads only commits, which a
// partial clone always holds, so it skips the config probe; lazy fetching is still switched off where git supports it.
const revParseCommand = 'rev-parse';
const gitPathOption = '--git-path';
const windowsGitFile = 'git.exe';
const packageFolderSegment = 'node_modules';
const filterProbeTimeoutMs = 30_000;
const filterKeyPattern = /^filter\.(.*)\.(?:clean|smudge|process|required)$/s;
// An empty command means "no filter" to git; a required filter that is switched off must not fail the command.
const filterOverrides = ['clean=', 'smudge=', 'process=', 'required=false'];
const gitFatalStatus = 128;
// What Git advises when another user owns the repository, whatever language it speaks.
const trustCommandPattern = /git config --global --add safe\.directory .+/;
// Git's reason when files of the repository itself are damaged or closed to the user.
const unreadableRepositoryPattern =
  /^(?:fatal|error): (.*(?:\bindex file (?:corrupt|smaller than expected|open failed)|bad signature 0x|bad config (?:line|file)|unknown repository extension|Expected git repo version|Permission denied).*)/m;
// `git config --get` exits 1 when the key is unset.
const listingStatuses = new Set([0, 1]);
// Git's own name for the partial-clone remote, written in lower case as `config --list` prints keys.
const partialCloneKey = 'extensions.partialclone';
const partialCloneFilterKeyPattern = /^remote\..*\.partialclonefilter$/s;
const promisorRemoteKeyPattern = /^remote\..*\.promisor$/s;
const noLazyFetchOption = '--no-lazy-fetch';
const gitUsageStatus = 129;
const unsupportedLazyFetchRefusal =
  'The repository is a partial clone and this git is too old to switch lazy fetching off (it needs git 2.45 or later), so git was not run.';
// Commands that would run status inside each submodule, and the global options whose value is a separate argument.
const submoduleCheckingCommands = new Set(['diff', 'diff-files', 'diff-index', 'status']);
const ignoreSubmodulesOption = '--ignore-submodules=all';
const globalOptionsTakingValue = new Set(['-c', '-C', '--git-dir', '--work-tree', '--namespace', '--config-env']);

// Lower case, as `config --list` prints keys; values git reads as false for a boolean setting.
const worktreeConfigKey = 'extensions.worktreeconfig';
const falseBooleanPattern = /^(?:false|no|off|0+)$/i;

type FilterNeutralization =
  { arguments: string[]; refusal?: undefined; gitNotFound?: undefined } | { refusal: string; gitNotFound?: boolean };
type ConfigEntry = { key: string; value: string };
type ProbeTarget = { executable: string; directory: string; timeoutMs: number };

let lastWindowsLookup: { key: string; executable: string | undefined } | undefined;

function absolutePathEntries(searchPath: string): string[] {
  return searchPath
    .split(path.delimiter)
    .map((rawEntry) => rawEntry.trim().replace(/^"(.*)"$/, '$1'))
    .filter((entry) => path.isAbsolute(entry));
}

function hasPackageFolderSegment(comparableEntry: string): boolean {
  return comparableEntry.split(/[\\/]/).includes(packageFolderSegment);
}

function projectFolderKeys(directory: string): Set<string> {
  const folders = new Set([fileKey(process.cwd()), fileKey(directory)]);
  for (const folder of folders) {
    try {
      folders.add(fileKey(fs.realpathSync.native(folder)));
    } catch {
      // Git reports missing working directories itself.
    }
  }
  return folders;
}

function findWindowsGit(directory: string, searchPath: string): string | undefined {
  const projectFolders = [...projectFolderKeys(directory)];
  const insideProject = (candidate: string) => projectFolders.some((folder) => isPathInsideOrEqual(folder, candidate));
  let fallback: string | undefined;
  for (const entry of absolutePathEntries(searchPath)) {
    const candidate = path.join(entry, windowsGitFile);
    const key = fileKey(candidate);
    if (hasPackageFolderSegment(key)) continue;
    try {
      const resolved = fs.realpathSync.native(candidate);
      const resolvedKey = fileKey(resolved);
      if (hasPackageFolderSegment(resolvedKey) || !fs.statSync(resolved).isFile()) continue;
      if (!insideProject(key) && !insideProject(resolvedKey)) return resolved;
      // Only a direct PATH entry may use the in-project fallback, never a link back into the tree.
      if (key === resolvedKey) fallback ??= resolved;
    } catch {
      // Missing or inaccessible candidates do not end a PATH search.
    }
  }
  return fallback;
}

// libuv looks in the child's working directory (and, without one, this process's) before PATH for a bare command,
// so a git.exe planted in the scanned folder would run instead of the installed one. Searching PATH ourselves skips
// relative entries and prefers entries outside those folders. Scanning a folder that holds the installation itself
// (the drive root, or the home folder with a per-user winget or Scoop git) falls back to entries inside them, except
// under node_modules, where npm prepends the project's own node_modules\.bin to PATH.
function windowsGitExecutable(directory: string): string | undefined {
  const searchPath = process.env.PATH ?? '';
  const key = [searchPath, process.cwd(), directory].join('\0');
  if (lastWindowsLookup?.key === key) return lastWindowsLookup.executable;
  const executable = findWindowsGit(directory, searchPath);
  lastWindowsLookup = { key, executable };
  return executable;
}

// npm prepends local package binaries to PATH, including those in ancestor workspaces.
// Check both spellings so a symlink outside the project cannot point back to a project executable.
function posixGitExecutable(directory: string): string | undefined {
  const projectFolders = projectFolderKeys(directory);
  projectFolders.delete(path.sep);
  function untrusted(candidate: string): boolean {
    return (
      hasPackageFolderSegment(candidate) || [...projectFolders].some((folder) => isPathInsideOrEqual(folder, candidate))
    );
  }
  const searchPath = process.env.PATH ?? '/usr/bin:/bin';
  for (const entry of searchPath.split(path.delimiter)) {
    if (!path.isAbsolute(entry)) continue;
    const candidate = path.join(entry, 'git');
    if (untrusted(candidate)) continue;
    try {
      const resolved = fs.realpathSync.native(candidate);
      if (untrusted(resolved) || !fs.statSync(resolved).isFile()) continue;
      fs.accessSync(resolved, fs.constants.X_OK);
      return resolved;
    } catch {
      // Missing or inaccessible candidates do not end a PATH search.
    }
  }
  return undefined;
}

function gitExecutable(directory: string): string | undefined {
  return process.platform === 'win32' ? windowsGitExecutable(directory) : posixGitExecutable(directory);
}

function spawnOptions(directory: string, { timeoutMs, maxBuffer, useCwd = false }: GitRunOptions) {
  const env = childEnvironment();
  // GIT_DIFF_OPTS overrides -U0, which would count unchanged context as editable lines.
  for (const name of Object.keys(env)) if (name.toUpperCase() === 'GIT_DIFF_OPTS') delete env[name];
  return {
    cwd: useCwd ? directory : undefined,
    env,
    maxBuffer,
    timeout: timeoutMs,
    windowsHide: true,
  };
}

// `config -z --list` ends each entry with NUL and separates the key from its value with a newline; a key written
// without `=` has no value.
function configEntries(output: string): ConfigEntry[] {
  return output
    .split('\0')
    .filter((entry) => entry !== '')
    .map((entry) => {
      const separator = entry.indexOf('\n');
      return separator < 0
        ? { key: entry, value: '' }
        : { key: entry.slice(0, separator), value: entry.slice(separator + 1) };
    });
}

function filterNames(entries: readonly ConfigEntry[]): string[] {
  const names: string[] = [];
  for (const { key } of entries) {
    const name = filterKeyPattern.exec(key)?.[1];
    if (name !== undefined) names.push(name);
  }
  return names;
}

// A scan must not contact a repository-configured remote, even when Git trusts its transport.
function lazyFetchArguments(entries: readonly ConfigEntry[]): string[] {
  // Git ignores a false promisor entry but does not undo an earlier true entry or a partial-clone filter.
  const partial = entries.some(
    ({ key, value }) =>
      key === partialCloneKey ||
      partialCloneFilterKeyPattern.test(key) ||
      (promisorRemoteKeyPattern.test(key) && !falseBooleanPattern.test(value)),
  );
  return partial ? [noLazyFetchOption] : [];
}

function neutralizeFilters(names: ReadonlySet<string>): FilterNeutralization {
  const unexpressible = [...names].find((name) => name.includes('=') || name.includes('\n'));
  if (unexpressible !== undefined) {
    return {
      refusal: `The repository configures the git filter ${JSON.stringify(unexpressible)}, whose name cannot be switched off, so git was not run.`,
    };
  }
  const overrides = [...names].flatMap((name) =>
    filterOverrides.flatMap((override) => ['-c', `filter.${name}.${override}`]),
  );
  return { arguments: overrides };
}

// On Windows `git` is often a wrapper that starts the real git; Node's kill reaches only the wrapper.
// Only that Git installation's own programs are ever stopped; without a known root nothing more is stopped.
function stopOrphans(run: { error?: Error; pid: number }, startedAt: Date, executable: string): void {
  if (process.platform !== 'win32' || !run.error || !run.pid) return;
  const endedAt = new Date();
  const gitRoot = gitRootFromExecutable(executable);
  if (gitRoot) killOrphanedDescendants(run.pid, startedAt, endedAt, gitRoot);
}

function withOrphanCleanup<Run extends { error?: Error; pid: number }>(executable: string, spawn: () => Run): Run {
  const startedAt = new Date();
  const run = spawn();
  stopOrphans(run, startedAt, executable);
  return run;
}

// `--includes` makes a single-scope query follow `include.path` and `includeIf` as git itself does.
function readScopeEntries({ executable, directory, timeoutMs }: ProbeTarget, scope: string) {
  return withOrphanCleanup(executable, () =>
    spawnSync(executable, [...hardeningConfig, '-C', directory, 'config', scope, '--includes', '-z', '--list'], {
      env: childEnvironment({ LC_ALL: 'C' }),
      encoding: 'utf8',
      timeout: timeoutMs,
      windowsHide: true,
    }),
  );
}

function listedCleanly({ status }: { status: number | null }): boolean {
  return status !== null && listingStatuses.has(status);
}

// The probe passes `-C`, so git itself reports a missing directory and a spawn ENOENT means git is not on PATH.
function inspectionFailure(error: Error): FilterNeutralization {
  if (errorCode(error) === 'ENOENT') return { refusal: error.message, gitNotFound: true };
  return inspectionRefusal(error.message);
}

// The error to show when Git, which said `detail`, would not read a repository for a reason its user has to
// settle; undefined for any other failure.
function repositoryRefusal(detail: string): string | undefined {
  const trustCommand = trustCommandPattern.exec(detail)?.[0].trim();
  if (trustCommand) {
    return `Git refuses to read this repository because another user owns it. If you trust it, run \`${trustCommand}\`, then run Loadwise again.`;
  }
  const problem = unreadableRepositoryPattern.exec(detail)?.[1].trimEnd().replace(/\.$/, '');
  if (problem === undefined) return undefined;
  return `Git cannot read this repository: ${problem}. Run \`git status\` in it, fix what Git reports, then run Loadwise again.`;
}

function inspectionRefusal(detail: string): FilterNeutralization {
  return {
    refusal:
      repositoryRefusal(detail) ??
      `Could not inspect the repository's git filters. Check Git configuration and permissions: ${detail}`,
  };
}

// Without `extensions.worktreeConfig` git never reads a worktree's config file, and `config --worktree` fails (exit
// 128) once the repository has a linked worktree. The last setting wins; a value git would not read as false counts
// as on, so the worktree file is read whenever git might read it.
function worktreeConfigEnabled(entries: readonly ConfigEntry[]): boolean {
  const setting = entries.findLast(({ key }) => key === worktreeConfigKey);
  return setting !== undefined && !falseBooleanPattern.test(setting.value);
}

// Git tolerates an absent config.worktree during normal reads, but an explicit --worktree listing fails.
// Resolve the checkout's own Git directory and keep refusing unreadable files and dangling symlinks.
function missingWorktreeConfig({ directory, timeoutMs }: ProbeTarget): boolean {
  const gitDirectory = runGit(directory, ['rev-parse', '--absolute-git-dir'], { timeoutMs });
  if (!gitDirectory.ok) return false;
  const configPath = path.join(gitDirectory.stdout.replace(/\r?\n$/, ''), 'config.worktree');
  try {
    fs.lstatSync(configPath);
    return false;
  } catch (error) {
    return errorCode(error) === 'ENOENT';
  }
}

const includeKeyPattern = /^include(?:if)?\./i;
const gitConfigEnvOverrides = ['GIT_DIR', 'GIT_COMMON_DIR', 'GIT_WORK_TREE', 'GIT_CONFIG'];
const maxConfigProbeCacheEntries = 64;
const maxGitdirFileBytes = 4096;
const configProbeCache = new Map<string, string[]>();

type RepositoryConfigPaths = { gitDir: string; commonDir: string };

function statStamp(stat: fs.BigIntStats | undefined): string {
  if (!stat) return 'absent';
  return `${stat.dev}:${stat.ino}:${stat.size}:${stat.mtimeNs}:${stat.ctimeNs}`;
}

function resolveGitDirPaths(directory: string): RepositoryConfigPaths | undefined {
  let folder = path.resolve(directory);
  for (;;) {
    const marker = path.join(folder, '.git');
    const stat = fs.lstatSync(marker, { throwIfNoEntry: false });
    if (!stat) {
      const parent = path.dirname(folder);
      if (parent === folder) return undefined;
      folder = parent;
      continue;
    }
    let gitDir: string;
    if (stat.isDirectory()) {
      gitDir = marker;
    } else if (stat.isFile() && stat.size <= maxGitdirFileBytes) {
      const match = /^gitdir:\s*(.+?)\r?\n?$/m.exec(fs.readFileSync(marker, 'utf8'));
      if (!match) return undefined;
      gitDir = path.resolve(folder, match[1]);
    } else {
      return undefined;
    }
    const commonFile = path.join(gitDir, 'commondir');
    const commonStat = fs.lstatSync(commonFile, { throwIfNoEntry: false });
    const commonDir =
      commonStat?.isFile() && commonStat.size <= maxGitdirFileBytes
        ? path.resolve(gitDir, fs.readFileSync(commonFile, 'utf8').trim())
        : gitDir;
    return {
      gitDir: fs.realpathSync.native(gitDir),
      commonDir: fs.realpathSync.native(commonDir),
    };
  }
}

// A cache key exists only when the repository config files can be statted cleanly without env overrides.
function configProbeCacheKey(directory: string): string | undefined {
  if (gitConfigEnvOverrides.some((name) => process.env[name] !== undefined)) return undefined;
  try {
    const paths = resolveGitDirPaths(directory);
    if (!paths) return undefined;
    const configStat = fs.statSync(path.join(paths.commonDir, 'config'), { bigint: true });
    if (!configStat.isFile()) return undefined;
    const worktreeStat = fs.statSync(path.join(paths.gitDir, 'config.worktree'), {
      bigint: true,
      throwIfNoEntry: false,
    });
    if (worktreeStat && !worktreeStat.isFile()) return undefined;
    return `${paths.gitDir}\0${paths.commonDir}\0${statStamp(configStat)}\0${statStamp(worktreeStat)}`;
  } catch {
    return undefined;
  }
}

function cacheConfigProbe(key: string, args: string[]): void {
  if (configProbeCache.has(key)) configProbeCache.delete(key);
  else if (configProbeCache.size >= maxConfigProbeCacheEntries) {
    const oldest = configProbeCache.keys().next().value;
    if (oldest !== undefined) configProbeCache.delete(oldest);
  }
  configProbeCache.set(key, args);
}

// Reads the filters and fetch settings the repository's own config (local, included and per-worktree files) defines.
// The global and system config belong to the user and stay trusted. A directory that is not a repository has none;
// any other failure to read a scope git would read refuses to run git.
function probeRepositoryConfig(target: ProbeTarget): FilterNeutralization | undefined {
  const cacheKey = configProbeCacheKey(target.directory);
  if (cacheKey !== undefined) {
    const cached = configProbeCache.get(cacheKey);
    if (cached !== undefined) return { arguments: cached };
  }
  const local = readScopeEntries(target, '--local');
  if (local.error) return inspectionFailure(local.error);
  if (
    local.status === gitFatalStatus &&
    local.stderr.trim() === 'fatal: --local can only be used inside a git repository'
  )
    return undefined;
  if (!listedCleanly(local)) return inspectionRefusal(local.stderr.trim());
  const entries = configEntries(local.stdout);
  if (worktreeConfigEnabled(entries)) {
    const worktree = readScopeEntries(target, '--worktree');
    if (worktree.error) return inspectionFailure(worktree.error);
    if (listedCleanly(worktree)) {
      entries.push(...configEntries(worktree.stdout));
    } else if (worktree.status !== gitFatalStatus || !missingWorktreeConfig(target)) {
      return inspectionRefusal(worktree.stderr.trim());
    }
  }
  const filters = neutralizeFilters(new Set(filterNames(entries)));
  if (filters.refusal !== undefined) return filters;
  const neutralizationArgs = [...lazyFetchArguments(entries), ...filters.arguments];
  // Included configs live in external files whose edits would not alter config/config.worktree stats.
  if (
    cacheKey !== undefined &&
    !entries.some(({ key }) => includeKeyPattern.test(key)) &&
    configProbeCacheKey(target.directory) === cacheKey
  ) {
    cacheConfigProbe(cacheKey, neutralizationArgs);
  }
  return { arguments: neutralizationArgs };
}

function subcommandIndex(args: readonly string[]): number {
  let index = 0;
  while (index < args.length && args[index].startsWith('-')) index += globalOptionsTakingValue.has(args[index]) ? 2 : 1;
  return index;
}

// Only `--ignore-submodules` on the command line outranks a submodule's own `submodule.<name>.ignore` setting.
function withSubmodulesIgnored(args: readonly string[]): readonly string[] {
  const index = subcommandIndex(args);
  if (!submoduleCheckingCommands.has(args[index])) return args;
  return [...args.slice(0, index + 1), ignoreSubmodulesOption, ...args.slice(index + 1)];
}

function isRevParse(args: readonly string[]): boolean {
  return args[subcommandIndex(args)] === revParseCommand;
}

// A `rev-parse` made only of options (`--show-toplevel`, `--git-dir`, `--git-path hooks`) asks about the repository
// and reads no object, so it can start neither a filter nor a lazy fetch. One that names a revision such as
// `HEAD:path` can need an object a partial clone left out, so it is probed like every other command.
function asksOnlyAboutRepository(args: readonly string[]): boolean {
  if (!isRevParse(args)) return false;
  const queries = args.slice(subcommandIndex(args) + 1);
  return queries.every((query, index) => query.startsWith('-') || queries[index - 1] === gitPathOption);
}

function gitArguments(
  directory: string,
  args: readonly string[],
  { useCwd = false }: GitRunOptions,
  filterArguments: readonly string[] = [],
): string[] {
  const location = useCwd ? [] : ['-C', directory];
  const hardening = isRevParse(args) ? hardeningWithRealHooksPath : hardeningConfig;
  return [...hardening, ...filterArguments, ...location, ...withSubmodulesIgnored(args)];
}

function missingGitError(): Error {
  return Object.assign(new Error('spawn git ENOENT'), { code: 'ENOENT' });
}

type PreparedGit = { executable: string; spawnArguments: string[] } | { failure: GitResult };

function failedResult(error: Error, notFound: boolean): GitResult {
  return { ok: false, status: null, stdout: '', stderr: '', error, notFound };
}

function prepareGit(directory: string, args: readonly string[], options: GitRunOptions): PreparedGit {
  const executable = gitExecutable(directory);
  if (executable === undefined) return { failure: failedResult(missingGitError(), true) };
  if (asksOnlyAboutRepository(args)) return { executable, spawnArguments: gitArguments(directory, args, options) };
  const timeoutMs = options.timeoutMs ?? filterProbeTimeoutMs;
  const neutralization = probeRepositoryConfig({ executable, directory, timeoutMs }) ?? { arguments: [] };
  // A missing cwd would fail at spawn, while the configuration probe uses Git's -C option.
  if (neutralization.gitNotFound || (neutralization.refusal && options.useCwd && !fs.existsSync(directory)))
    return { failure: failedResult(missingGitError(), true) };
  if (neutralization.refusal !== undefined) return { failure: failedResult(new Error(neutralization.refusal), false) };
  return { executable, spawnArguments: gitArguments(directory, args, options, neutralization.arguments) };
}

// Git before 2.45 stops with a usage error at the unknown global option, before reading any object.
function rejectedLazyFetchOption(spawnArguments: readonly string[], run: { status: number | null; stderr?: string }) {
  return (
    spawnArguments.includes(noLazyFetchOption) &&
    run.status === gitUsageStatus &&
    (run.stderr ?? '').includes(noLazyFetchOption)
  );
}

// Why git did not run to completion, or would not read the repository, so every reader of the result says the same.
function runError(run: ReturnType<typeof spawnSync>): Error | undefined {
  if (run.error) return run.error;
  // A killed git has no status to tell it apart from one that answered "no".
  if (run.signal) return new Error(`git was stopped by ${run.signal}`);
  if (run.status !== gitFatalStatus) return undefined;
  const refusal = repositoryRefusal(String(run.stderr));
  return refusal === undefined ? undefined : new Error(refusal);
}

function runGit(directory: string, args: readonly string[], options: GitRunOptions = {}): GitResult {
  const prepared = prepareGit(directory, args, options);
  if ('failure' in prepared) return prepared.failure;
  const run = withOrphanCleanup(prepared.executable, () =>
    spawnSync(prepared.executable, prepared.spawnArguments, {
      ...spawnOptions(directory, options),
      encoding: 'utf8',
      input: options.input,
    }),
  );
  if (rejectedLazyFetchOption(prepared.spawnArguments, run))
    return failedResult(new Error(unsupportedLazyFetchRefusal), false);
  return {
    ok: !run.error && run.status === 0,
    status: run.status,
    // A spawn that never started leaves no output streams.
    stdout: run.stdout ?? '',
    stderr: run.stderr ?? '',
    error: runError(run),
    notFound: errorCode(run.error) === 'ENOENT',
  };
}

interface AsyncGitOptions {
  signal?: AbortSignal;
  maxBuffer?: number;
}

const runGitFile = promisify(execFile);

// The non-blocking form for the language server: the same executable and hardening, `-C directory`, no filter
// probe (it only runs rev-parse and config, which never pass file contents through a filter). Rejects as
// `execFile` does, with the exit status in `code`.
async function gitOutputAsync(
  directory: string,
  args: readonly string[],
  options: AsyncGitOptions = {},
): Promise<string> {
  const executable = gitExecutable(directory);
  if (executable === undefined) throw missingGitError();
  const { stdout } = await runGitFile(executable, gitArguments(directory, args, {}), {
    ...options,
    env: childEnvironment(),
    encoding: 'utf8',
    windowsHide: true,
  });
  return stdout;
}

/** Git's stdout, or the error `execFileSync` would have thrown for the same failure. */
function gitOutputOrThrow(directory: string, args: readonly string[], options: GitRunOptions = {}): string {
  const result = runGit(directory, args, options);
  if (result.error) throw result.error;
  if (!result.ok) {
    // Callers tell outcomes apart by these fields, as on an `execFileSync` error (git grep exits 1 for no match).
    const { status, stdout, stderr } = result;
    throw Object.assign(new Error(`Command failed: git ${args.join(' ')}\n${stderr}`), { status, stdout, stderr });
  }
  return result.stdout;
}

export { hardeningConfig as gitHardeningArguments, gitExecutable, gitOutputAsync, gitOutputOrThrow, runGit };
export type { GitResult };
