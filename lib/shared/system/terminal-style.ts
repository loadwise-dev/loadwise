// TTY-aware ANSI styling for Loadwise terminal output.
// Always runs AFTER `terminalSafe()` so untrusted source code cannot inject escape sequences.
// When stdout is not a TTY, NO_COLOR is set, or an AI agent session is active, output stays plain text.
import { isAgentSession } from '../agent/agent-session.js';

const ansi = {
  reset: '\x1b[0m',
  bold: '\x1b[1m',
  dim: '\x1b[2m',
  red: '\x1b[31m',
  green: '\x1b[32m',
  yellow: '\x1b[33m',
  cyan: '\x1b[36m',
  magenta: '\x1b[35m',
  boldRed: '\x1b[1;31m',
  boldGreen: '\x1b[1;32m',
  boldYellow: '\x1b[1;33m',
  boldCyan: '\x1b[1;36m',
  boldWhite: '\x1b[1;37m',
  dimCyan: '\x1b[2;36m',
} as const;

/** True when interactive ANSI color should be emitted for `stream`. */
export function supportsColor(stream: { isTTY?: boolean } = process.stdout): boolean {
  if (process.env.NO_COLOR !== undefined && process.env.NO_COLOR !== '') return false;
  if (process.env.TERM === 'dumb') return false;
  const forced = process.env.FORCE_COLOR;
  if (forced !== undefined) return forced !== '0' && forced.toLowerCase() !== 'false';
  if (isAgentSession()) return false;
  return Boolean(stream.isTTY);
}

function styleSeverity(severity: string): string {
  if (severity === 'critical') return `${ansi.boldRed}critical${ansi.reset}`;
  if (severity === 'high') return `${ansi.red}${ansi.bold}high${ansi.reset}`;
  if (severity === 'medium') return `${ansi.boldYellow}medium${ansi.reset}`;
  return `${ansi.dimCyan}${severity}${ansi.reset}`;
}

function styleFindingHeader(line: string): string | undefined {
  // Single finding: `path:line:col [rule #id] severity: message`
  const single = /^(\S.*:\d+(?::\d+)?) (\[[^\]]+\]) (critical|high|medium|low)(?:: (.*))?$/.exec(line);
  if (single) {
    const [, loc, rule, severity, message] = single;
    const explanation = message === undefined ? '' : `${ansi.dim}:${ansi.reset} ${message}`;
    return `${ansi.cyan}${loc}${ansi.reset} ${ansi.boldWhite}${rule}${ansi.reset} ${styleSeverity(severity)}${explanation}`;
  }
  // Grouped finding header: `[rule] severity: message (N findings)`
  const grouped = /^(\[[^\]]+\]) (critical|high|medium|low)(?: (\(\d+ findings\)))?(?:: (.*))?$/.exec(line);
  if (grouped) {
    const [, rule, severity, count, message] = grouped;
    const explanation = message === undefined ? '' : `${ansi.dim}:${ansi.reset} ${message}`;
    const total = count ? ` ${ansi.dim}${count}${ansi.reset}` : '';
    return `${ansi.boldWhite}${rule}${ansi.reset} ${styleSeverity(severity)}${total}${explanation}`;
  }
  return undefined;
}

/** Applies TTY color to a single already-sanitized output line. */
function styleTerminalLine(line: string, enabled = supportsColor()): string {
  if (!enabled || !line) return line;

  const header = styleFindingHeader(line);
  if (header) return header;

  // Grouped finding location line: `  path:line:col #id`
  const groupedLoc = /^( {2})(\S.*:\d+:\d+)( #[a-f0-9-]+)?$/.exec(line);
  if (groupedLoc) {
    const [, indent, loc, id = ''] = groupedLoc;
    return `${indent}${ansi.cyan}${loc}${ansi.reset}${ansi.magenta}${id}${ansi.reset}`;
  }

  // Diff lines in Fix blocks
  if (/^\s+\+ /.test(line)) return `${ansi.green}${line}${ansi.reset}`;
  if (/^\s+- /.test(line)) return `${ansi.red}${line}${ansi.reset}`;

  // Actionable fix commands
  const reviewCmd = /^(\s*)(After individual review:|Fix all:) (.+)$/.exec(line);
  if (reviewCmd) {
    const [, indent, prefix, cmd] = reviewCmd;
    return `${indent}${ansi.dim}${prefix}${ansi.reset} ${ansi.boldCyan}${cmd}${ansi.reset}`;
  }

  // Labels (`  Fix (...)`, `  Example (...)`, `  Hot path: ...`, `  Note: ...`)
  const labelLine = /^(\s*)(Fix \([^)]+\):|Example \([^)]+\):|Hot path:|Note:|Impact:|Why:)(.*)$/.exec(line);
  if (labelLine) {
    const [, indent, label, rest] = labelLine;
    return `${indent}${ansi.dimCyan}${label}${ansi.reset}${rest}`;
  }

  // Checker summary lines
  if (/^(?:[A-Za-z]+: )?\d+ (?:(?:source|graph) )?file(?:s|\(s\))?\b.*\b0 finding(?:s|\(s\))/.test(line)) {
    return `${ansi.boldGreen}✓ ${line}${ansi.reset}`;
  }
  if (/^(?:[A-Za-z]+: )?\d+ (?:(?:source|graph) )?file(?:s|\(s\))?\b.*\b[1-9]\d* finding(?:s|\(s\))?/.test(line)) {
    return `${ansi.boldYellow}${line}${ansi.reset}`;
  }

  return line;
}

/** Colors a sanitized unified diff. Paths and source keep their markers in plain-text output. */
function stylePatchLine(line: string, enabled = supportsColor()): string {
  if (!enabled) return line;
  let color: string = ansi.dim;
  if (line.startsWith('--- ') || line.startsWith('+++ ')) color = ansi.boldWhite;
  else if (line.startsWith('@@ ')) color = ansi.cyan;
  else if (line.startsWith('+')) color = ansi.green;
  else if (line.startsWith('-')) color = ansi.red;
  return color + line + ansi.reset;
}

export { stylePatchLine, styleTerminalLine };
