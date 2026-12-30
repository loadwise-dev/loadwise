// `agent init --hook block|warn|off`: runs `loadwise check --staged` from the git pre-commit hook, so any tool that
// commits through git gets findings on the lines it changed. The block is marked so other hooks' text survives.
import fs from 'node:fs';
import path from 'node:path';
import { writeFileAtomic } from '../system/atomic-write.js';
import { realTarget } from '../system/real-target.js';
import { replaceBlocks, withoutTrailingLineFeeds } from './managed-blocks.js';
import { errorCode } from '../system/error-code.js';
import { runGit } from '../system/git.js';
import type { MarkerPair } from '../types/managed-blocks.js';
import { relativePosix } from '../system/posix-path.js';

type HookMode = 'block' | 'warn' | 'off';

/** The hook text to write and whether an earlier `exit` keeps the block from running. */
interface HookText {
  text: string;
  unreachable?: boolean;
}

interface HookInstallResult {
  message: string;
  filename?: string;
}

const toolName = 'loadwise';
const blockStart = `# >>> ${toolName} pre-commit (managed by \`${toolName} agent init --hook\`)`;
const blockEnd = `# <<< ${toolName} pre-commit`;
const markerPairs: MarkerPair[] = [[blockStart, blockEnd]];
const hookModes: readonly HookMode[] = ['block', 'warn', 'off'];
const lefthookFiles = ['lefthook.yml', 'lefthook.yaml', '.lefthook.yml'];
const executableMode = 0o755;
const binary = `node_modules/.bin/${toolName}`;
const checkCommand = `${binary} check --staged`;

function gitOutput(directory: string, args: readonly string[]): string {
  const result = runGit(directory, args);
  if (result.notFound) throw new Error('git is required for --hook.');
  if (result.status !== 0) throw new Error('--hook needs a git repository: ' + result.stderr.trim());
  return result.stdout.trim();
}

function shellDoubleQuote(text: string) {
  return '"' + text.replaceAll(/[\\"$`]/g, '\\$&') + '"';
}

function shellDirectoryTarget(projectPath: string): string {
  // Keep cd inside this checkout even when CDPATH includes other worktrees.
  return projectPath === '.' ? projectPath : './' + projectPath;
}

// The hook runs under sh, which needs forward slashes even on Windows.
function projectPathFromGitRoot(gitRoot: string, projectRoot: string): string {
  return relativePosix(gitRoot, projectRoot) || '.';
}

// The block never calls `exit 0`: other tools' blocks may follow it in the same hook.
function hookBlock(mode: HookMode, projectPath: string): string {
  const onFindings = mode === 'block' ? '|| exit 1' : '|| true';
  const rootBinary =
    projectPath === '.'
      ? undefined
      : `${projectPath
          .split('/')
          .map(() => '..')
          .join('/')}/${binary}`;
  return [
    blockStart,
    `( cd ${shellDoubleQuote(shellDirectoryTarget(projectPath))} && if [ -x ${binary} ]; then`,
    `    ${checkCommand} ${onFindings}`,
    ...(rootBinary ? [`  elif [ -x ${rootBinary} ]; then`, `    ${rootBinary} check --staged ${onFindings}`] : []),
    `  else echo "${toolName}: not installed here, skipped"; fi ) ${onFindings}`,
    blockEnd,
  ].join('\n');
}

// An unindented `exit` or `exec command` ends the script, so nothing after it runs. `exec` with
// only redirections continues; indented lines are taken to sit inside a branch or function.
const unconditionalExitLine = /^(?:exit(?:\s+[^\s;#]+)?\s*|exec\s+[^\s<>&\d][^;#]*)(?:;\s*)?(?:#.*)?$/;
const blankOrCommentLine = /^\s*(?:#.*)?$/;

function lineStarts(text: string) {
  const starts = [0];
  for (let index = text.indexOf('\n'); index !== -1; index = text.indexOf('\n', index + 1)) starts.push(index + 1);
  return starts.filter((start) => start < text.length);
}

function lineAt(text: string, start: number) {
  const end = text.indexOf('\n', start);
  return text.slice(start, end === -1 ? text.length : end).replace(/\r$/, '');
}

function hasExitBefore(text: string, offset: number) {
  const before = text.slice(0, offset);
  return lineStarts(before).some((start) => unconditionalExitLine.test(lineAt(before, start)));
}

// The offset of a final `exit 0` (or other unconditional exit), so the block can run before it.
function trailingExitOffset(text: string) {
  const lastLine = lineStarts(text).findLast((start) => !blankOrCommentLine.test(lineAt(text, start)));
  return lastLine !== undefined && unconditionalExitLine.test(lineAt(text, lastLine)) ? lastLine : undefined;
}

function insertHookBlock(existing: string, block: string): string {
  const exitOffset = trailingExitOffset(existing);
  if (exitOffset === undefined) return withoutTrailingLineFeeds(existing) + '\n\n' + block + '\n';
  const before = existing.slice(0, exitOffset);
  return (before ? withoutTrailingLineFeeds(before) + '\n\n' : '') + block + '\n\n' + existing.slice(exitOffset);
}

// Returns { text, unreachable }: unreachable when an exit the block cannot be placed before still
// precedes it. A block that sits after an exit is moved before a trailing exit.
function withHookBlock(existing: string | undefined, block: string): HookText {
  if (existing === undefined || existing.trim() === '') return { text: '#!/bin/sh\n\n' + block + '\n' };
  const inPlace = replaceBlocks(existing, markerPairs, block);
  if (inPlace !== undefined && !hasExitBefore(inPlace, inPlace.indexOf(blockStart))) return { text: inPlace };
  const text = insertHookBlock(
    inPlace === undefined ? existing : (replaceBlocks(existing, markerPairs) ?? existing),
    block,
  );
  return { text, unreachable: hasExitBefore(text, text.indexOf(blockStart)) };
}

function lefthookInstructions(configName: string, mode: HookMode, projectPath: string): string {
  const command =
    `cd ${shellDoubleQuote(shellDirectoryTarget(projectPath))} && ${checkCommand}` +
    (mode === 'block' ? '' : ' || true');
  return [
    `${configName} found, so it was not edited. Add this under pre-commit.commands:`,
    `  ${toolName}:`,
    `    run: '${command.replaceAll("'", "''")}'`,
  ].join('\n');
}

function readIfPresent(filename: string): string | undefined {
  try {
    return fs.readFileSync(filename, 'utf8');
  } catch (error) {
    if (errorCode(error) === 'ENOENT') return undefined;
    throw error;
  }
}

// A temporary hooksPath may be staging a worktree hook before it becomes active.
// Keep Husky's managed hook when the persistent setting still points to its shim.
function usesHusky(gitRoot: string, husky: string, hooksDirectory: string): boolean {
  if (!fs.statSync(husky, { throwIfNoEntry: false })?.isDirectory()) return false;
  const shim = path.join(husky, '_');
  if (hooksDirectory === shim) return true;
  const config = runGit(gitRoot, ['config', '--show-scope', '--get-all', 'core.hooksPath']);
  if (config.status === 1) return true;
  if (config.status !== 0) return false;
  const scopes = config.stdout.trimEnd().split(/\r?\n/);
  // runGit disables hooks on config reads by appending its own command-line override.
  // Ignore only that final override when detecting an otherwise unconfigured checkout.
  if (scopes.at(-1) === 'command\t' + process.execPath) scopes.pop();
  if (scopes.length === 0) return true;
  if (!scopes.at(-1)?.startsWith('command\t')) return false;
  const persistent = scopes.filter((entry) => !entry.startsWith('command\t')).at(-1);
  return !!persistent && path.resolve(gitRoot, persistent.slice(persistent.indexOf('\t') + 1)) === shim;
}

function hookFilename(gitRoot: string): string {
  const hooksDirectory = path.resolve(gitRoot, gitOutput(gitRoot, ['rev-parse', '--git-path', 'hooks']));
  const husky = path.join(gitRoot, '.husky');
  if (usesHusky(gitRoot, husky, hooksDirectory)) return path.join(husky, 'pre-commit');
  return path.join(hooksDirectory, 'pre-commit');
}

// Deletes the hook when nothing but a shebang remains, since init created it.
function removeHook(filename: string, existing: string | undefined): HookInstallResult {
  const remaining = existing === undefined ? undefined : replaceBlocks(existing, markerPairs);
  if (remaining === undefined) return { message: `No ${toolName} pre-commit block to remove.` };
  if (remaining.replace(/^#!.*\n?/, '').trim() === '') {
    fs.rmSync(filename);
    return { filename, message: `Removed ${filename}, which held only the ${toolName} block.` };
  }
  writeFileAtomic(filename, remaining);
  return { filename, message: `Removed the ${toolName} block from ${filename}.` };
}

// Returns { message, filename? } describing what changed.
function isHookMode(mode: string): mode is HookMode {
  return hookModes.some((candidate) => candidate === mode);
}

function isSharedWorktreeHook(gitRoot: string, resolvedHook: string): boolean {
  const commonDir = realTarget(path.resolve(gitRoot, gitOutput(gitRoot, ['rev-parse', '--git-common-dir'])));
  if (path.relative(path.join(commonDir, 'hooks', 'pre-commit'), resolvedHook)) return false;
  const gitDir = realTarget(path.resolve(gitRoot, gitOutput(gitRoot, ['rev-parse', '--git-dir'])));
  return path.relative(commonDir, gitDir) !== '';
}

function sharedHookInstructions(mode: HookMode): string {
  const changeScope =
    mode === 'off'
      ? 'To remove Loadwise only here, prepare a local copy before changing this checkout’s routing.'
      : 'If the shared hooks directory is inside the primary checkout, rerun this command in the corresponding project there to update the hook for all worktrees that inherit it.';
  const verifyBlock =
    mode === 'off'
      ? 'confirm the Loadwise block is absent from .loadwise-hooks/pre-commit'
      : 'confirm the Loadwise block is present in .loadwise-hooks/pre-commit';
  return [
    'This Git hook is shared with other worktrees.',
    changeScope,
    'Keep existing hook-manager routing. For unmanaged hooks, prepare operator-owned, ignored and untracked .loadwise-hooks with every existing check and its trusted helper files.',
    `Run this command with a temporary core.hooksPath override, ${verifyBlock}, and test the replacement hooks before switching Git to them.`,
    'See the linked Git worktrees guide for keeping copied checks current and restoring inherited routing.',
    'Only after verification, with worktree-specific configuration enabled (see "git help worktree"), run:\n' +
      '  git config --worktree core.hooksPath .loadwise-hooks',
  ].join(' ');
}

function installHook(projectRoot: string, mode: string): HookInstallResult {
  if (!isHookMode(mode)) throw new Error('--hook must be block, warn or off.');
  const resolvedProject = realTarget(path.resolve(projectRoot));
  const gitRoot = realTarget(gitOutput(resolvedProject, ['rev-parse', '--show-toplevel']));
  const projectPath = projectPathFromGitRoot(gitRoot, resolvedProject);
  const lefthookName = lefthookFiles.find((name) => fs.existsSync(path.join(gitRoot, name)));
  if (mode !== 'off' && lefthookName) return { message: lefthookInstructions(lefthookName, mode, projectPath) };
  const filename = hookFilename(gitRoot);
  const resolvedHook = realTarget(filename);
  const relHook = path.relative(gitRoot, resolvedHook);
  if (!relHook || relHook === '..' || relHook.startsWith('..' + path.sep) || path.isAbsolute(relHook)) {
    if (isSharedWorktreeHook(gitRoot, resolvedHook)) throw new Error(sharedHookInstructions(mode));
    throw new Error(`Refusing to write git hook outside repository root: ${filename}`);
  }
  const existing = readIfPresent(filename);
  if (mode === 'off') return removeHook(filename, existing);
  const { text: next, unreachable } = withHookBlock(existing, hookBlock(mode, projectPath));
  const warning = unreachable
    ? `\nWarning: ${filename} runs \`exit\` or \`exec\` before the ${toolName} block, so the block may not run.`
    : '';
  if (next === existing) return { filename, message: `${filename} is already up to date.` + warning };
  fs.mkdirSync(path.dirname(filename), { recursive: true });
  writeFileAtomic(filename, next, executableMode);
  return { filename, message: `Wrote ${filename} (${mode} mode).` + warning };
}

export { installHook };
