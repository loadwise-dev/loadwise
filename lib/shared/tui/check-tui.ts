import { spawn, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import type { ParsedCheckOptions } from '../check-args.js';
import { supportsColor } from '../system/terminal-style.js';
import { renderFrame, layoutHeights } from './render.js';
import {
  applyAction,
  buildVisibleRows,
  clampCursor,
  createInitialTuiState,
  parseCheckJsonToTuiFindings,
  type TuiParsedReport,
  type TuiRow,
  type TuiState,
} from './state.js';

interface CommandResult {
  code: number;
  stdout: string;
  stderr: string;
}

function stripTuiFlag(args: readonly string[]): string[] {
  const result: string[] = [];
  for (const arg of args) {
    if (arg === '--tui') continue;
    result.push(arg);
  }
  return result;
}

function runLoadwiseSubprocess(
  cliArgs: readonly string[],
  onSpawn?: (child: ChildProcess | undefined) => void,
): Promise<CommandResult> {
  const entry = process.argv[1];
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [entry, ...cliArgs], {
      env: process.env,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    onSpawn?.(child);
    const stdoutChunks: Buffer[] = [];
    const stderrChunks: Buffer[] = [];
    child.stdout?.on('data', (chunk: Buffer) => stdoutChunks.push(chunk));
    child.stderr?.on('data', (chunk: Buffer) => stderrChunks.push(chunk));
    child.on('error', (error: Error) => {
      onSpawn?.(undefined);
      resolve({ code: 2, stdout: '', stderr: error.message });
    });
    child.on('close', (code) => {
      onSpawn?.(undefined);
      resolve({
        code: code ?? 2,
        stdout: Buffer.concat(stdoutChunks).toString('utf8'),
        stderr: Buffer.concat(stderrChunks).toString('utf8'),
      });
    });
  });
}

function runNonTtyFallback(args: readonly string[]): Promise<number> {
  process.stderr.write('Note: stdout/stdin is not a TTY; falling back to --format grouped.\n');
  const forwarded = ['check', ...stripTuiFlag(args), '--format', 'grouped'];
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [process.argv[1], ...forwarded], {
      env: process.env,
      stdio: 'inherit',
    });
    child.on('error', (error: Error) => {
      process.stderr.write(`${error.message}\n`);
      resolve(2);
    });
    child.on('close', (code) => resolve(code ?? 2));
  });
}

function buildFixArgs(checkerShort: string, id: string, options: ParsedCheckOptions): string[] {
  const args = [checkerShort, options.directory, '--fix', '--only', id];
  if (options.values.config) args.push('--loadwise-config', options.values.config);
  return args;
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

function openInEditor(absPath: string, line?: number, column?: number): void {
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
  const child = spawn(cmd, cmdArgs, { detached: true, stdio: 'ignore' });
  child.on('error', () => {});
  child.unref();
}

const spinnerFrames = ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'] as const;

export async function runCheckTui(args: readonly string[], options: ParsedCheckOptions): Promise<number> {
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    return runNonTtyFallback(args);
  }

  const scanArgs = ['check', ...stripTuiFlag(args), '--json'];
  const color = supportsColor(process.stdout);

  let frameIdx = 0;
  const spinner = setInterval(() => {
    const ch = spinnerFrames[frameIdx % spinnerFrames.length];
    frameIdx++;
    process.stderr.write(
      `\r\x1b[K${color ? '\x1b[38;5;81m' : ''}${ch}${color ? '\x1b[0m' : ''} Scanning project for Loadwise TUI...`,
    );
  }, 80);
  let scan: CommandResult;
  try {
    scan = await runLoadwiseSubprocess(scanArgs);
  } finally {
    clearInterval(spinner);
    process.stderr.write('\r\x1b[K');
  }
  let lastExitCode = scan.code;

  let parsed: TuiParsedReport;
  try {
    parsed = parseCheckJsonToTuiFindings(scan.stdout, options.directory);
  } catch {
    if (scan.stderr.trim()) process.stderr.write(`${scan.stderr.trim()}\n`);
    return scan.code || 2;
  }

  let state: TuiState = createInitialTuiState(options.directory, parsed);
  let cachedKey = '';
  let cachedFindings: TuiState['findings'] | undefined;
  let cachedExpanded: TuiState['expandedGroups'] | undefined;
  let cachedRows: TuiRow[] = [];
  let busy = false;
  let cleanedUp = false;
  let activeChild: ChildProcess | undefined;

  const stdout = process.stdout;
  const stdin = process.stdin;

  // Key row caching on row-affecting fields so cursor moves, detail toggles, and status updates stay O(1).
  const getRows = () => {
    const key = `${state.mode}\0${state.sevFilter}\0${state.checkerFilter}\0${state.fixableOnly}\0${state.query}`;
    if (cachedKey !== key || cachedFindings !== state.findings || cachedExpanded !== state.expandedGroups) {
      cachedKey = key;
      cachedFindings = state.findings;
      cachedExpanded = state.expandedGroups;
      cachedRows = buildVisibleRows(state);
    }
    return cachedRows;
  };

  const render = () => {
    if (cleanedUp) return;
    const cols = stdout.columns || 80;
    const termRows = stdout.rows || 24;
    stdout.write(renderFrame(state, getRows(), cols, termRows, color));
  };

  const getListHeight = () => {
    const rows = getRows();
    const activeDetail = state.detailOpen && rows[state.cursor]?.kind === 'finding';
    return layoutHeights(stdout.rows || 24, activeDetail).listHeight;
  };

  const onResize = () => {
    clampCursor(state, getRows(), getListHeight());
    render();
  };
  let onKeypress: (str: string | undefined, key: readline.Key | undefined) => void = () => {};
  let onSigInt: () => void = () => {};
  let onSigTerm: () => void = () => {};

  const stopActiveChild = () => {
    if (!activeChild) return;
    try {
      activeChild.kill();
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
    stdin.off('keypress', onKeypress);
    process.off('SIGINT', onSigInt);
    process.off('SIGTERM', onSigTerm);
    if (stdin.isTTY) {
      try {
        stdin.setRawMode(false);
      } catch {
        // Ignore raw mode restore errors on closed streams.
      }
    }
    stdin.pause();
    stdout.write('\x1b[?25h\x1b[?1049l');
  };

  return new Promise<number>((resolve) => {
    const finish = (code: number) => {
      cleanup();
      resolve(code);
    };

    const runFix = async (id: string, checkerShort: string) => {
      busy = true;
      state = applyAction(state, { type: 'setStatus', message: `Applying fix #${id}...` });
      render();
      try {
        const res = await runLoadwiseSubprocess(buildFixArgs(checkerShort, id, options), (child) => {
          activeChild = child;
        });
        if (cleanedUp) return;
        if (res.code === 0) {
          state = applyAction(state, { type: 'markFixed', id });
        } else {
          const detail = res.stderr.trim().split(/\r?\n/, 1)[0] || `exit ${res.code}`;
          state = applyAction(state, { type: 'setStatus', message: `Fix #${id} failed: ${detail}` });
        }
      } finally {
        busy = false;
        render();
      }
    };

    const rescan = async () => {
      busy = true;
      state = applyAction(state, { type: 'setStatus', message: 'Rescanning...' });
      render();
      try {
        scan = await runLoadwiseSubprocess(scanArgs, (child) => {
          activeChild = child;
        });
        if (cleanedUp) return;
        lastExitCode = scan.code;
        try {
          const nextParsed = parseCheckJsonToTuiFindings(scan.stdout, options.directory);
          const fresh = createInitialTuiState(options.directory, nextParsed, 'Rescan complete.');
          state = {
            ...fresh,
            mode: state.mode,
            sevFilter: state.sevFilter,
            checkerFilter: state.checkerFilter,
            fixableOnly: state.fixableOnly,
            query: state.query,
            expandedGroups: new Set(state.expandedGroups),
          };
          clampCursor(state, getRows(), getListHeight());
        } catch {
          state = applyAction(state, { type: 'setStatus', message: 'Rescan returned invalid JSON.' });
        }
      } finally {
        busy = false;
        render();
      }
    };

    onKeypress = (str: string | undefined, key: readline.Key | undefined) => {
      const name = key?.name ?? '';
      const ctrl = Boolean(key?.ctrl);

      if (ctrl && name === 'c') {
        finish(lastExitCode);
        return;
      }
      if (busy) return;

      if (state.confirmUnsafeId) {
        const pendingId = state.confirmUnsafeId;
        state = { ...state, confirmUnsafeId: null };
        if (str === 'y' || str === 'Y') {
          const target = state.findings.find((f) => f.id === pendingId);
          if (target) {
            void runFix(target.id, target.checkerShort);
            return;
          }
        }
        state = applyAction(state, { type: 'clearConfirm' });
        render();
        return;
      }

      if (state.searchActive) {
        if (name === 'escape') {
          state = applyAction(state, { type: 'clearSearch' });
        } else if (name === 'return' || name === 'enter') {
          state = applyAction(state, { type: 'endSearch' });
        } else if (name === 'backspace') {
          state = applyAction(state, { type: 'setQuery', query: state.query.slice(0, -1) });
        } else if (str && str >= ' ' && !ctrl && !key?.meta) {
          state = applyAction(state, { type: 'setQuery', query: state.query + str });
        }
        render();
        return;
      }

      const listHeight = getListHeight();
      if (name === 'q' || (name === 'escape' && !state.query && !state.helpOpen && !state.detailOpen)) {
        finish(lastExitCode);
        return;
      }
      if (name === 'escape') {
        if (state.helpOpen) state = applyAction(state, { type: 'toggleHelp' });
        else if (state.detailOpen) state = { ...state, detailOpen: false };
        else if (state.query) state = applyAction(state, { type: 'clearSearch' });
        render();
        return;
      }
      if (name === 'up' || str === 'k') state = applyAction(state, { type: 'move', delta: -1 }, listHeight);
      else if (name === 'down' || str === 'j') state = applyAction(state, { type: 'move', delta: 1 }, listHeight);
      else if (name === 'pageup') state = applyAction(state, { type: 'move', delta: -listHeight }, listHeight);
      else if (name === 'pagedown') state = applyAction(state, { type: 'move', delta: listHeight }, listHeight);
      else if (str === 'g') state = applyAction(state, { type: 'top' }, listHeight);
      else if (str === 'G') state = applyAction(state, { type: 'bottom' }, listHeight);
      else if (name === 'return' || name === 'enter' || name === 'space') {
        state = applyAction(state, { type: 'toggle' }, listHeight);
      } else if (name === 'tab') state = applyAction(state, { type: 'cycleMode' }, listHeight);
      else if (str === '/') state = applyAction(state, { type: 'startSearch' }, listHeight);
      else if (str === 's') state = applyAction(state, { type: 'cycleSeverity' }, listHeight);
      else if (str === 'c') state = applyAction(state, { type: 'cycleChecker' }, listHeight);
      else if (str === 'x') state = applyAction(state, { type: 'toggleFixable' }, listHeight);
      else if (str === '?' || str === 'h') state = applyAction(state, { type: 'toggleHelp' }, listHeight);
      else if (str === 'r') {
        void rescan();
        return;
      } else if (str === 'o') {
        const rows = getRows();
        const row = rows[state.cursor];
        if (row?.kind === 'finding' && row.finding.absPath) {
          if (!fs.existsSync(row.finding.absPath)) {
            state = applyAction(state, { type: 'setStatus', message: `File not found: ${row.finding.absPath}` });
          } else {
            openInEditor(row.finding.absPath, row.finding.line, row.finding.column);
            state = applyAction(state, { type: 'setStatus', message: `Opened ${row.finding.location} in editor.` });
          }
        } else {
          state = applyAction(state, { type: 'setStatus', message: 'Select a finding with a file path to open.' });
        }
      } else if (str === 'f') {
        const rows = getRows();
        const row = rows[state.cursor];
        if (row?.kind === 'finding' && row.finding.fixable && !row.finding.fixed) {
          if (row.finding.fixSafety === 'unsafe') {
            state = applyAction(state, { type: 'requestUnsafeConfirm', id: row.finding.id });
          } else {
            void runFix(row.finding.id, row.finding.checkerShort);
            return;
          }
        } else {
          state = applyAction(state, { type: 'setStatus', message: 'Select a fixable finding to apply a fix.' });
        }
      }
      render();
    };

    stdout.write('\x1b[?1049h\x1b[?25l');
    readline.emitKeypressEvents(stdin);
    stdin.setRawMode(true);
    stdin.resume();
    stdout.on('resize', onResize);
    stdin.on('keypress', onKeypress);
    onSigInt = () => finish(130);
    onSigTerm = () => finish(143);
    process.once('SIGINT', onSigInt);
    process.once('SIGTERM', onSigTerm);
    render();
  });
}
