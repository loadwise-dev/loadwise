// Text-level editing of one `[mcp_servers.<name>]` table in a Codex `config.toml`. The scan understands multi-line
// strings, so a bracket line inside one is never taken for a table header.

import { withoutTrailingLineFeeds } from './managed-blocks.js';

// JSON string escapes are valid in TOML basic strings.
function tomlValue(value: unknown): string {
  return Array.isArray(value) ? `[${value.map((item) => JSON.stringify(item)).join(', ')}]` : JSON.stringify(value);
}

function tomlBlock(entry: Record<string, unknown>, serverName: string, header = `[mcp_servers.${serverName}]`): string {
  const lines = Object.entries(entry).map(([key, value]) => `${key} = ${tomlValue(value)}`);
  return [header, ...lines].join('\n') + '\n';
}

interface TextRange {
  start: number;
  end: number;
  header: string;
}

interface TomlState {
  delimiter?: string;
  arrayDepth: number;
}

// A closing run may include one or two quotes belonging to the string.
function afterClosingQuotes(line: string, start: number): number {
  let index = start + 3;
  while (line[index] === line[start]) index++;
  return index;
}

function scanTomlLine(line: string, state: TomlState): void {
  let index = 0;
  while (index < line.length) {
    if (state.delimiter) {
      if (state.delimiter === '"""' && line[index] === '\\') index += 2;
      else if (line.startsWith(state.delimiter, index)) {
        index = afterClosingQuotes(line, index);
        state.delimiter = undefined;
      } else index += 1;
      continue;
    }
    const character = line[index];
    if (character === '#') break;
    if (line.startsWith('"""', index) || line.startsWith("'''", index)) {
      state.delimiter = line.slice(index, index + 3);
      index += 3;
    } else if (character === '"' || character === "'") {
      index += 1;
      while (index < line.length && line[index] !== character)
        index += character === '"' && line[index] === '\\' ? 2 : 1;
      index += 1;
    } else {
      if (character === '[') state.arrayDepth++;
      if (character === ']' && state.arrayDepth > 0) state.arrayDepth--;
      index += 1;
    }
  }
}

interface TomlLine {
  text: string;
  start: number;
  end: number;
  startsStatement: boolean;
}

function tomlLines(text: string): TomlLine[] {
  const lines: TomlLine[] = [];
  const state: TomlState = { arrayDepth: 0 };
  for (let start = 0; start < text.length;) {
    const newline = text.indexOf('\n', start);
    const end = newline < 0 ? text.length : newline + 1;
    const lineText = text.slice(start, end);
    const startsStatement = !state.delimiter && state.arrayDepth === 0;
    lines.push({ text: lineText, start, end, startsStatement });
    scanTomlLine(lineText, state);
    start = end;
  }
  return lines;
}

function escapeRegExp(value: string): string {
  return value.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

// The `[mcp_servers.loadwise]` table runs from its header to the next table header, ignoring bracket lines that are
// part of a multi-line string or array.
function ownTomlTable(lines: TomlLine[], serverName: string): TextRange | undefined {
  const header = new RegExp(`^[ \\t]*\\[mcp_servers\\.${escapeRegExp(serverName)}\\][ \\t]*(?:#[^\\r\\n]*)?\\r?\\n?$`);
  const headerIndex = lines.findIndex((line) => line.startsStatement && header.test(line.text));
  if (headerIndex < 0) return undefined;
  const next = lines.slice(headerIndex + 1).find((line) => line.startsStatement && /^[ \t]*\[/.test(line.text));
  return {
    start: lines[headerIndex].start,
    end: next ? next.start : lines[lines.length - 1].end,
    header: lines[headerIndex].text.trimEnd(),
  };
}

const tableHeader = /^[ \t]*\[\[?/;

// Only ASCII escapes can spell mcp_servers. Leave other keys and all values untouched.
function escapedServersRoot(line: string): boolean {
  const key = /^[ \t]*(?:\[\[?[ \t]*)?"([^"\r\n]*)"[ \t]*[.=\]]/.exec(line)?.[1];
  if (!key?.includes('\\')) return false;
  const name = key.replaceAll(/\\(?:u00|U000000|x)([\da-fA-F]{2})/g, (_, hex: string) =>
    String.fromCharCode(Number.parseInt(hex, 16)),
  );
  return name === 'mcp_servers';
}

// `mcp_servers = { ... }` or `mcp_servers.other = ...` before the first table: a `[mcp_servers.*]` header would clash.
const topLevelServersKey = /^[ \t]*(?:mcp_servers|"mcp_servers"|'mcp_servers')[ \t]*[.=]/;
// A header whose first key, or the key under `mcp_servers`, is a quoted string with an escape such as `"load\u0077ise"`.
const escapedHeaderKey =
  /^[ \t]*\[\[?[ \t]*(?:"[^"\\\n]*\\[^"\n]*"[ \t]*\.|(?:mcp_servers|"mcp_servers"|'mcp_servers')[ \t]*\.[ \t]*"[^"\\\n]*\\)/;

// True when the file defines `mcp_servers` in a way a plain `[mcp_servers.<name>]` table cannot safely be added to or
// found in, so the caller leaves the file unchanged.
function hasUneditableServers(lines: TomlLine[], owned: TextRange | undefined): boolean {
  let inTable = false;
  let inServers = false;
  for (const line of lines) {
    if (!line.startsStatement) continue;
    const header = tableHeader.test(line.text);
    if ((!inTable || header) && escapedServersRoot(line.text)) return true;
    if (header) {
      inTable = true;
      if (escapedHeaderKey.test(line.text)) return true;
      const servers = /^\s*\[\[?\s*(?:mcp_servers|"mcp_servers"|'mcp_servers')\s*(.*)/.exec(line.text);
      inServers = servers?.[1].startsWith(']') ?? false;
      if (servers && line.start !== owned?.start && /^\.\s*(?:loadwise|"loadwise"|'loadwise')\s*[.\]]/.test(servers[1]))
        return true;
    } else if (inServers && /^\s*(?:(?:loadwise|"loadwise"|'loadwise')\s*[.=]|"[^"\\]*\\)/.test(line.text)) {
      return true;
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
