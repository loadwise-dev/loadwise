import { tokenizeRange } from '../../performance/sql/mysql-tokens.js';
import type { MysqlToken } from '../../performance/types/mysql-statements.js';

export const sqlIdentifier = /^[a-z_]\w*$/i;

const sqlQuotedParts =
  /--[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:\\[\s\S]|""|[^"\\])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1/g;
const standardQuotedParts =
  /--[^\r\n]*|#(?:>>?|-)|#(?=(?:\s|\/\*(?:(?!\*\/)[\s\S])*\*\/)*(?:[+~-]\s*)?(?:[0-9]|'[+-]?[0-9]+'|\?|:[a-zA-Z_]\w*\b|\(|[\p{L}_][\p{L}\p{N}_$.]*\s*(?:[<>=+\-*/&|^#(]|\b(?:AND|OR|IS|IN|BETWEEN)\b)))|#[^\r\n]*|\/\*[\s\S]*?\*\/|\b[Ee]'(?:\\[\s\S]|''|[^'\\])*'|'(?:''|[^'])*'|"(?:""|[^"])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1/gu;
const hashLeftOperand = /[\p{L}\p{M}\p{N}_$)\]'"]$/u;

function rawTableName(token: MysqlToken | undefined): string | undefined {
  if (!token) return;
  if (token.type === 'word' || token.type === 'ident') return token.value;
  if (token.type === 'string' && token.value.startsWith('"') && token.value.endsWith('"'))
    return token.value.slice(1, -1).replaceAll('""', '"');
}

function rawIdentifier(tokens: readonly MysqlToken[], index: number) {
  const bracketed = tokens[index]?.type === 'punct' && tokens[index].value === '[';
  if (bracketed && tokens[index + 2]?.value !== ']') return;
  const name = rawTableName(tokens[index + (bracketed ? 1 : 0)]);
  if (name && sqlIdentifier.test(name)) return { name, next: index + (bracketed ? 3 : 1) };
}

function executableBody(part: string): string | undefined {
  const prefix = part.startsWith('/*M!') ? 4 : part.startsWith('/*!') ? 3 : 0;
  if (prefix) return ' ' + part.slice(prefix, -2).replace(/^[0-9]{5,6}/, '') + ' ';
}

function rawTokens(sql: string): MysqlToken[] {
  const code = sql.replaceAll(sqlQuotedParts, (part: string, delimiter: string | undefined) => {
    if (delimiter) return ' ';
    return executableBody(part) ?? part;
  });
  return tokenizeRange(code, 0, code.length);
}

function lastRawCharacter(sql: string, start: number, end: number) {
  let index = end - 1;
  while (index >= start && /\s/.test(sql[index])) index--;
  return index >= start ? index : undefined;
}

function standardRawSql(sql: string): string {
  let previousEnd = 0;
  let previousOperand = -1;
  return sql.replaceAll(standardQuotedParts, (part: string, delimiter: string | undefined, offset: number) => {
    previousOperand = lastRawCharacter(sql, previousEnd, offset) ?? previousOperand;
    previousEnd = offset + part.length;
    if (part.startsWith('--') || part.startsWith('/*')) return executableBody(part) ?? ' ';
    const left = previousOperand < 0 ? '' : sql.slice(Math.max(0, previousOperand - 1), previousOperand + 1);
    previousOperand = previousEnd - 1;
    if (delimiter || /^e?'/i.test(part)) return ' ';
    if (part === '#>' || part === '#>>' || part === '#-') return '>';
    if (part === '#' && hashLeftOperand.test(left)) return '^';
    // Preserve the quote boundary without interpreting backslashed names as schema identifiers.
    if (part.startsWith('"')) return part.replaceAll('\\', '!');
    return part;
  });
}

function incompleteStandardQuote(token: MysqlToken): boolean {
  return token.type === 'string' && (token.value.startsWith("'") || !/^"(?:[^"]|"")*"$/.test(token.value));
}

function rawTokenizations(sql: string): MysqlToken[][] {
  const primary = rawTokens(sql);
  // Knex builders need not expose the client. Inspect ordinary PostgreSQL-style quotes as a possible interpretation.
  if (!sql.includes("\\'") && !sql.includes('\\"') && !sql.includes('#')) return [primary];
  const standard = standardRawSql(sql);
  const alternative = tokenizeRange(standard, 0, standard.length);
  // Complete single-quoted strings were masked. Double-quoted identifiers must also close.
  if (alternative.some(incompleteStandardQuote)) return [primary];
  return [primary, alternative];
}

function topLevelRawDisjunction(tokens: readonly MysqlToken[]): boolean | undefined {
  let depth = 0;
  let hasDisjunction = false;
  for (const [index, token] of tokens.entries()) {
    if (token.type === 'punct' && token.value === '(') depth++;
    if (token.type === 'punct' && token.value === ')') depth--;
    if (depth < 0) return hasDisjunction || undefined;
    if (depth !== 0) continue;
    const next = tokens[index + 1];
    if (token.type === 'word' && (token.upper === 'OR' || token.upper === 'UNION')) hasDisjunction = true;
    if (isRawXor(token, tokens[index - 1], next, tokens[index + 2])) hasDisjunction = true;
    if (token.type === 'punct' && token.value === '|' && next?.value === '|' && token.end === next.start)
      hasDisjunction = true;
  }
  return hasDisjunction || (depth === 0 ? false : undefined);
}

function isRawXor(token: MysqlToken, previous?: MysqlToken, next?: MysqlToken, following?: MysqlToken): boolean {
  if (token.type !== 'word' || token.upper !== 'XOR' || !previous || !next) return false;
  // In other dialects XOR can be a column name or a function.
  const hasLeft =
    previous.type === 'punct'
      ? previous.value === ')' || previous.value === '?'
      : !/^(?:AND|NOT|IS|IN|LIKE)$/.test(previous.upper);
  return hasLeft && startsRawOperand(next, following);
}

function startsRawOperand(token: MysqlToken, following: MysqlToken | undefined): boolean {
  if (token.type !== 'punct') return true;
  if (token.value === ':') return following?.type === 'word';
  if (token.value === '.') return !!following && token.end === following.start && /^[0-9]/.test(following.value);
  return /^[?(+!~-]$/.test(token.value);
}

function rawJoinedTableNames(tokens: readonly MysqlToken[]): string[] {
  const tables: string[] = [];
  let depth = 0;
  for (let index = 0; index < tokens.length; index++) {
    const token = tokens[index];
    if (token.type === 'punct' && token.value === '(') depth++;
    if (token.type === 'punct' && token.value === ')') depth--;
    if (depth !== 0) continue;
    const joinWord = token.type === 'word' && (token.upper === 'JOIN' || token.upper === 'STRAIGHT_JOIN');
    if (!joinWord && !(token.type === 'punct' && token.value === ',')) continue;
    const next = tokens[index + 1];
    if (next?.type === 'word' && next.upper === 'LATERAL') continue;
    const tableIndex = index + (next?.type === 'word' && next.upper === 'ONLY' ? 2 : 1);
    const first = rawIdentifier(tokens, tableIndex);
    if (!first) continue;
    const qualified = tokens[first.next]?.value === '.';
    const second = qualified ? rawIdentifier(tokens, first.next + 1) : undefined;
    if (qualified && !second) continue;
    if (tokens[second?.next ?? first.next]?.value === '(') continue;
    tables.push(second ? first.name + '.' + second.name : first.name);
  }
  return tables;
}

export function hasRawScopeDisjunction(sql: string): boolean {
  const variants = rawTokenizations(sql).map(topLevelRawDisjunction);
  return variants.includes(true) || variants.every((value) => value === undefined);
}

export function rawJoinedTables(sql: string): string[] {
  return [...new Set(rawTokenizations(sql).flatMap(rawJoinedTableNames))];
}
