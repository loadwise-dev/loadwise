// compose-hardcoded-secret: secret-looking keys under `environment:` that carry a literal value.
import { isDefaultPassword, isSecretKey, isPlaceholderValue, redactedValueNote } from './secret-values.js';
import type { FileFinding } from '../types/file-finding.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const localCredentialsReason = 'Default credentials for a local service.';
const localServiceReason = 'Credentials of a local datastore container.';
const composeName = /^(?:docker-)?compose(?:[.-].+)?\.ya?ml$|\.compose\.ya?ml$/i;
// Stock datastore and object-store images are started with throwaway credentials next to the code
// that uses them.
const datastoreImage =
  /^\s*image:\s*["']?(?:[\w.-]+\/)*[\w.-]*(?:postgres|mysql|mariadb|mongo|redis|oracle|mssql|sqlserver|cockroach|minio|rustfs|localstack|rabbitmq|clickhouse|elasticsearch|opensearch)/i;
const environmentHeader = /^(\s*)environment:\s*(?:#.*)?$/;
const flowEnvironment = /^(\s*)environment:\s*\{(.*)$/;
// A list item or mapping value that opens a literal or folded block scalar; its deeper lines are text, not entries.
const blockScalarStart = /[:-]\s+[|>][+-]?\d?[+-]?\s*(?:#.*)?$/;
const sequenceLine = /^\s*-(?:\s|$)/;
const listEntry = /^([A-Za-z_][\w.]*)=(.*)$/;
const mapEntry = /^\s*["']?([A-Za-z_][\w.]*)["']?\s*:\s*(\S.*)$/;
// A list item or mapping value that opens a quoted scalar; the scalar may continue on later lines.
const quotedScalarStart = /^\s*(?:-\s+)?(?:["']?[A-Za-z_][\w.]*["']?\s*:\s+)?(["'])/;

// Splits the text after an inline `{` at top-level commas and stops at the closing brace outside
// quotes. A quote only opens at a scalar boundary, so an apostrophe inside a plain scalar
// (O'Reilly) is literal. Returns undefined when the brace never closes on the line (a comment
// starts first) or more than a comment follows.
function splitFlowEntries(rest: string): string[] | undefined {
  const parts: string[] = [];
  let start = 0;
  let quote: string | undefined;
  let atBoundary = true;
  for (let index = 0; index < rest.length; index++) {
    const ch = rest[index];
    if (quote) {
      if (quote === '"' && ch === '\\') index++;
      else if (quote === "'" && ch === "'" && rest[index + 1] === "'") index++;
      else if (ch === quote) quote = undefined;
      continue;
    }
    if (ch === '#' && (index === 0 || /\s/.test(rest[index - 1]))) return undefined;
    if (atBoundary && (ch === '"' || ch === "'")) quote = ch;
    else if (ch === '}') {
      parts.push(rest.slice(start, index));
      return /^\s*(?:#.*)?$/.test(rest.slice(index + 1)) ? parts : undefined;
    } else if (ch === ',') {
      parts.push(rest.slice(start, index));
      start = index + 1;
    }
    if (ch === ',' || ch === ':') atBoundary = true;
    else if (!/\s/.test(ch)) atBoundary = false;
  }
  return undefined;
}

const doubleQuoteEscapes: Record<string, string> = {
  n: '\n',
  t: '\t',
  r: '\r',
  '0': '\0',
  '"': '"',
  '\\': '\\',
  '/': '/',
};

// Decodes the quoted YAML scalar so classification sees the value the container receives.
function unquoteScalar(value: string): string {
  const match = /^(["'])(.*)\1$/.exec(value);
  if (!match) return value;
  if (match[1] === "'") return match[2].replaceAll("''", "'");
  return match[2].replaceAll(/\\(?:x([0-9a-fA-F]{2})|u([0-9a-fA-F]{4})|(.))/g, (whole, hex2, hex4, simple) =>
    hex2 || hex4 ? String.fromCodePoint(Number.parseInt(hex2 || hex4, 16)) : (doubleQuoteEscapes[simple] ?? whole),
  );
}

function flowEntriesOf(rest: string): Array<{ key: string; value: string }> {
  const entries: Array<{ key: string; value: string }> = [];
  for (const raw of splitFlowEntries(rest) ?? []) {
    const match = mapEntry.exec(raw.trim());
    if (!match) continue;
    entries.push({ key: match[1], value: unquoteScalar(match[2].replace(/^&\S+\s+/, '')) });
  }
  return entries;
}

function isComposeFile(file: string) {
  return composeName.test(file.split('/').at(-1) ?? '');
}

function indentOf(line: string) {
  return line.length - line.trimStart().length;
}

// The quote still open after scanning text, honouring backslash escapes in double quotes and '' in single.
function openQuoteAfter(text: string, openQuote: string | undefined) {
  let open = openQuote;
  for (let index = 0; index < text.length; index++) {
    const char = text[index];
    if (!open) continue;
    if (open === '"' && char === '\\') index++;
    else if (char === open && open === "'" && text[index + 1] === "'") index++;
    else if (char === open) open = undefined;
  }
  return open;
}

// A quoted scalar ends at its closing quote, so a ` #` inside it belongs to the value.
const quotedScalar = /^"((?:[^"\\]|\\.)*)"|^'((?:[^']|'')*)'/;
const listPrefix = /^\s*-\s+/;

function entryOf(line: string) {
  const trimmed = line.trimEnd();
  const prefix = listPrefix.exec(trimmed);
  const item = prefix && trimmed.slice(prefix[0].length);
  const scalar = item && quotedScalar.exec(item);
  const match = item ? listEntry.exec(scalar ? unquoteScalar(scalar[0]) : item) : mapEntry.exec(trimmed);
  if (!match) return undefined;
  const [, key, rawValue] = match;
  const quoted = quotedScalar.exec(rawValue);
  if (quoted) return { key, value: quoted[1] ?? quoted[2] };
  if (scalar) return { key, value: rawValue };
  return { key, value: rawValue.replace(/(?<!\s)\s+#.*$/, '').replace(/^(["'])(.*)\1$/, '$2') };
}

// True when the service that owns the environment block at headerIndex runs a stock datastore
// image.
function runsDatastoreImage(lines: readonly string[], headerIndex: number, headerIndent: number) {
  // A comment line, even at column 0, does not end the service.
  const isServiceBoundary = (line: string) =>
    line.trim() && !line.trimStart().startsWith('#') && indentOf(line) < headerIndent;
  const isSiblingImage = (line: string) => indentOf(line) === headerIndent && datastoreImage.test(line);
  for (let index = headerIndex - 1; index >= 0 && !isServiceBoundary(lines[index]); index--) {
    if (isSiblingImage(lines[index])) return true;
  }
  for (let index = headerIndex + 1; index < lines.length && !isServiceBoundary(lines[index]); index++) {
    if (isSiblingImage(lines[index])) return true;
  }
  return false;
}

const localDevComposeFile =
  /(?:(?:^|\/)(?:e2e|tests?|__tests__|fixtures?|examples?|sandbox|local|dev)\/)|(?:[._-](?:dev|development|test|local)\.ya?ml$)/i;

function contextualReasonFor(value: string, datastoreService: boolean, file?: string) {
  if (datastoreService) return localServiceReason;
  if (file && localDevComposeFile.test(normalizeSlashes(file))) return localCredentialsReason;
  return isDefaultPassword(value) ? localCredentialsReason : undefined;
}

function checkCompose(text: string, file?: string): FileFinding[] {
  const findings: FileFinding[] = [];
  const lines = text.split(/\r?\n/);
  let environmentIndent: number | undefined;
  let datastoreService = false;
  let blockScalarIndent: number | undefined;
  let openQuote: string | undefined;
  lines.forEach((line, index) => {
    if (openQuote) {
      openQuote = openQuoteAfter(line, openQuote);
      return;
    }
    if (!line.trim() || line.trim().startsWith('#')) return;
    const indent = indentOf(line);
    if (
      environmentIndent !== undefined &&
      (indent < environmentIndent || (indent === environmentIndent && !sequenceLine.test(line)))
    ) {
      environmentIndent = undefined;
    }
    if (blockScalarIndent !== undefined) {
      if (indent > blockScalarIndent) return;
      blockScalarIndent = undefined;
    }
    if (blockScalarStart.test(line)) blockScalarIndent = indent;
    const flow = flowEnvironment.exec(line);
    if (flow) {
      const flowIndent = flow[1].length;
      const isDatastore = runsDatastoreImage(lines, index, flowIndent);
      for (const entry of flowEntriesOf(flow[2])) {
        if (!isSecretKey(entry.key) || isPlaceholderValue(entry.value, entry.key)) continue;
        const contextualReason = contextualReasonFor(entry.value, isDatastore, file);
        findings.push({
          ruleId: 'compose-hardcoded-secret',
          line: index + 1,
          column: indent + 1,
          ...(contextualReason && { contextualReason }),
          message: `Compose environment sets "${entry.key}" to a literal value (${redactedValueNote(entry.value)}). Read it from an env file or a secret instead.`,
        });
      }
      return;
    }
    const quotedStart = quotedScalarStart.exec(line);
    if (quotedStart) openQuote = openQuoteAfter(line.slice(quotedStart[0].length), quotedStart[1]);
    const header = environmentHeader.exec(line);
    if (header) {
      environmentIndent = header[1].length;
      datastoreService = runsDatastoreImage(lines, index, environmentIndent);
    }
    if (environmentIndent === undefined || header) return;
    const entry = entryOf(line);
    if (!entry || !isSecretKey(entry.key) || isPlaceholderValue(entry.value, entry.key)) return;
    const contextualReason = contextualReasonFor(entry.value, datastoreService, file);
    findings.push({
      ruleId: 'compose-hardcoded-secret',
      line: index + 1,
      column: indent + 1,
      ...(contextualReason && { contextualReason }),
      message: `Compose environment sets "${entry.key}" to a literal value (${redactedValueNote(entry.value)}). Read it from an env file or a secret instead.`,
    });
  });
  return findings;
}

export { checkCompose, isComposeFile };
