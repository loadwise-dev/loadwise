import { recipePreview } from '../recipe-preview.js';
import { clampCursor, type TuiFinding, type TuiGroupRow, type TuiRow, type TuiState } from './state.js';
import { cellWidth, fit, fitTail, padRight, sanitize, wrapLine } from './text.js';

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
  const body = Math.max(1, rows - 3); // Header, status and footer.
  // Keep one selected row, a separator and two detail headers above any scrolled text.
  if (!detailOpen || body < 5) return { listHeight: body, detailHeight: 0 };
  const detailHeight = Math.min(body - 2, Math.max(4, Math.min(Math.floor(body * 0.45), 18)));
  return { listHeight: body - detailHeight - 1, detailHeight };
}

function detailHeader(finding: TuiFinding, cols: number, color: boolean): string[] {
  const headerLines: string[] = [];
  const header = sanitize(
    `${finding.level.toUpperCase()}  ${finding.pillar}/${finding.ruleId}${finding.id ? ` #${finding.id}` : ''}  ${finding.location}`,
  );
  headerLines.push(
    formatLine(
      header,
      cols,
      color ? ` ${BOLD}${severityColor(finding.level, true)}${fit(header, cols - 1)}${RESET}` : undefined,
    ),
  );

  if (finding.fixed) {
    headerLines.push(formatLine(' ✓ FIXED', cols, color ? ` ${GREEN}${BOLD}✓ FIXED${RESET}` : undefined));
  } else if (finding.fixable) {
    const tag = finding.fixSafety === 'unsafe' ? ' Unsafe fix · review before applying' : ' Safe fix';
    headerLines.push(formatLine(tag, cols, color ? `${CYAN}${fit(tag, cols)}${RESET}` : undefined));
  } else if (finding.suggestedRecipe) {
    const tag = ` [Recipe: ${recipePreview(finding.suggestedRecipe)}]`;
    headerLines.push(formatLine(tag, cols, color ? `${CYAN}${fit(tag, cols)}${RESET}` : undefined));
  } else {
    const tag = ' Manual fix · no automatic fix';
    headerLines.push(formatLine(tag, cols, color ? `${MUTED}${fit(tag, cols)}${RESET}` : undefined));
  }

  return headerLines;
}

interface DetailLine {
  text: string;
  shade?: string;
  highlight?: boolean;
}

function codeLineStyle(text: string, diff: boolean) {
  if (diff && text.startsWith('- ')) return { shade: BG_DIFF_DEL + RED, highlight: true };
  if (diff && text.startsWith('+ ')) return { shade: BG_DIFF_ADD + GREEN, highlight: true };
  if (!diff && text.startsWith('▶')) return { shade: BG_SELECT + YELLOW, highlight: true };
  return { shade: MUTED };
}

function detailBody(finding: TuiFinding, cols: number, snippet?: readonly string[]): DetailLine[] {
  const body: DetailLine[] = [];
  for (const message of finding.message.split(/\r?\n/)) {
    for (const text of wrapLine(sanitize(message.replaceAll('\t', '  ')), cols - 1)) {
      body.push({ text });
    }
  }
  const diff = Boolean(finding.fixDiff);
  const code = diff ? finding.fixDiff.split(/\r?\n/) : snippet;
  if (!code?.length) return body;
  body.push({ text: diff ? 'Suggested fix:' : 'Source context:', shade: BOLD + WHITE });
  for (const line of code) {
    const safe = sanitize(line.replaceAll('\t', '  '));
    const style = codeLineStyle(safe, diff);
    // A change at the end of a long line still needs to be visible before applying a fix.
    for (const text of wrapLine(safe, cols - 1, false)) body.push({ text, ...style });
  }
  return body;
}

function renderDetailLine(line: DetailLine, cols: number, color: boolean): string {
  const text = ' ' + line.text;
  if (!color || !line.shade) return text + CLEAR_EOL;
  return line.shade + (line.highlight ? padRight(text, cols) : text) + RESET + CLEAR_EOL;
}

interface FrameOptions {
  cols: number;
  termRows: number;
  color?: boolean;
  sourceSnippet?: (finding: TuiFinding) => readonly string[] | undefined;
}

function renderDetailLines(
  state: TuiState,
  finding: TuiFinding,
  height: number,
  { cols, color = true, sourceSnippet }: FrameOptions,
): string[] {
  const headerLines = detailHeader(finding, cols, color);
  const snippet = finding.fixDiff ? undefined : sourceSnippet?.(finding);
  const bodyLines = detailBody(finding, cols, snippet);
  const bodyBudget = Math.max(1, height - headerLines.length);
  const maxScroll = Math.max(0, bodyLines.length - bodyBudget);
  const clampedScroll = Math.min(Math.max(0, state.detailScroll), maxScroll);
  state.detailScroll = clampedScroll;
  const visibleBody = bodyLines.slice(clampedScroll, clampedScroll + bodyBudget);

  const position = `${clampedScroll + 1}-${clampedScroll + visibleBody.length}/${bodyLines.length}`;
  const overflowHint = maxScroll ? ` (lines ${position} · [/] scroll)` : '';
  const heading = ` Detail & Suggested Fix${overflowHint} `;
  const title = fit(maxScroll && heading.length > cols - 4 ? ` [/] ${position} ` : heading, cols - 4);
  const fillCount = Math.max(0, cols - title.length - 4);
  const borderPlain = `╭─${title}${'─'.repeat(fillCount)}─╮`;
  const lines: string[] = [
    color
      ? `${MUTED}╭─${RESET}${BOLD}${CYAN}${title}${RESET}${MUTED}${'─'.repeat(fillCount)}─╮${RESET}${CLEAR_EOL}`
      : `${fit(borderPlain, cols)}${CLEAR_EOL}`,
    ...headerLines,
    ...visibleBody.map((line) => renderDetailLine(line, cols, color)),
  ];
  while (lines.length < height + 1) lines.push(CLEAR_EOL);
  return lines.slice(0, height + 1);
}

function headerLine(state: TuiState, safeCols: number, color: boolean): string {
  const counts = state.counts;
  const tabsPlain = (['rule', 'file', 'flat'] as const)
    .map((m) => (state.mode === m ? `[${m[0].toUpperCase()}${m.slice(1)}]` : ` ${m[0].toUpperCase()}${m.slice(1)} `))
    .join(' ');
  const countsPlain =
    `● ${counts.errors} err  ▲ ${counts.warnings} warn  ◆ ${counts.notes} note` +
    (counts.fixed > 0 ? `  ✓ ${counts.fixed} fixed` : '');
  const leftPlain = ` ◆ LOADWISE ${sanitize(state.projectName)}  ${countsPlain}`;
  const gap = safeCols - cellWidth(leftPlain) - tabsPlain.length;
  if (gap < 1) {
    const compactCounts = `${counts.errors}E ${counts.warnings}W ${counts.notes}N`;
    const mode = ` [${state.mode}] `;
    const brand = safeCols >= 30 ? ' LOADWISE ' : ' ';
    const compact = padRight(brand + compactCounts, safeCols - mode.length) + mode;
    return color ? BG_HEADER + BOLD + compact + RESET + CLEAR_EOL : compact + CLEAR_EOL;
  }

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
    return `${brand}${pills}${' '.repeat(gap)}${tabsStyled}${RESET}${CLEAR_EOL}`;
  }
  return leftPlain + ' '.repeat(gap) + tabsPlain + CLEAR_EOL;
}

function filterSummary(state: TuiState): string {
  const filters: string[] = [];
  if (state.sevFilter !== 'all') filters.push(`sev:${state.sevFilter}`);
  if (state.checkerFilter !== 'all') filters.push(`chk:${state.checkerFilter}`);
  if (state.fixableOnly) filters.push('fixable');
  if (state.query && state.statusMessage) filters.push(`"${sanitize(state.query)}"`);
  return filters.length ? `  [${filters.join(' · ')}]` : '';
}

function statusLine(state: TuiState, rows: readonly TuiRow[], safeCols: number, color: boolean): string {
  const counts = state.counts;
  const posPlain = fit(rows.length > 0 ? ` ${state.cursor + 1}/${rows.length} ` : ' 0/0 ', safeCols - 1);
  const filterChip = filterSummary(state);
  let subLeft = '';
  let subColor = MUTED;
  if (state.searchActive) {
    const queryWidth = Math.max(1, safeCols - posPlain.length - 3);
    subLeft = ` /${fitTail(sanitize(state.query), queryWidth)}▌`;
    subColor = CYAN;
  } else if (state.statusMessage) {
    subLeft = ` ${sanitize(state.statusMessage)}${filterChip}`;
    subColor = WHITE;
  } else if (state.query) {
    subLeft = ` ⌕ "${sanitize(state.query)}"${filterChip}  (Esc clears)`;
    subColor = CYAN;
  } else if (state.coverage.length) {
    const cov = ` Coverage: ${sanitize(state.coverage[0])}${state.coverage.length > 1 ? ` (+${state.coverage.length - 1} more)` : ''}`;
    subLeft = `${cov}${filterChip}`;
    subColor = YELLOW;
  } else if (filterChip) {
    subLeft = ` Active:${filterChip}  (${state.ran}/${state.selected} checkers)`;
    subColor = CYAN;
  } else {
    const manualCount = Math.max(0, state.findings.length - counts.fixed - counts.fixable - counts.recipe);
    const parts = [`${counts.fixable} fixable`];
    if (counts.recipe > 0) parts.push(`${counts.recipe} recipe`);
    parts.push(`${manualCount} manual`);
    subLeft = ` ${state.ran}/${state.selected} checkers · ${state.findings.length} findings (${parts.join(' · ')})`;
    subColor = MUTED;
  }
  const availLeft = Math.max(1, safeCols - posPlain.length);
  const subLeftFit = padRight(subLeft, availLeft);
  if (color) {
    return `${BG_SUBBAR}${subColor}${subLeftFit}${RESET}${BG_SUBBAR}${MUTED}${posPlain}${RESET}${CLEAR_EOL}`;
  }
  return `${subLeftFit}${posPlain}${CLEAR_EOL}`;
}

const helpLines = [
  '↑↓  j/k     Move selection',
  '←→          Parent or fold / expand or enter',
  'Enter Space Detail or group',
  'n/N         Next / previous finding',
  'Home End    First / last row (g/G)',
  'PgUp PgDn   Move one page',
  'a           Fold / expand all groups',
  'Tab ⇧Tab    Next / previous view',
  '1/2/3       Rule / file / flat',
  '/           Search file, rule, #id or message',
  's/c/x       Severity / checker / fixable',
  '0           Reset all filters',
  '[/]         Scroll detail (Ctrl+U/D)',
  'f/F         Fix one / safe in group or view',
  'o/y         Open in editor / copy Markdown',
  'r           Rescan project',
  '? h         Toggle help · q quit · Ctrl+C abort',
];

function renderHelp(state: TuiState, cols: number, height: number, color: boolean): string[] {
  const lines = cols >= 48 ? helpLines : helpLines.flatMap((line) => wrapLine(line, cols));
  const offset = Math.max(0, Math.min(state.helpOffset ?? 0, lines.length - height));
  state.helpOffset = offset;
  const status = padRight(` Shortcuts ${offset + 1}–${Math.min(offset + height, lines.length)}/${lines.length}`, cols);
  const out = [color ? BG_SUBBAR + CYAN + status + RESET + CLEAR_EOL : status + CLEAR_EOL];
  for (let i = 0; i < height; i++) {
    const line = lines[offset + i] ?? '';
    const separator = line.indexOf('  ');
    const styled =
      color && separator > 0 ? CYAN + BOLD + line.slice(0, separator) + RESET + line.slice(separator) : undefined;
    out.push(formatLine(line, cols, styled));
  }
  return out;
}

function renderEmpty(state: TuiState, cols: number, height: number, color: boolean): string[] {
  const filtered = state.findings.length > 0;
  const incomplete = !state.ran || state.coverage.length > 0 || state.ran !== state.selected;
  const message = filtered
    ? '  No findings match the current filter.'
    : incomplete
      ? '  No findings reported. Check coverage.'
      : '  ✓ Zero findings — project is clean!';
  const shade = filtered ? MUTED : incomplete ? YELLOW : GREEN;
  const first = formatLine(message, cols, color ? `${shade}${BOLD}${fit(message, cols)}${RESET}` : undefined);
  return [first, ...Array<string>(height - 1).fill(CLEAR_EOL)];
}

function groupText(row: TuiGroupRow, marker: string, style: boolean, cols: number, fileView: boolean) {
  const chevron = row.expanded ? '▾' : '▸';
  const name = sanitize(row.label);
  const fixTag = row.fixableCount > 0 ? ` [${row.fixableCount} fix]` : '';
  const detail = !row.expanded && row.detail ? `  ${sanitize(row.detail)}` : '';
  const prefix = `${marker}  ${chevron} `;
  const budget = Math.max(5, cols - cellWidth(prefix) - 8 - String(row.count).length - fixTag.length);
  const label = fileView ? fitTail(name, budget) : fit(name, budget);
  const plain = `${prefix}${severityPill(row.level, false)}  ${label} (${row.count})${fixTag}${detail}`;
  if (!style) return { plain, styled: '' };
  const styled =
    `${prefix}${severityPill(row.level, true)}  ${BOLD}${WHITE}${label}${RESET}` +
    ` ${MUTED}(${row.count})${RESET}${fixTag ? `${CYAN}${fixTag}${RESET}` : ''}${DIM}${detail}${RESET}`;
  return { plain, styled };
}

function findingTag(finding: TuiFinding): string {
  if (finding.fixed) return ' ✓ FIXED';
  if (finding.fixable) return finding.fixSafety === 'unsafe' ? ' [fix*]' : ' [fix]';
  return finding.suggestedRecipe ? ' [recipe]' : '';
}

function rowText(row: TuiRow, isSelected: boolean, color: boolean, cols: number, fileView: boolean) {
  const marker = isSelected ? '▌' : ' ';
  const style = color && !isSelected;
  if (row.kind === 'group') return groupText(row, marker, style, cols, fileView);

  const { finding } = row;
  const prefix = marker + (row.indented ? '   ' : ' ');
  const fixTag = findingTag(finding);
  // Leave a cell for the trailing ellipsis so clipping never eats the line number.
  const budget = Math.max(6, cols - prefix.length - 6 - fixTag.length);
  const id = isSelected && finding.id ? ` #${sanitize(finding.id)}` : '';
  const rule = row.indented && !fileView ? '' : sanitize(finding.ruleId) + '  ';
  // In flat and file views the path alone cannot distinguish different findings at the same site.
  const ruleSpace = Math.min(Math.max(0, budget - 18), cellWidth(rule));
  const idTag = budget - ruleSpace >= 18 + cellWidth(id) ? id : '';
  const location = fitTail(sanitize(finding.location), budget - ruleSpace - cellWidth(idTag));
  const message = sanitize(finding.message);
  const plain = `${prefix}${severityPill(finding.level, false)}  ${location}${idTag}${fixTag}  ${rule}${message}`;
  if (!style) return { plain, styled: '' };
  const shade = finding.fixed ? GREEN : CYAN;
  const styled =
    `${prefix}${severityPill(finding.level, true)}  ${location}${MUTED}${idTag}${RESET}` +
    `${fixTag ? `${shade}${fixTag}${RESET}` : ''}  ${MUTED}${rule}${RESET}${message}`;
  return { plain, styled };
}

function renderList(
  state: TuiState,
  rows: readonly TuiRow[],
  listHeight: number,
  cols: number,
  color: boolean,
): string[] {
  if (rows.length === 0) return renderEmpty(state, cols, listHeight, color);
  const out: string[] = [];
  const contentCols = rows.length > listHeight ? cols - 1 : cols;
  for (let i = 0; i < listHeight; i++) {
    const row = rows[state.scrollTop + i];
    const bar = scrollbarChar(i, listHeight, rows.length, state.scrollTop);
    const barStyled = bar && color ? `${MUTED}${bar}${RESET}` : bar;
    if (!row) {
      out.push(`${' '.repeat(contentCols)}${barStyled}${CLEAR_EOL}`);
      continue;
    }
    const isSelected = state.scrollTop + i === state.cursor;
    const { plain, styled } = rowText(row, isSelected, color, contentCols, state.mode === 'file');
    if (isSelected && color) {
      const selectedBody = padRight(plain.slice(1), contentCols - 1);
      out.push(
        `${BG_SELECT}${CYAN}${BOLD}▌${RESET}${BG_SELECT}${WHITE}${selectedBody}${RESET}${barStyled}${CLEAR_EOL}`,
      );
    } else if (styled) {
      const width = cellWidth(plain);
      const body = width <= contentCols ? styled + ' '.repeat(contentCols - width) : padRight(plain, contentCols);
      out.push(`${body}${barStyled}${CLEAR_EOL}`);
    } else {
      out.push(`${padRight(plain, contentCols)}${barStyled}${CLEAR_EOL}`);
    }
  }
  return out;
}

function shortcutHints(state: TuiState, row: TuiRow | undefined): string[] {
  if (!row) return state.findings.length ? ['0 reset filters', '/ search'] : ['r rescan'];
  if (row.kind === 'group')
    return [row.expanded ? 'Enter fold' : 'Enter expand', 'n next finding', '/ search', 'Tab view'];
  const { finding } = row;
  const hints = [state.detailOpen ? 'Esc back' : 'Enter details'];
  if (finding.fixable && !finding.fixed) hints.push(finding.fixSafety === 'unsafe' ? 'f review' : 'f fix');
  if (state.detailOpen) {
    if (finding.absPath) hints.push('o open');
    hints.push('y copy');
  } else hints.push('/ search', 'Tab view');
  return hints;
}

function footerLine(state: TuiState, row: TuiRow | undefined, cols: number, color: boolean): string {
  if (state.confirmUnsafeId) {
    const explanation = ` ⚠ Unsafe fix #${sanitize(state.confirmUnsafeId)} — press y to apply, any other key to cancel`;
    const confirm = padRight(cellWidth(explanation) <= cols ? explanation : ' y apply · Esc back', cols);
    return color ? `${BG_CONFIRM}${BOLD}${confirm}${RESET}${CLEAR_EOL}` : `${confirm}${CLEAR_EOL}`;
  }
  if (state.helpOpen || state.searchActive) {
    const hint = state.helpOpen ? '↑↓ scroll · Esc back' : 'Enter keep Esc clear · Ctrl+W word · Ctrl+U clear';
    const text = padRight(hint, cols);
    return color ? BG_HEADER + CYAN + text + RESET + CLEAR_EOL : text + CLEAR_EOL;
  }
  const hints = shortcutHints(state, row);
  const always = ['? help', 'q quit'];
  const gap = '   ';
  while (hints.length && [...hints, ...always].join(gap).length + 1 > cols) hints.pop();
  const visible = [...hints, ...always];
  const plain = ' ' + visible.join(gap);
  const padding = ' '.repeat(cols - plain.length);
  if (!color) return plain + padding + CLEAR_EOL;
  const highlighted = visible.map((hint) => {
    const split = hint.indexOf(' ');
    return CYAN + BOLD + hint.slice(0, split) + RESET + BG_HEADER + MUTED + hint.slice(split);
  });
  return BG_HEADER + ' ' + highlighted.join(gap) + padding + RESET + CLEAR_EOL;
}

function synchronizedOutput(out: string[]): string {
  // DEC Mode 2026 synchronized output prevents tearing/flicker on supporting terminals.
  return `\x1b[?2026h\x1b[H${out.join('\n')}\x1b[?2026l`;
}

export function canRenderFrame(cols: number, termRows: number): boolean {
  return cols >= 20 && termRows >= 4;
}

/** Keep the live cursor and detail offset in sync with the viewport the user actually sees. */
export function renderFrame(state: TuiState, rows: readonly TuiRow[], options: FrameOptions): string {
  const { cols, termRows, color = true } = options;
  if (!canRenderFrame(cols, termRows)) {
    const message = state.confirmUnsafeId ? 'Esc to cancel fix' : 'Resize or q to quit';
    return synchronizedOutput([formatLine(message, cols), ...Array<string>(Math.max(0, termRows - 1)).fill(CLEAR_EOL)]);
  }
  // A filter or a successful fix can remove the last selected finding.
  const selected = rows[Math.min(state.cursor, rows.length - 1)];
  const detail = !state.helpOpen && state.detailOpen && selected?.kind === 'finding' ? selected.finding : undefined;
  const { listHeight, detailHeight } = layoutHeights(termRows, Boolean(detail));
  clampCursor(state, rows.length, listHeight);
  const out = [headerLine(state, cols, color)];
  if (state.helpOpen) out.push(...renderHelp(state, cols, listHeight, color));
  else out.push(statusLine(state, rows, cols, color), ...renderList(state, rows, listHeight, cols, color));
  if (detail && detailHeight > 0) out.push(...renderDetailLines(state, detail, detailHeight, options));
  out.push(footerLine(state, selected, cols, color));
  return synchronizedOutput(out);
}
