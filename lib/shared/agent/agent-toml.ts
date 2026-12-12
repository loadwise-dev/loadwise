// Text-level editing of one `[mcp_servers.<name>]` table in a Codex `config.toml`. The scan understands multi-line
// strings, so a bracket line inside one is never taken for a table header.

import { withoutTrailingLineFeeds } from './managed-blocks.js';

// JSON string escapes are valid in TOML basic strings.
function tomlValue(value: unknown): string {
  return Array.isArray(value) ? `[${value.map((item) => JSON.stringify(item)).join(', ')}]` : JSON.stringify(value);
}

function tomlBlock(entry: Record<string, unknown>, serverName: string): string {
  const lines = Object.entries(entry).map(([key, value]) => `${key} = ${tomlValue(value)}`);
  return [`[mcp_servers.${serverName}]`, ...lines].join('\n') + '\n';
}

interface TextRange {
  start: number;
  end: number;
}

// The delimiter of a multi-line string still open at the end of `line`, given the one open at its start.
function openMultilineString(line: string, openDelimiter: string | undefined): string | undefined {
  let delimiter = openDelimiter;
  let index = 0;
  while (index < line.length) {
    if (delimiter) {
      if (delimiter === '"""' && line[index] === '\\') index += 2;
      else if (line.startsWith(delimiter, index)) {
        delimiter = undefined;
        index += 3;
      } else index += 1;
      continue;
    }
    const character = line[index];
    if (character === '#') break;
    if (line.startsWith('"""', index) || line.startsWith("'''", index)) {
      delimiter = line.slice(index, index + 3);
      index += 3;
    } else if (character === '"' || character === "'") {
      index += 1;
      while (index < line.length && line[index] !== character)
        index += character === '"' && line[index] === '\\' ? 2 : 1;
      index += 1;
    } else index += 1;
  }
  return delimiter;
}

interface TomlLine {
  text: string;
  start: number;
  end: number;
  // False for a line that begins inside a multi-line string, which is never a table header or a key.
  startsOutsideString: boolean;
}

function tomlLines(text: string): TomlLine[] {
  const lines: TomlLine[] = [];
  let openDelimiter: string | undefined;
  for (let start = 0; start < text.length;) {
    const newline = text.indexOf('\n', start);
    const end = newline < 0 ? text.length : newline + 1;
    const lineText = text.slice(start, end);
    lines.push({ text: lineText, start, end, startsOutsideString: openDelimiter === undefined });
    openDelimiter = openMultilineString(lineText, openDelimiter);
    start = end;
  }
  return lines;
}

// The `[mcp_servers.loadwise]` table runs from its header to the next table header, ignoring bracket lines that are
// part of a multi-line string.
function ownTomlTable(lines: TomlLine[], serverName: string): TextRange | undefined {
  const header = new RegExp(`^\\[mcp_servers\\.${serverName}\\][ \\t]*\\r?\\n?$`);
  const headerIndex = lines.findIndex((line) => line.startsOutsideString && header.test(line.text));
  if (headerIndex < 0) return undefined;
  const next = lines.slice(headerIndex + 1).find((line) => line.startsOutsideString && /^[ \t]*\[/.test(line.text));
  return { start: lines[headerIndex].start, end: next ? next.start : lines[lines.length - 1].end };
}

const tableHeader = /^[ \t]*\[\[?/;
// `mcp_servers = { ... }` or `mcp_servers.other = ...` before the first table: a `[mcp_servers.*]` header would clash.
const topLevelServersKey = /^[ \t]*(?:mcp_servers|"mcp_servers"|'mcp_servers')[ \t]*[.=]/;
// A header whose first key, or the key under `mcp_servers`, is a quoted string with an escape such as `"load\u0077ise"`.
const escapedHeaderKey =
  /^[ \t]*\[\[?[ \t]*(?:"[^"\\\n]*\\[^"\n]*"[ \t]*\.|(?:mcp_servers|"mcp_servers"|'mcp_servers')[ \t]*\.[ \t]*"[^"\\\n]*\\)/;

// True when the file defines `mcp_servers` in a way a plain `[mcp_servers.<name>]` table cannot safely be added to or
// found in, so the caller leaves the file unchanged.
function hasUneditableServers(lines: TomlLine[]): boolean {
  let inTable = false;
  for (const line of lines) {
    if (!line.startsOutsideString) continue;
    if (tableHeader.test(line.text)) {
      inTable = true;
      if (escapedHeaderKey.test(line.text)) return true;
    } else if (!inTable && topLevelServersKey.test(line.text)) return true;
  }
  return false;
}

function withTomlTable(text: string, table: TextRange | undefined, block: string): string {
  if (!table) return withoutTrailingLineFeeds(text) + (text.trim() ? '\n\n' : '') + block;
  const rest = text.slice(table.end);
  // Removal also drops the blank line that separated the table from the one before it.
  const prefix = text.slice(0, table.start);
  const before = !block && prefix.endsWith('\n\n') ? withoutTrailingLineFeeds(prefix) + '\n' : prefix;
  return before + block + (block && rest ? '\n' : '') + rest;
}

export { hasUneditableServers, ownTomlTable, tomlBlock, tomlLines, withTomlTable };
