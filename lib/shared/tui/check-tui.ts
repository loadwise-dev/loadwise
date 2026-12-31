import { spawn, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import type { ParsedCheckOptions } from '../check-args.js';
import { checkerGroupVariable } from '../check-watch-process.js';
import { stopChildGracefully, trackCheckerChild } from '../reporting/spawn-checker.js';
import { childEnvironment } from '../system/child-environment.js';
import { supportsColor } from '../system/terminal-style.js';
import { buildFixArgs, bulkSafeTargets, fixBatches, readFixResult } from './fixes.js';
import { navigationAction, searchAction } from './keyboard.js';
import { canRenderFrame, renderFrame, layoutHeights } from './render.js';
import {
  applyAction,
  prepareRows,
  createInitialTuiState,
  formatFindingForClipboard,
  parseCheckJsonToTuiFindings,
  type TuiFinding,
  type TuiParsedReport,
  type TuiRow,
  type TuiState,
} from './state.js';

interface CommandResult {
  code: number;
  stdout: string;
  stderr: string;
}

const firstFailureExitCode = 2;

function parseScan({ stdout, code }: CommandResult, directory: string): TuiParsedReport {
  const report = parseCheckJsonToTuiFindings(stdout, directory);
  if (code >= firstFailureExitCode && !report.coverage.length) report.coverage.push(`Scan incomplete (exit ${code})`);
  return report;
}

function checkArgs(args: readonly string[], output: string[]): string[] {
  const separator = args.indexOf('--');
  const forwarded = args.filter((arg, index) => arg !== '--tui' || (separator !== -1 && index > separator));
  return ['check', ...output, ...forwarded];
}

function runLoadwiseSubprocess(
  cliArgs: readonly string[],
  onSpawn?: (child: ChildProcess | undefined) => void,
  safeOnly = false,
): Promise<CommandResult> {
  const entry = process.argv[1];
  return new Promise<CommandResult>((resolve) => {
    const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
    const child = spawn(process.execPath, [entry, ...cliArgs], {
      detached,
      windowsHide: true,
      env: childEnvironment({ [checkerGroupVariable]: '1', LOADWISE_TUI_SAFE_ONLY: safeOnly ? '1' : undefined }),
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    trackCheckerChild(child, detached);
    onSpawn?.(child);
    const stdoutChunks: Buffer[] = [];
    const stderrChunks: Buffer[] = [];
    child.stdout?.on('data', (chunk: Buffer) => stdoutChunks.push(chunk));
    child.stderr?.on('data', (chunk: Buffer) => stderrChunks.push(chunk));
    child.on('error', (error: Error) => resolve({ code: 2, stdout: '', stderr: error.message }));
    child.on('close', (code) => {
      resolve({
        code: code ?? 2,
        stdout: Buffer.concat(stdoutChunks).toString('utf8'),
        stderr: Buffer.concat(stderrChunks).toString('utf8'),
      });
    });
  })
    .catch((error: unknown) => ({
      code: 2,
      stdout: '',
      stderr: error instanceof Error ? error.message : String(error),
    }))
    .finally(() => onSpawn?.(undefined));
}

function runNonTtyFallback(args: readonly string[]): Promise<number> {
  process.stderr.write('Note: stdout/stdin is not a TTY; falling back to --format grouped.\n');
  const forwarded = checkArgs(args, ['--format', 'grouped']);
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [process.argv[1], ...forwarded], {
      env: childEnvironment(),
      stdio: 'inherit',
    });
    trackCheckerChild(child, false);
    child.on('error', (error: Error) => {
      process.stderr.write(`${error.message}\n`);
      resolve(2);
    });
    child.on('close', (code) => resolve(code ?? 2));
  });
}

function editorUriScheme(env: NodeJS.ProcessEnv = process.env): string {
  const hint = [env.VSCODE_GIT_ASKPASS_NODE, env.VSCODE_GIT_ASKPASS_MAIN, env.VSCODE_CLI, env.TERM_PROGRAM]
    .filter((value): value is string => typeof value === 'string' && value.length > 0)
    .join(' ')
    .toLowerCase();
  if (hint.includes('vscodium')) return 'vscodium';
  if (hint.includes('cursor')) return 'cursor';
  if (hint.includes('windsurf')) return 'windsurf';
  return 'vscode';
}

function openInEditor(absPath: string, line?: number, column?: number): Promise<boolean> {
  const slashPath = absPath.replaceAll('\\', '/');
  const normalized = slashPath.startsWith('/') ? slashPath : `/${slashPath}`;
  const encoded = normalized
    .split('/')
    .map((part, index) => (index === 1 && /^[A-Za-z]:$/.test(part) ? part : encodeURIComponent(part)))
    .join('/');
  let uri = `${editorUriScheme()}://file${encoded}`;
  if (line !== undefined) {
    uri += `:${line}`;
    if (column !== undefined) uri += `:${column}`;
  }
  const [cmd, cmdArgs] =
    process.platform === 'win32'
      ? [
          path.join(process.env.SystemRoot ?? 'C:\\Windows', 'System32', 'rundll32.exe'),
          ['url.dll,FileProtocolHandler', uri],
        ]
      : process.platform === 'darwin'
        ? ['/usr/bin/open', [uri]]
        : ['/usr/bin/xdg-open', [uri]];
  return new Promise<boolean>((resolve) => {
    const child = spawn(cmd, cmdArgs, { detached: true, stdio: 'ignore' });
    child.once('error', () => resolve(false));
    child.once('close', (code) => resolve(code === 0));
    child.unref();
  }).catch(() => false);
}

const maxCachedSourceFiles = 100;
const maxCachedSourceChars = 4 * 1024 * 1024;
const maxCachedSourceLines = 100_000;

function sourceSnippets() {
  const files = new Map<string, { lines: string[]; length: number }>();
  let chars = 0;
  let lineCount = 0;
  let selected: TuiFinding | undefined;
  let snippet: readonly string[] | undefined;

  function readLines(file: string) {
    const cached = files.get(file);
    if (cached) {
      files.delete(file);
      files.set(file, cached);
      return cached.lines;
    }
    const content = fs.readFileSync(file, 'utf8');
    const lines = content.split(/\r?\n/);
    if (content.length > maxCachedSourceChars || lines.length > maxCachedSourceLines) return lines;
    chars += content.length;
    lineCount += lines.length;
    files.set(file, { lines, length: content.length });
    for (const [oldest, source] of files) {
      if (files.size <= maxCachedSourceFiles && chars <= maxCachedSourceChars && lineCount <= maxCachedSourceLines)
        break;
      files.delete(oldest);
      chars -= source.length;
      lineCount -= source.lines.length;
    }
    return lines;
  }

  return {
    get(finding: TuiFinding) {
      if (selected !== finding) {
        selected = finding;
        snippet = readSourceSnippet(readLines, finding);
      }
      return snippet;
    },
    clear() {
      files.clear();
      chars = 0;
      lineCount = 0;
      selected = undefined;
      snippet = undefined;
    },
  };
}

function readSourceSnippet(readLines: (file: string) => string[], finding: TuiFinding): readonly string[] | undefined {
  if (!finding.absPath || !finding.line || finding.line < 1) return undefined;
  let lines: string[];
  try {
    lines = readLines(finding.absPath);
  } catch {
    return undefined;
  }
  const start = Math.max(1, finding.line - 2);
  const end = Math.min(lines.length, finding.line + 2);
  if (start > end) return undefined;
  const width = String(end).length;
  const snippet: string[] = [];
  for (let lineNo = start; lineNo <= end; lineNo++) {
    const marker = lineNo === finding.line ? '▶' : ' ';
    const num = String(lineNo).padStart(width, ' ');
    snippet.push(`${marker} ${num} │ ${lines[lineNo - 1] ?? ''}`);
  }
  return snippet;
}

async function copyToClipboard(text: string): Promise<boolean> {
  const candidates: Array<[string, string[]]> =
    process.platform === 'win32'
      ? [[path.join(process.env.SystemRoot ?? 'C:\\Windows', 'System32', 'clip.exe'), []]]
      : process.platform === 'darwin'
        ? [['/usr/bin/pbcopy', []]]
        : [
            ['/usr/bin/wl-copy', []],
            ['/usr/bin/xclip', ['-selection', 'clipboard']],
          ];

  const attempt = (cmd: string, cmdArgs: string[]) =>
    new Promise<boolean>((resolve) => {
      const child = spawn(cmd, cmdArgs, { stdio: ['pipe', 'ignore', 'ignore'] });
      child.on('error', () => resolve(false));
      child.on('close', (code) => resolve(code === 0));
      child.stdin.on('error', () => resolve(false));
      child.stdin.end(text);
    }).catch(() => false);
  for (const [command, args] of candidates) {
    if (await attempt(command, args)) return true;
  }
  return false;
}

const spinnerFrames = ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'] as const;
const spinnerIntervalMs = 80;

async function initialScan(scanArgs: string[]): Promise<CommandResult> {
  if (!process.stderr.isTTY) return runLoadwiseSubprocess(scanArgs);
  const color = supportsColor(process.stderr);
  let frameIdx = 0;
  const spinner = setInterval(() => {
    const ch = spinnerFrames[frameIdx % spinnerFrames.length];
    frameIdx++;
    process.stderr.write(
      `\r\x1b[K${color ? '\x1b[38;5;81m' : ''}${ch}${color ? '\x1b[0m' : ''} Scanning project for Loadwise TUI...`,
    );
  }, spinnerIntervalMs);
  try {
    return await runLoadwiseSubprocess(scanArgs);
  } finally {
    clearInterval(spinner);
    process.stderr.write('\r\x1b[K');
  }
}

export async function runCheckTui(args: readonly string[], options: ParsedCheckOptions): Promise<number> {
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    return runNonTtyFallback(args);
  }

  const scanArgs = checkArgs(args, ['--json']);
  const color = supportsColor(process.stdout);
  const scan = await initialScan(scanArgs);
  let lastExitCode = scan.code;

  let parsed: TuiParsedReport;
  try {
    parsed = parseScan(scan, options.directory);
  } catch {
    process.stderr.write(`${scan.stderr.trim() || 'Loadwise returned an invalid scan report.'}\n`);
    return 2;
  }

  let state: TuiState = createInitialTuiState(options.directory, parsed);
  const sourceCache = sourceSnippets();
  const getSnippet = sourceCache.get;
  let cachedKey = '';
  let cachedFindings: TuiState['findings'] | undefined;
  let cachedExpanded: TuiState['expandedGroups'] | undefined;
  let cachedRows: TuiRow[] = [];
  let rowsForGroups: ReturnType<typeof prepareRows> | undefined;
  let busy = false;
  let stale = scan.code >= firstFailureExitCode;
  let cleanedUp = false;
  let activeChild: ChildProcess | undefined;

  const stdout = process.stdout;
  const stdin = process.stdin;

  // Key row caching on row-affecting fields so cursor moves, detail toggles, and status updates stay O(1).
  const getRows = () => {
    const key = `${state.mode}\0${state.sevFilter}\0${state.checkerFilter}\0${state.fixableOnly}\0${state.query}`;
    if (!rowsForGroups || cachedKey !== key || cachedFindings !== state.findings) {
      cachedKey = key;
      cachedFindings = state.findings;
      rowsForGroups = prepareRows(state);
      cachedExpanded = undefined;
    }
    if (cachedExpanded !== state.expandedGroups) {
      cachedExpanded = state.expandedGroups;
      cachedRows = rowsForGroups(cachedExpanded);
    }
    return cachedRows;
  };

  // Open just the first group's preview without re-sorting the report for each simulated key.
  const firstGroup = getRows()[0];
  if (firstGroup?.kind === 'group') {
    state.expandedGroups = new Set([firstGroup.key]);
    state.cursor = 1;
    state.detailOpen = true;
  }

  let waitingForDrain = false;
  let lastFrame = '';
  let lastCols = 0;
  let lastRows = 0;

  const onDrain = () => {
    waitingForDrain = false;
    render();
  };

  const onResize = () => {
    if (lastCols !== (stdout.columns ?? 80) || lastRows !== (stdout.rows ?? 24)) render();
  };

  const render = () => {
    if (cleanedUp) return;
    const cols = stdout.columns ?? 80;
    const termRows = stdout.rows ?? 24;
    if (state.confirmUnsafeId && !canRenderFrame(cols, termRows)) {
      state = applyAction(state, { type: 'clearConfirm' });
    }
    if (waitingForDrain) return;
    lastCols = cols;
    lastRows = termRows;
    // Windows consoles may wrap the last cell before the trailing clear-to-end sequence.
    const frameCols = process.platform === 'win32' && canRenderFrame(cols - 1, termRows) ? cols - 1 : cols;
    const frame = renderFrame(state, getRows(), { cols: frameCols, termRows, color, sourceSnippet: getSnippet });
    if (frame === lastFrame) return;
    lastFrame = frame;
    if (!stdout.write(frame)) {
      waitingForDrain = true;
      stdout.once('drain', onDrain);
    }
  };

  const getListHeight = () => {
    const rows = getRows();
    const activeDetail = !state.helpOpen && state.detailOpen && rows[state.cursor]?.kind === 'finding';
    return layoutHeights(stdout.rows || 24, activeDetail).listHeight;
  };

  const wasRaw = Boolean(stdin.isRaw);
  const wasFlowing = stdin.readableFlowing;
  let onKeypress: (str: string | undefined, key: readline.Key | undefined) => void = () => {};
  let onSigInt: () => void = () => {};
  let onSigTerm: () => void = () => {};
  let onDisconnect: () => void = () => {};

  const stopActiveChild = () => {
    if (!activeChild) return;
    try {
      stopChildGracefully(activeChild);
    } catch {
      // Child may already have exited.
    }
    activeChild = undefined;
  };

  const cleanup = () => {
    if (cleanedUp) return;
    cleanedUp = true;
    stopActiveChild();
    stdout.off('resize', onResize);
    stdout.off('drain', onDrain);
    stdin.off('keypress', onKeypress);
    stdin.off('end', onDisconnect);
    stdin.off('close', onDisconnect);
    process.off('SIGINT', onSigInt);
    process.off('SIGTERM', onSigTerm);
    if (stdin.isTTY) {
      try {
        stdin.setRawMode(wasRaw);
      } catch {
        // Ignore raw mode restore errors on closed streams.
      }
    }
    if (!wasFlowing) stdin.pause();
    stdout.write('\x1b[?25h\x1b[?1049l');
  };

  return new Promise<number>((resolve, reject) => {
    const finish = (code: number) => {
      cleanup();
      resolve(code);
    };

    const setStatus = (message: string) => {
      state = applyAction(state, { type: 'setStatus', message });
      render();
    };

    const trackChild = (child: ChildProcess | undefined) => {
      activeChild = child;
    };

    const runFixes = async (targets: TuiFinding[], bulk = false) => {
      if (!targets.length) {
        setStatus('No safe fixes in current view (unsafe fixes require individual f + y).');
        return;
      }
      busy = true;
      let applied = 0;
      let failure = '';
      const safeOnly = targets.every((target) => target.fixSafety === 'safe');
      try {
        for (const { checkerShort, ids } of fixBatches(targets)) {
          const label = bulk
            ? `${ids.length} safe ${checkerShort} fix${ids.length === 1 ? '' : 'es'}`
            : `fix #${ids[0]}`;
          setStatus(`Applying ${label}...`);
          const result = await runLoadwiseSubprocess(buildFixArgs(checkerShort, ids, options), trackChild, safeOnly);
          if (cleanedUp) return;
          const { fixed, reason } = readFixResult(result.stdout, ids);
          if (fixed.size) {
            state = applyAction(state, { type: 'markFixed', ids: fixed, checkerShort });
            sourceCache.clear();
            applied += fixed.size;
          }
          if (fixed.size < ids.length) {
            failure ||= reason || result.stderr.trim().split(/\r?\n/, 1)[0] || 'no applied fix reported';
          }
        }
        if (!bulk) {
          const id = targets[0].id;
          setStatus(applied ? `Fixed #${id}.` : `Fix #${id} failed: ${failure}`);
          return;
        }
        const failed = targets.length - applied;
        setStatus(
          `Applied ${applied} safe fix${applied === 1 ? '' : 'es'}${failed ? ` (${failed} failed): ${failure}` : ''}.`,
        );
      } finally {
        busy = false;
      }
    };

    const rescan = async () => {
      const selection = getRows()[state.cursor];
      const previous = state;
      busy = true;
      setStatus('Rescanning...');
      try {
        const result = await runLoadwiseSubprocess(scanArgs, trackChild);
        if (cleanedUp) return;
        lastExitCode = result.code;
        let nextParsed: TuiParsedReport;
        try {
          nextParsed = parseScan(result, options.directory);
        } catch {
          lastExitCode = 2;
          stale = true;
          const detail = result.stderr.trim().split(/\r?\n/, 1)[0] || 'invalid scan report';
          state = applyAction(state, {
            type: 'setStatus',
            message: `Rescan failed: ${detail}. Showing previous scan.`,
          });
          return;
        }
        sourceCache.clear();
        stale = result.code >= firstFailureExitCode;
        const message = result.code >= firstFailureExitCode ? 'Rescan incomplete.' : 'Rescan complete.';
        state = {
          ...createInitialTuiState(options.directory, nextParsed, message),
          mode: state.mode,
          sevFilter: state.sevFilter,
          checkerFilter: state.checkerFilter,
          fixableOnly: state.fixableOnly,
          query: state.query,
          expandedGroups: state.expandedGroups,
        };
        const index = getRows().findIndex((row) => {
          if (selection?.kind === 'group') return row.kind === 'group' && row.key === selection.key;
          if (row.kind !== 'finding' || !selection?.finding.id) return false;
          return row.finding.id === selection.finding.id && row.finding.checkerShort === selection.finding.checkerShort;
        });
        if (index >= 0) {
          state.cursor = index;
          state.scrollTop = previous.scrollTop;
          state.detailOpen = previous.detailOpen;
        } else if (getRows().length) {
          state.cursor = Math.min(previous.cursor, getRows().length - 1);
        }
      } finally {
        busy = false;
        render();
      }
    };

    const copyFinding = async (row: TuiRow | undefined) => {
      if (row?.kind !== 'finding') {
        setStatus('Select a finding to copy.');
        return;
      }
      const { finding } = row;
      const beforeCopy = state;
      const ok = await copyToClipboard(formatFindingForClipboard(finding, getSnippet(finding)));
      if (cleanedUp || beforeCopy !== state) return;
      const label = finding.id ? `#${finding.id}` : finding.ruleId;
      setStatus(ok ? `✓ Copied ${label} to clipboard.` : 'Could not copy to clipboard.');
    };

    const openFinding = async (row: TuiRow | undefined) => {
      if (row?.kind !== 'finding' || !row.finding.absPath) {
        setStatus('Select a finding with a file path to open.');
        return;
      }
      const { finding } = row;
      if (!fs.existsSync(finding.absPath)) {
        setStatus(`File not found: ${finding.absPath}`);
        return;
      }
      const beforeOpen = state;
      const opened = await openInEditor(finding.absPath, finding.line, finding.column);
      if (cleanedUp || beforeOpen !== state) return;
      setStatus(opened ? `Opened ${finding.location} in editor.` : `Could not open ${finding.location} in editor.`);
    };

    const fixFinding = (row: TuiRow | undefined) => {
      if (row?.kind !== 'finding' || !row.finding.fixable || row.finding.fixed) {
        setStatus('Select a fixable finding to apply a fix.');
      } else if (row.finding.fixSafety === 'unsafe') {
        state = applyAction(state, { type: 'requestUnsafeConfirm', id: row.finding.id });
        render();
      } else {
        void runFixes([row.finding]);
      }
    };

    const confirmFix = (text: string) => {
      const row = getRows()[state.cursor];
      if (text.toLowerCase() === 'y' && row?.kind === 'finding' && row.finding.id === state.confirmUnsafeId) {
        state = { ...state, confirmUnsafeId: null };
        void runFixes([row.finding]);
        return;
      }
      state = applyAction(state, { type: 'clearConfirm' });
      render();
    };

    const escape = () => {
      if (state.helpOpen) state = applyAction(state, { type: 'toggleHelp' });
      else if (state.detailOpen) state = { ...state, detailOpen: false };
      else if (state.query) state = applyAction(state, { type: 'clearSearch' });
      else return finish(lastExitCode);
      render();
    };

    const handleCommand = (text: string, key: readline.Key) => {
      const listHeight = getListHeight();
      const action = navigationAction(text, key, listHeight);
      if (state.helpOpen && action?.type !== 'toggleHelp') {
        if (action?.type === 'move') state.helpOffset = Math.max(0, (state.helpOffset ?? 0) + action.delta);
        else if (action?.type === 'top' || key.name === 'home') state.helpOffset = 0;
        else if (action?.type === 'bottom' || key.name === 'end') state.helpOffset = Number.MAX_SAFE_INTEGER;
        else return;
        render();
        return;
      }
      if (text === 'f' || text === 'F') {
        if (waitingForDrain) return;
        if (stale) return setStatus('Fixes paused. Press r to rescan successfully before applying fixes.');
      }
      const rows = getRows();
      if (action) {
        state = applyAction(state, action, listHeight, rows);
        render();
        return;
      }
      const row = rows[state.cursor];
      if (text === 'r') void rescan();
      else if (text === 'y') void copyFinding(row);
      else if (text === 'o') void openFinding(row);
      else if (text === 'f') fixFinding(row);
      else if (text === 'F') void runFixes(bulkSafeTargets(state, row), true);
    };

    onKeypress = (text = '', key = {}) => {
      if (key.ctrl && key.name === 'c') return finish(130);
      if (busy) return;
      if (!canRenderFrame(stdout.columns ?? 80, stdout.rows ?? 24)) {
        if (key.name === 'q') finish(lastExitCode);
        return;
      }
      if (state.confirmUnsafeId) return confirmFix(waitingForDrain ? '' : text);
      if (state.searchActive) {
        const action = searchAction(state.query, text, key);
        if (action) {
          state = applyAction(state, action);
          render();
        }
        return;
      }
      if (key.name === 'q') return finish(lastExitCode);
      if (key.name === 'escape') return escape();
      handleCommand(text, key);
    };

    onSigInt = () => finish(130);
    onSigTerm = () => finish(143);
    onDisconnect = () => finish(busy ? 130 : lastExitCode);
    try {
      stdout.write('\x1b[?1049h\x1b[?25l');
      readline.emitKeypressEvents(stdin);
      stdin.setRawMode(true);
      stdout.on('resize', onResize);
      stdin.on('keypress', onKeypress);
      stdin.once('end', onDisconnect);
      stdin.once('close', onDisconnect);
      process.once('SIGINT', onSigInt);
      process.once('SIGTERM', onSigTerm);
      stdin.resume();
      render();
    } catch (error) {
      cleanup();
      reject(error);
    }
  });
}
