import { terminalSafe } from '../system/terminal-safe.js';
import type { TuiFinding, TuiRow, TuiState } from './state.js';

const RESET = '\x1b[0m';
const BOLD = '\x1b[1m';
const DIM = '\x1b[2m';
const RED = '\x1b[38;5;203m';
const GREEN = '\x1b[38;5;114m';
const YELLOW = '\x1b[38;5;221m';
const CYAN = '\x1b[38;5;81m';
const MUTED = '\x1b[38;5;245m';
const WHITE = '\x1b[97m';
const BG_HEADER = '\x1b[48;5;236m';
const BG_SUBBAR = '\x1b[48;5;234m';
const BG_SELECT = '\x1b[48;5;238m';
const BG_TAB_ACTIVE = '\x1b[48;5;31m\x1b[97m';
const BG_DIFF_DEL = '\x1b[48;5;52m';
const BG_DIFF_ADD = '\x1b[48;5;22m';
const BG_CONFIRM = '\x1b[48;5;136m\x1b[30m';
const CLEAR_EOL = '\x1b[K';

function sanitize(text: string): string {
  return terminalSafe(text).replaceAll(/[\r\n\t]+/g, ' ');
}

function fit(text: string, width: number): string {
  if (width <= 0) return '';
  if (text.length <= width) return text;
  if (width === 1) return '…';
  return `${text.slice(0, width - 1)}…`;
}

function wrapLine(text: string, width: number): string[] {
  if (width <= 0) return [''];
  if (!text) return [''];
  const lines: string[] = [];
  let rest = text;
  while (rest.length > width) {
    const slice = rest.slice(0, width + 1);
    const space = slice.lastIndexOf(' ');
    const cut = space > 0 ? space : width;
    lines.push(rest.slice(0, cut));
    rest = rest.slice(space > 0 ? cut + 1 : cut);
  }
  if (rest) lines.push(rest);
  return lines;
}

function padRight(text: string, width: number): string {
  if (text.length >= width) return text.slice(0, width);
  return text + ' '.repeat(width - text.length);
}

function severityColor(level: 'error' | 'warning' | 'note', color: boolean): string {
  if (!color) return '';
  if (level === 'error') return RED;
  if (level === 'warning') return YELLOW;
  return CYAN;
}

function severityPill(level: 'error' | 'warning' | 'note', color: boolean): string {
  const label = level === 'error' ? 'ERR' : level === 'warning' ? 'WRN' : 'NTE';
  if (!color) return label;
  return `${BOLD}${severityColor(level, true)}${label}${RESET}`;
}

function scrollbarChar(index: number, listHeight: number, totalRows: number, scrollTop: number): string {
  if (totalRows <= listHeight || listHeight <= 0) return '';
  const thumbSize = Math.max(1, Math.round((listHeight / totalRows) * listHeight));
  const maxScroll = Math.max(1, totalRows - listHeight);
  const thumbStart = Math.min(listHeight - thumbSize, Math.round((scrollTop / maxScroll) * (listHeight - thumbSize)));
  return index >= thumbStart && index < thumbStart + thumbSize ? '█' : '│';
}

function formatLine(plain: string, cols: number, styled?: string): string {
  if (styled !== undefined) return `${styled}${CLEAR_EOL}`;
  return `${fit(plain, cols)}${CLEAR_EOL}`;
}

export function layoutHeights(rows: number, detailOpen: boolean): { listHeight: number; detailHeight: number } {
  const safeRows = Math.max(6, rows);
  // Header (1) + sub-bar (1) + footer (1) = 3 chrome lines.
  const body = Math.max(3, safeRows - 3);
  if (!detailOpen) return { listHeight: body, detailHeight: 0 };
  const detailHeight = Math.max(4, Math.min(Math.floor(body * 0.45), 18));
  const listHeight = Math.max(2, body - detailHeight - 1);
  return { listHeight, detailHeight };
}

function renderDetailLines(finding: TuiFinding, cols: number, height: number, color: boolean): string[] {
  const title = ' Detail & Suggested Fix ';
  const fillCount = Math.max(0, cols - title.length - 4);
  const borderPlain = `╭─${title}${'─'.repeat(fillCount)}─╮`;
  const lines: string[] = [
    color
      ? `${MUTED}╭─${RESET}${BOLD}${CYAN}${title}${RESET}${MUTED}${'─'.repeat(fillCount)}─╮${RESET}${CLEAR_EOL}`
      : `${fit(borderPlain, cols)}${CLEAR_EOL}`,
  ];

  const header = `${finding.level.toUpperCase()}  ${finding.pillar}/${finding.ruleId}${finding.id ? ` #${finding.id}` : ''}  ${finding.location}`;
  lines.push(
    formatLine(
      header,
      cols,
      color ? ` ${BOLD}${severityColor(finding.level, true)}${fit(sanitize(header), cols - 1)}${RESET}` : undefined,
    ),
  );

  if (finding.fixed) {
    lines.push(formatLine(' ✓ FIXED', cols, color ? ` ${GREEN}${BOLD}✓ FIXED${RESET}` : undefined));
  } else if (finding.fixable) {
    const tag =
      finding.fixSafety === 'unsafe'
        ? ' [FIX: unsafe · press f then y to apply · o to open]'
        : ' [FIX: safe · press f to apply · o to open]';
    lines.push(formatLine(tag, cols, color ? `${CYAN}${fit(tag, cols)}${RESET}` : undefined));
  } else if (finding.suggestedRecipe) {
    const tag = ` [Recipe: npx loadwise fix --all --recipe ${finding.suggestedRecipe}${finding.absPath ? ' · press o to open in editor' : ''}]`;
    lines.push(formatLine(tag, cols, color ? `${CYAN}${fit(tag, cols)}${RESET}` : undefined));
  } else {
    const tag = finding.absPath
      ? ' [Manual fix — no automatic fix · press o to open in editor]'
      : ' [Manual fix — no automatic fix]';
    lines.push(formatLine(tag, cols, color ? `${MUTED}${fit(tag, cols)}${RESET}` : undefined));
  }

  const rawMsgLines = terminalSafe(finding.message).replaceAll('\r\n', '\n').split('\n');
  const msgWidth = Math.max(1, cols - 1);
  for (const rawLine of rawMsgLines) {
    for (const ml of wrapLine(rawLine, msgWidth)) {
      if (lines.length >= height + 1) break;
      lines.push(formatLine(` ${ml}`, cols));
    }
    if (lines.length >= height + 1) break;
  }

  if (finding.fixDiff && lines.length < height + 1) {
    lines.push(formatLine(' Suggested fix:', cols, color ? ` ${BOLD}${WHITE}Suggested fix:${RESET}` : undefined));
    for (const dl of terminalSafe(finding.fixDiff).replaceAll('\r\n', '\n').split('\n')) {
      if (lines.length >= height + 1) break;
      const padded = padRight(fit(` ${dl}`, cols), cols);
      if (!color) {
        lines.push(`${fit(` ${dl}`, cols)}${CLEAR_EOL}`);
      } else if (dl.startsWith('- ')) {
        lines.push(`${BG_DIFF_DEL}${RED}${padded}${RESET}${CLEAR_EOL}`);
      } else if (dl.startsWith('+ ')) {
        lines.push(`${BG_DIFF_ADD}${GREEN}${padded}${RESET}${CLEAR_EOL}`);
      } else {
        lines.push(`${MUTED}${fit(` ${dl}`, cols)}${RESET}${CLEAR_EOL}`);
      }
    }
  }
  while (lines.length < height + 1) lines.push(CLEAR_EOL);
  return lines;
}

export function renderFrame(
  state: TuiState,
  rows: readonly TuiRow[],
  cols: number,
  termRows: number,
  color = true,
): string {
  const safeCols = Math.max(20, cols);
  const safeTermRows = Math.max(6, termRows);
  const selectedRow = rows[state.cursor];
  const activeDetail = state.detailOpen && selectedRow?.kind === 'finding' ? selectedRow.finding : undefined;
  const { listHeight, detailHeight } = layoutHeights(safeTermRows, Boolean(activeDetail));
  const counts = state.counts;

  const out: string[] = [];

  // Line 1: Polished header bar with brand, project, severity pills, and view tabs
  const tabsPlain = (['rule', 'file', 'flat'] as const)
    .map((m) => (state.mode === m ? `[${m[0].toUpperCase()}${m.slice(1)}]` : ` ${m[0].toUpperCase()}${m.slice(1)} `))
    .join(' ');
  const countsPlain =
    `● ${counts.errors} err  ▲ ${counts.warnings} warn  ◆ ${counts.notes} note` +
    (counts.fixed > 0 ? `  ✓ ${counts.fixed} fixed` : '');
  const leftPlain = ` ◆ LOADWISE  ${sanitize(state.projectName)}  ${countsPlain}`;
  const headerPlain = padRight(fit(`${leftPlain}   ${tabsPlain}`, safeCols), safeCols);

  if (color) {
    const brand = `${BG_HEADER}${BOLD}${CYAN} ◆ LOADWISE ${RESET}${BG_HEADER}${WHITE}${BOLD}${sanitize(state.projectName)}${RESET}${BG_HEADER}  `;
    const pills =
      `${RED}● ${counts.errors} err${RESET}${BG_HEADER}  ` +
      `${YELLOW}▲ ${counts.warnings} warn${RESET}${BG_HEADER}  ` +
      `${CYAN}◆ ${counts.notes} note${RESET}${BG_HEADER}` +
      (counts.fixed > 0 ? `  ${GREEN}✓ ${counts.fixed} fixed${RESET}${BG_HEADER}` : '');
    const tabsStyled = (['rule', 'file', 'flat'] as const)
      .map((m) => {
        const label = ` ${m[0].toUpperCase()}${m.slice(1)} `;
        return state.mode === m
          ? `${BG_TAB_ACTIVE}${BOLD}${label}${RESET}${BG_HEADER}`
          : `${MUTED}${label}${RESET}${BG_HEADER}`;
      })
      .join(' ');
    const gap = safeCols - leftPlain.length - tabsPlain.length;
    if (gap >= 1) {
      out.push(`${brand}${pills}${' '.repeat(gap)}${tabsStyled}${RESET}${CLEAR_EOL}`);
    } else {
      out.push(`${BG_HEADER}${BOLD}${headerPlain}${RESET}${CLEAR_EOL}`);
    }
  } else {
    out.push(`${headerPlain}${CLEAR_EOL}`);
  }

  // Line 2: Sub-bar (live search / active filters / status / coverage + position)
  const posPlain = rows.length > 0 ? ` ${state.cursor + 1}/${rows.length} ` : ' 0/0 ';
  const filters: string[] = [];
  if (state.sevFilter !== 'all') filters.push(`sev:${state.sevFilter}`);
  if (state.checkerFilter !== 'all') filters.push(`chk:${state.checkerFilter}`);
  if (state.fixableOnly) filters.push('fixable');
  const filterChip = filters.length ? `  [${filters.join(' · ')}]` : '';
  let subLeft = '';
  let subColor = MUTED;
  if (state.searchActive) {
    subLeft = ` ⌕ /${sanitize(state.query)}▌  (Enter keep, Esc clear)`;
    subColor = CYAN;
  } else if (state.query) {
    subLeft = ` ⌕ "${sanitize(state.query)}"${filterChip}  (Esc clears)`;
    subColor = CYAN;
  } else if (state.statusMessage) {
    subLeft = ` ${sanitize(state.statusMessage)}${filterChip}`;
    subColor = WHITE;
  } else if (state.coverage.length) {
    const cov = ` Coverage: ${sanitize(state.coverage[0])}${state.coverage.length > 1 ? ` (+${state.coverage.length - 1} more)` : ''}`;
    subLeft = `${cov}${filterChip}`;
    subColor = MUTED;
  } else if (filterChip) {
    subLeft = ` Active:${filterChip}  (${state.ran}/${state.selected} checkers)`;
    subColor = CYAN;
  } else {
    subLeft = ` ${state.ran}/${state.selected} checkers ran · ${state.findings.length} total findings`;
    subColor = MUTED;
  }
  const availLeft = Math.max(1, safeCols - posPlain.length);
  const subLeftFit = padRight(fit(subLeft, availLeft), availLeft);
  if (color) {
    out.push(`${BG_SUBBAR}${subColor}${subLeftFit}${RESET}${BG_SUBBAR}${MUTED}${posPlain}${RESET}${CLEAR_EOL}`);
  } else {
    out.push(`${subLeftFit}${posPlain}${CLEAR_EOL}`);
  }

  // Middle: Virtualized list with right-edge scrollbar
  const hasScrollbar = rows.length > listHeight;
  const contentCols = hasScrollbar ? safeCols - 1 : safeCols;

  if (state.helpOpen) {
    const helpLines = [
      ' Keyboard shortcuts',
      ' ──────────────────────────────────────────────────────────────',
      '  ↑/↓, j/k        Move selection',
      '  PgUp/PgDn, g/G  Page or jump to top / bottom',
      '  Enter / Space   Expand group, or toggle detail & fix diff pane',
      '  Tab             Cycle view: Rule -> File -> Flat',
      '  /               Live search (file, rule, #id, message)',
      '  s               Cycle severity filter (all -> err -> warn -> note)',
      '  c               Cycle checker filter',
      '  x               Toggle fixable-only filter',
      '  f               Apply fix (prompts y for unsafe fixes)',
      '  o               Open selected finding in VS Code',
      '  r               Rescan project',
      '  ? / h           Toggle this help screen',
      '  q / Ctrl+C      Quit',
    ];
    for (let i = 0; i < listHeight; i++) {
      const line = helpLines[i] ?? '';
      out.push(
        i === 0 && color
          ? `${BOLD}${CYAN}${fit(line, safeCols)}${RESET}${CLEAR_EOL}`
          : i === 1 && color
            ? `${MUTED}${fit(line, safeCols)}${RESET}${CLEAR_EOL}`
            : `${fit(line, safeCols)}${CLEAR_EOL}`,
      );
    }
  } else if (rows.length === 0) {
    const msg =
      state.findings.length === 0 ? '  ✓ Zero findings — project is clean!' : '  No findings match the current filter.';
    out.push(formatLine(msg, safeCols, color ? `${GREEN}${BOLD}${fit(msg, safeCols)}${RESET}` : undefined));
    for (let i = 1; i < listHeight; i++) out.push(CLEAR_EOL);
  } else {
    const slice = rows.slice(state.scrollTop, state.scrollTop + listHeight);
    for (let i = 0; i < listHeight; i++) {
      const row = slice[i];
      const bar = hasScrollbar ? scrollbarChar(i, listHeight, rows.length, state.scrollTop) : '';
      const barStyled = bar ? (color ? `${MUTED}${bar}${RESET}` : bar) : '';
      if (!row) {
        out.push(`${' '.repeat(contentCols)}${barStyled}${CLEAR_EOL}`);
        continue;
      }
      const isSelected = state.scrollTop + i === state.cursor;
      let plain = '';
      let styled = '';
      if (row.kind === 'group') {
        const chevron = row.expanded ? '▾' : '▸';
        const pillPlain = row.level === 'error' ? 'ERR' : row.level === 'warning' ? 'WRN' : 'NTE';
        const fixTag = row.fixableCount > 0 ? ` [${row.fixableCount} fix]` : '';
        const countTag = `${row.count}`;
        const detail = row.detail ? `  ${sanitize(row.detail)}` : '';
        plain = ` ${isSelected ? '▌' : ' '} ${chevron} ${pillPlain}  ${sanitize(row.label)} (${countTag})${fixTag}${detail}`;
        if (color && !isSelected) {
          styled =
            `   ${chevron} ${severityPill(row.level, true)}  ${BOLD}${WHITE}${sanitize(row.label)}${RESET}` +
            ` ${MUTED}(${countTag})${RESET}${fixTag ? `${CYAN}${fixTag}${RESET}` : ''}${DIM}${detail}${RESET}`;
        }
      } else {
        const f = row.finding;
        const indent = row.indented ? '   ' : ' ';
        const pillPlain = f.level === 'error' ? 'ERR' : f.level === 'warning' ? 'WRN' : 'NTE';
        const idTag = f.id ? ` #${f.id}` : '';
        const fixTag = f.fixed ? ' ✓ FIXED' : f.fixable ? (f.fixSafety === 'unsafe' ? ' [fix*]' : ' [fix]') : '';
        plain = `${isSelected ? '▌' : ' '}${indent}${pillPlain}  ${sanitize(f.location)}${idTag}${fixTag}  ${sanitize(f.ruleId)}  ${sanitize(f.message)}`;
        if (color && !isSelected) {
          const statusCol = f.fixed ? GREEN : CYAN;
          styled =
            ` ${indent}${severityPill(f.level, true)}  ${sanitize(f.location)}${MUTED}${idTag}${RESET}` +
            `${fixTag ? `${statusCol}${fixTag}${RESET}` : ''}  ${MUTED}${sanitize(f.ruleId)}${RESET}  ${sanitize(f.message)}`;
        }
      }
      if (isSelected && color) {
        const selBody = fit(plain.slice(1), Math.max(0, contentCols - 1));
        out.push(
          `${BG_SELECT}${CYAN}${BOLD}▌${RESET}${BG_SELECT}${WHITE}${padRight(selBody, Math.max(0, contentCols - 1))}${RESET}${barStyled}${CLEAR_EOL}`,
        );
      } else if (styled) {
        const body = plain.length <= contentCols ? styled : fit(plain, contentCols);
        const padNeeded = plain.length < contentCols ? ' '.repeat(contentCols - plain.length) : '';
        out.push(`${body}${padNeeded}${barStyled}${CLEAR_EOL}`);
      } else {
        out.push(`${padRight(fit(plain, contentCols), contentCols)}${barStyled}${CLEAR_EOL}`);
      }
    }
  }

  // Optional detail split pane
  if (activeDetail && detailHeight > 0) {
    out.push(...renderDetailLines(activeDetail, safeCols, detailHeight, color));
  }

  // Footer bar
  if (state.confirmUnsafeId) {
    const confirmPlain = padRight(
      fit(` ⚠ Unsafe fix #${state.confirmUnsafeId} — press y to apply, any other key to cancel`, safeCols),
      safeCols,
    );
    out.push(color ? `${BG_CONFIRM}${BOLD}${confirmPlain}${RESET}${CLEAR_EOL}` : `${confirmPlain}${CLEAR_EOL}`);
  } else {
    const footerPlain = padRight(
      fit(
        ' ↑↓ move · Enter expand/diff · Tab view · / search · s sev · c checker · x fixable · f fix · o open · r rescan · ? help · q quit',
        safeCols,
      ),
      safeCols,
    );
    if (color) {
      const styledFooter =
        ` ${CYAN}${BOLD}↑↓${RESET}${BG_HEADER}${MUTED} move · ` +
        `${CYAN}${BOLD}Enter${RESET}${BG_HEADER}${MUTED} diff · ` +
        `${CYAN}${BOLD}Tab${RESET}${BG_HEADER}${MUTED} view · ` +
        `${CYAN}${BOLD}/${RESET}${BG_HEADER}${MUTED} search · ` +
        `${CYAN}${BOLD}s${RESET}${BG_HEADER}${MUTED} sev · ` +
        `${CYAN}${BOLD}c${RESET}${BG_HEADER}${MUTED} chk · ` +
        `${CYAN}${BOLD}x${RESET}${BG_HEADER}${MUTED} fixable · ` +
        `${CYAN}${BOLD}f${RESET}${BG_HEADER}${MUTED} fix · ` +
        `${CYAN}${BOLD}o${RESET}${BG_HEADER}${MUTED} open · ` +
        `${CYAN}${BOLD}r${RESET}${BG_HEADER}${MUTED} rescan · ` +
        `${CYAN}${BOLD}?${RESET}${BG_HEADER}${MUTED} help · ` +
        `${CYAN}${BOLD}q${RESET}${BG_HEADER}${MUTED} quit`;
      const compactLen =
        ' ↑↓ move · Enter diff · Tab view · / search · s sev · c chk · x fixable · f fix · o open · r rescan · ? help · q quit'
          .length;
      if (compactLen <= safeCols) {
        out.push(`${BG_HEADER}${styledFooter}${' '.repeat(safeCols - compactLen)}${RESET}${CLEAR_EOL}`);
      } else {
        out.push(`${BG_HEADER}${MUTED}${footerPlain}${RESET}${CLEAR_EOL}`);
      }
    } else {
      out.push(`${footerPlain}${CLEAR_EOL}`);
    }
  }

  // DEC Mode 2026 synchronized output prevents tearing/flicker on supporting terminals.
  return `\x1b[?2026h\x1b[H${out.join('\n')}\x1b[?2026l`;
}
