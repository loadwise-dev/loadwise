// Static hosting configuration checks for vercel.json, netlify.toml and the Netlify and Cloudflare
// Pages `_headers` and `_redirects` files: headers explicitly set to an unsafe value and redirects
// whose destination host comes from the request path.
import { checkConfiguredHeaders } from './http-headers.js';
import type { ConfiguredHeader } from './http-headers.js';
import { itemsOf, member, parseJsonValue, stringOf } from './json-nodes.js';
import type { FileFinding } from '../types/file-finding.js';

const redirectRule = 'hosting-redirect-external-wildcard';
const hostingNames = new Set(['vercel.json', 'netlify.toml', '_headers', '_redirects']);
const externalDestination = /^(?:https?:)?\/\/([^/?#]*)/i;
// The last host label is a path parameter (`:name`, `:path*`, `:splat`), a `*` or a `$1` capture.
const placeholderHost = /(?:^|\.)(?::[A-Za-z_]\w*\*?|\*|\$\d+)$/;
const redirectStatus = /^30[1-8]!?$/;
const tomlTable = /^\s*(\[\[?)\s*([\w."-]+)\s*\]\]?\s*(?:#.*)?$/;
const tomlKey = /^\s*("(?:[^"\\]|\\.)*"|'[^']*'|[\w.-]+)\s*=(.*)$/;

function baseName(file: string) {
  return file.split(/[\\/]/).at(-1) ?? '';
}

function isHostingConfigFile(file: string): boolean {
  return hostingNames.has(baseName(file));
}

function hostFromRequest(destination: string): boolean {
  const host = externalDestination.exec(destination.trim())?.[1];
  return host !== undefined && placeholderHost.test(host.replace(/:\d+$/, ''));
}

function redirectFinding(destination: string, line: number, column?: number): FileFinding {
  return {
    ruleId: redirectRule,
    line,
    ...(column !== undefined && { column }),
    message: `The redirect destination ${destination} takes its host from the request path, so a crafted link sends visitors to any site (open redirect). Use a fixed host and keep only the path dynamic.`,
  };
}

function checkVercel(text: string): FileFinding[] {
  const root = parseJsonValue('vercel.json', text);
  const findings: FileFinding[] = [];
  for (const entry of itemsOf(member(root, 'headers'))) {
    const headers: ConfiguredHeader[] = [];
    for (const header of itemsOf(member(entry, 'headers'))) {
      const name = stringOf(member(header, 'key'));
      const value = stringOf(member(header, 'value'));
      if (name && value) headers.push({ name: name.value, value: value.value, line: value.line, column: value.column });
    }
    findings.push(...checkConfiguredHeaders(headers));
  }
  for (const redirect of itemsOf(member(root, 'redirects'))) {
    const destination = stringOf(member(redirect, 'destination'));
    if (destination && hostFromRequest(destination.value))
      findings.push(redirectFinding(destination.value, destination.line, destination.column));
  }
  return findings;
}

function tomlString(raw: string): string {
  const lastQuote = Math.max(raw.lastIndexOf('"'), raw.lastIndexOf("'"));
  const comment = raw.slice(lastQuote + 1).search(/\s#/);
  const value = (comment < 0 ? raw : raw.slice(0, lastQuote + 1 + comment)).trim();
  if (value.startsWith("'")) return value.slice(1, value.lastIndexOf("'") > 0 ? value.lastIndexOf("'") : undefined);
  if (!value.startsWith('"')) return value;
  const end = value.lastIndexOf('"');
  return value.slice(1, end > 0 ? end : undefined).replaceAll(/\\(.)/g, '$1');
}

interface TomlTable {
  name: string;
  keys: Map<string, { value: string; line: number }>;
  values: ConfiguredHeader[];
}

// A line-based reader for the netlify.toml tables these checks need: [[redirects]], [[headers]] and
// [headers.values], including multi-line strings.
function readNetlifyTables(text: string): TomlTable[] {
  const tables: TomlTable[] = [];
  let current: TomlTable | undefined;
  let inValues = false;
  const lines = text.split(/\r?\n/);
  for (let index = 0; index < lines.length; index++) {
    const table = tomlTable.exec(lines[index]);
    if (table) {
      if (table[1] === '[[') {
        current = { name: table[2], keys: new Map(), values: [] };
        tables.push(current);
        inValues = false;
      } else inValues = current !== undefined && table[2] === `${current.name}.values`;
      continue;
    }
    const pair = tomlKey.exec(lines[index]);
    if (!pair || !current) continue;
    const key = tomlString(pair[1]);
    let raw = pair[2].trim();
    const line = index + 1;
    const delimiter = raw.slice(0, 3);
    if (delimiter === '"""' || delimiter === "'''") {
      const parts = [raw.slice(3)];
      while (!parts.at(-1)?.includes(delimiter) && index + 1 < lines.length) parts.push(lines[++index]);
      raw = parts.join(' ');
      raw = raw.slice(0, raw.includes(delimiter) ? raw.indexOf(delimiter) : undefined);
    } else raw = tomlString(raw);
    if (inValues) current.values.push({ name: key, value: raw, line });
    else current.keys.set(key, { value: raw, line });
  }
  return tables;
}

function checkNetlifyToml(text: string): FileFinding[] {
  const findings: FileFinding[] = [];
  for (const table of readNetlifyTables(text)) {
    if (table.name === 'headers') findings.push(...checkConfiguredHeaders(table.values));
    if (table.name !== 'redirects') continue;
    const destination = table.keys.get('to');
    const status = table.keys.get('status')?.value ?? '301';
    if (destination && redirectStatus.test(status) && hostFromRequest(destination.value))
      findings.push(redirectFinding(destination.value, destination.line));
  }
  return findings;
}

function checkHeadersFile(text: string): FileFinding[] {
  const blocks: ConfiguredHeader[][] = [];
  text.split(/\r?\n/).forEach((line, index) => {
    if (!line.trim() || line.trim().startsWith('#')) return;
    if (!/^\s/.test(line)) {
      blocks.push([]);
      return;
    }
    const header = /^(\s*)([\w-]+)\s*:(.*)$/.exec(line);
    if (header && blocks.length)
      blocks[blocks.length - 1].push({
        name: header[2],
        value: header[3].trimStart(),
        line: index + 1,
        column: header[1].length + 1,
      });
  });
  return blocks.flatMap((headers) => checkConfiguredHeaders(headers));
}

function checkRedirectsFile(text: string): FileFinding[] {
  const findings: FileFinding[] = [];
  text.split(/\r?\n/).forEach((line, index) => {
    if (line.trim().startsWith('#')) return;
    const [, ...rest] = line.trim().split(/\s+/);
    const targetIndex = rest.findIndex((word) => !word.includes('='));
    const destination = rest[targetIndex];
    const status = rest.slice(targetIndex + 1).find((word) => /^\d{3}!?$/.test(word)) ?? '301';
    if (destination && redirectStatus.test(status) && hostFromRequest(destination))
      findings.push(redirectFinding(destination, index + 1, line.indexOf(destination) + 1));
  });
  return findings;
}

function checkHostingConfig(file: string, text: string): FileFinding[] {
  const name = baseName(file);
  if (name === 'vercel.json') return checkVercel(text);
  if (name === 'netlify.toml') return checkNetlifyToml(text);
  return name === '_headers' ? checkHeadersFile(text) : checkRedirectsFile(text);
}

export { checkHostingConfig, isHostingConfigFile };
