import { containsPlaceholder, createOperation } from './operations.js';
import { sqliteStatementEnd } from '../sql/local-statements.js';
import type { OffsetMapper, SqlExtraction } from '../types/migration-extraction.js';
import type { MigrationOperation, OperationInit } from '../types/migration-operations.js';

interface Token {
  text: string;
  offset: number;
  name?: string;
  word?: string;
  literal?: string;
}

type StatementFields = Omit<OperationInit, 'file' | 'line' | 'column'>;

const identifierWord = /^[\p{L}_][\p{L}\p{N}_$]*$/u;
const sqlTokens =
  /(--[^\r\n]*|\/\*[\s\S]*?\*\/|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`|\[[^\]]*\])|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])/gu;
const recognizedPragmas = new Set(['FOREIGN_KEYS', 'DEFER_FOREIGN_KEYS', 'FOREIGN_KEY_CHECK']);

function sqlitePragma(tokens: Token[]): StatementFields | undefined {
  const nameIndex = tokens[2]?.text === '.' && tokens[1]?.name ? 3 : 1;
  const name = tokens[nameIndex]?.name?.toUpperCase();
  if (!name) return;
  // Other pragmas, such as journal_mode or user_version, configure the connection or file, not rows.
  if (!recognizedPragmas.has(name)) return { kind: 'other' };
  if (name === 'FOREIGN_KEY_CHECK') {
    const database = nameIndex === 1 ? 'main' : tokens[1].name;
    return tokens.length === nameIndex + 1 ? { kind: 'other', sqliteForeignKeyCheck: database } : { kind: 'other' };
  }
  if (name !== 'FOREIGN_KEYS' || tokens.length === nameIndex + 1) return { kind: 'other' };

  const operator = tokens[nameIndex + 1]?.text;
  const valueToken = tokens[nameIndex + 2];
  const value =
    (operator === '=' && tokens.length === nameIndex + 3) ||
    (operator === '(' && tokens[nameIndex + 3]?.text === ')' && tokens.length === nameIndex + 4)
      ? (valueToken?.word ?? (valueToken?.name ?? valueToken?.literal)?.toUpperCase())
      : undefined;
  if (value && ['0', 'OFF', 'FALSE', 'NO'].includes(value)) return { kind: 'other', sqliteForeignKeys: 'disabled' };
  if (value && ['1', 'ON', 'TRUE', 'YES'].includes(value)) return { kind: 'other', sqliteForeignKeys: 'enabled' };
  return { kind: 'other', sqliteForeignKeys: 'unknown' };
}

function keyword(tokens: Token[], index: number, ...words: string[]): boolean {
  return words.every((word, offset) => tokens[index + offset]?.word === word);
}

function relation(tokens: Token[], index: number) {
  const first = tokens[index]?.name;
  if (!first) return;
  if (tokens[index + 1]?.text !== '.') return { table: first, next: index + 1 };
  const table = tokens[index + 2]?.name;
  if (table) return { table, tableSchema: first, next: index + 3 };
}

function afterColumns(tokens: Token[], start: number): number | undefined {
  if (tokens[start]?.text !== '(') return;
  let depth = 0;
  for (let index = start; index < tokens.length; index++) {
    if (tokens[index].text === '(') depth++;
    if (tokens[index].text === ')' && --depth === 0) return index + 1;
  }
}

function sqliteCreate(tokens: Token[], index: number, temporary = false): StatementFields | undefined {
  const createIfAbsent = keyword(tokens, index, 'IF', 'NOT', 'EXISTS');
  const target = relation(tokens, index + (createIfAbsent ? 3 : 0));
  if (!target) return;
  if (temporary && target.tableSchema && target.tableSchema.toLowerCase() !== 'temp') return;
  const end = afterColumns(tokens, target.next);
  if (end === undefined || end === target.next + 2) return;
  const tail = tokens
    .slice(end)
    .map((token) => token.word ?? token.text)
    .join(' ');
  if (tail !== '' && !/^(?:STRICT|WITHOUT ROWID|STRICT , WITHOUT ROWID|WITHOUT ROWID , STRICT)$/.test(tail)) return;
  const sqliteMayDiscardRows = tokens.some(
    (_token, index) =>
      keyword(tokens, index, 'ON', 'CONFLICT', 'IGNORE') || keyword(tokens, index, 'ON', 'CONFLICT', 'REPLACE'),
  );
  return {
    kind: 'create-table',
    table: target.table,
    tableSchema: temporary ? 'temp' : target.tableSchema,
    createIfAbsent,
    sqliteMayDiscardRows,
  };
}

function sqliteAlter(tokens: Token[]): StatementFields | undefined {
  const target = relation(tokens, 2);
  if (!target) return;
  const { table, tableSchema, next } = target;
  const identity = { table, tableSchema };
  if (keyword(tokens, next, 'RENAME', 'TO') && next + 3 === tokens.length && tokens[next + 2]?.name) {
    return { ...identity, kind: 'rename-table', newName: tokens[next + 2].name };
  }
  if (
    keyword(tokens, next, 'RENAME', 'COLUMN') &&
    keyword(tokens, next + 3, 'TO') &&
    next + 5 === tokens.length &&
    tokens[next + 2]?.name &&
    tokens[next + 4]?.name
  ) {
    return { ...identity, kind: 'rename-column', columnName: tokens[next + 2].name, newName: tokens[next + 4].name };
  }
  // SQLite also permits omitting COLUMN in DROP and RENAME.
  if (
    keyword(tokens, next, 'RENAME') &&
    keyword(tokens, next + 2, 'TO') &&
    next + 4 === tokens.length &&
    tokens[next + 1]?.name &&
    tokens[next + 3]?.name
  ) {
    return { ...identity, kind: 'rename-column', columnName: tokens[next + 1].name, newName: tokens[next + 3].name };
  }
  if (keyword(tokens, next, 'DROP')) {
    const columnIndex = next + (keyword(tokens, next + 1, 'COLUMN') ? 2 : 1);
    if (columnIndex + 1 === tokens.length && tokens[columnIndex]?.name) {
      return { ...identity, kind: 'drop-column', columnName: tokens[columnIndex].name };
    }
  }
  if (keyword(tokens, next, 'ADD') && tokens[next + (keyword(tokens, next + 1, 'COLUMN') ? 2 : 1)]?.name)
    return { ...identity, kind: 'add-column' };
}

// `name, name, ...` from `start` up to `end`, folded for comparison, or undefined for anything else.
function plainColumns(tokens: Token[], start: number, end: number): string[] | undefined {
  const columns: string[] = [];
  if ((end - start) % 2 === 0) return;
  for (let index = start; index < end; index += 2) {
    const name = tokens[index]?.name;
    if (!name || (index + 1 < end && tokens[index + 1].text !== ',')) return;
    columns.push(name.replaceAll(/[A-Z]/g, (letter) => letter.toLowerCase()));
  }
  return columns.length > 0 && new Set(columns).size === columns.length ? columns : undefined;
}

// `INSERT INTO new (a, b) SELECT a, b FROM old`, as Prisma and drizzle-kit write table rebuilds.
function sqliteNamedCopy(tokens: Token[], target: { table: string; tableSchema?: string; next: number }) {
  const listEnd = afterColumns(tokens, target.next);
  if (listEnd === undefined || !keyword(tokens, listEnd, 'SELECT')) return;
  const destination = plainColumns(tokens, target.next + 1, listEnd - 1);
  const fromIndex = tokens.findIndex((token, index) => index > listEnd && token.word === 'FROM');
  const projection = fromIndex === -1 ? undefined : plainColumns(tokens, listEnd + 1, fromIndex);
  const source = fromIndex === -1 ? undefined : relation(tokens, fromIndex + 1);
  if (!destination || !projection || !source || source.next !== tokens.length) return;
  if (destination.join('\0') !== projection.join('\0')) return;
  return {
    kind: 'data' as const,
    table: target.table,
    tableSchema: target.tableSchema,
    sqliteCopyFrom: { table: source.table, tableSchema: source.tableSchema },
    sqliteCopyNamesColumns: true,
  };
}

function sqliteCopy(tokens: Token[]): StatementFields {
  if (!keyword(tokens, 0, 'INSERT', 'INTO')) return { kind: 'data' };
  const target = relation(tokens, 2);
  if (!target) return { kind: 'data' };
  const select = target.next;
  if (tokens[select]?.text === '(') return sqliteNamedCopy(tokens, target) ?? { kind: 'data' };
  if (!keyword(tokens, select, 'SELECT')) return { kind: 'data' };
  // A named projection cannot establish that every source column survives the rebuild.
  if (tokens[select + 1]?.text !== '*' || !keyword(tokens, select + 2, 'FROM')) return { kind: 'data' };
  const source = relation(tokens, select + 3);
  if (!source || source.next !== tokens.length) return { kind: 'data' };
  return {
    kind: 'data',
    table: target.table,
    tableSchema: target.tableSchema,
    sqliteCopyFrom: { table: source.table, tableSchema: source.tableSchema },
  };
}

function sqliteIndex(tokens: Token[], index: number): StatementFields | undefined {
  const name = relation(tokens, index + (keyword(tokens, index, 'IF', 'NOT', 'EXISTS') ? 3 : 0));
  if (!name || !keyword(tokens, name.next, 'ON')) return;
  const table = relation(tokens, name.next + 1);
  const columns = table && afterColumns(tokens, table.next);
  if (columns === undefined) return;
  if (columns === tokens.length || (keyword(tokens, columns, 'WHERE') && columns + 1 < tokens.length))
    return { kind: 'other' };
}

function sqliteSavepoint(tokens: Token[]): StatementFields | undefined {
  const command = tokens[0]?.word;
  let nameIndex = 1;
  if (command === 'ROLLBACK') {
    if (keyword(tokens, nameIndex, 'TRANSACTION')) nameIndex++;
    if (!keyword(tokens, nameIndex, 'TO')) return;
    nameIndex++;
  } else if (command !== 'SAVEPOINT' && command !== 'RELEASE') {
    return;
  }
  if (command !== 'SAVEPOINT' && keyword(tokens, nameIndex, 'SAVEPOINT')) nameIndex++;
  const name = tokens[nameIndex]?.name ?? tokens[nameIndex]?.literal;
  if (name === undefined || tokens.length !== nameIndex + 1) return;
  return {
    // Retain the coverage finding until migration rules model operations inside savepoints.
    kind: 'unparsed',
    savepointAction: command === 'SAVEPOINT' ? 'create' : command === 'RELEASE' ? 'release' : 'rollback',
    savepointName: name.replaceAll(/[A-Z]/g, (letter) => letter.toLowerCase()),
  };
}

// Statements that keep table rows intact: indexes, views and triggers, and database maintenance.
function sqliteSchemaObject(tokens: Token[]): StatementFields | undefined {
  const temporary = keyword(tokens, 1, 'TEMP') || keyword(tokens, 1, 'TEMPORARY') ? 1 : 0;
  if (keyword(tokens, 0, 'CREATE') && keyword(tokens, 1 + temporary, 'VIEW')) {
    return tokens.some((token) => token.word === 'AS') ? { kind: 'other' } : undefined;
  }
  // Trigger bodies may only insert, update, delete or select rows.
  if (keyword(tokens, 0, 'CREATE') && keyword(tokens, 1 + temporary, 'TRIGGER')) {
    return tokens.at(-1)?.word === 'END' ? { kind: 'other' } : undefined;
  }
  for (const objectType of ['INDEX', 'VIEW', 'TRIGGER']) {
    if (!keyword(tokens, 0, 'DROP', objectType)) continue;
    const target = relation(tokens, keyword(tokens, 2, 'IF', 'EXISTS') ? 4 : 2);
    return target?.next === tokens.length ? { kind: 'other' } : undefined;
  }
  if (/^(?:VACUUM|ANALYZE|REINDEX)$/.test(tokens[0]?.word ?? '')) return { kind: 'other' };
}

function statement(tokens: Token[]): StatementFields | undefined {
  if (keyword(tokens, 0, 'CREATE', 'TABLE')) return sqliteCreate(tokens, 2);
  if (keyword(tokens, 0, 'CREATE', 'TEMP', 'TABLE') || keyword(tokens, 0, 'CREATE', 'TEMPORARY', 'TABLE')) {
    return sqliteCreate(tokens, 3, true);
  }
  if (keyword(tokens, 0, 'DROP', 'TABLE')) {
    const target = relation(tokens, keyword(tokens, 2, 'IF', 'EXISTS') ? 4 : 2);
    return target?.next === tokens.length
      ? { kind: 'drop-table', table: target.table, tableSchema: target.tableSchema }
      : undefined;
  }
  if (keyword(tokens, 0, 'ALTER', 'TABLE')) return sqliteAlter(tokens);
  const words = tokens.map((token) => token.word ?? '?').join(' ');
  if (/^BEGIN(?: (?:DEFERRED|IMMEDIATE|EXCLUSIVE))?(?: TRANSACTION)?$/.test(words))
    return { kind: 'transaction-begin' };
  if (/^(?:COMMIT|END|ROLLBACK)(?: TRANSACTION)?$/.test(words))
    return { kind: 'transaction-end', transactionRollback: keyword(tokens, 0, 'ROLLBACK') };
  if (keyword(tokens, 0, 'INSERT')) return sqliteCopy(tokens);
  if (['SELECT', 'UPDATE', 'DELETE', 'REPLACE'].includes(tokens[0]?.word ?? '')) return { kind: 'data' };
  if (keyword(tokens, 0, 'PRAGMA')) return sqlitePragma(tokens);
  if (keyword(tokens, 0, 'CREATE', 'INDEX')) return sqliteIndex(tokens, 2);
  if (keyword(tokens, 0, 'CREATE', 'UNIQUE', 'INDEX')) return sqliteIndex(tokens, 3);
  return sqliteSchemaObject(tokens) ?? sqliteSavepoint(tokens);
}

function extractSqlite(sql: string, file: string, mapOffset: OffsetMapper): SqlExtraction {
  const operations: MigrationOperation[] = [];
  let tokens: Token[] = [];
  let invalid = false;
  let endsStatement = sqliteStatementEnd();
  const flush = (end: number) => {
    if (!tokens.length) return;
    const start = tokens[0].offset;
    const text = sql.slice(start, end);
    const dynamic = containsPlaceholder(text);
    const fields = dynamic || invalid ? undefined : statement(tokens);
    operations.push(createOperation({ file, sql: text, dynamic, ...mapOffset(start), kind: 'unparsed', ...fields }));
    tokens = [];
    invalid = false;
    endsStatement = sqliteStatementEnd();
  };
  for (const match of sql.matchAll(sqlTokens)) {
    const [text, trivia, identifier, literal, rawWord, punctuation] = match;
    if (trivia) continue;
    const offset = match.index;
    invalid ||= Boolean(punctuation && ('"\'`[]'.includes(punctuation) || sql.startsWith('/*', offset)));
    // Semicolons inside a trigger body do not end the CREATE TRIGGER statement.
    if (endsStatement(text)) {
      flush(offset);
      continue;
    }
    const name = identifier
      ? identifier.slice(1, -1).replaceAll(identifier[0] + identifier[0], identifier[0])
      : rawWord && identifierWord.test(rawWord)
        ? rawWord
        : undefined;
    tokens.push({
      text,
      offset,
      name,
      word: rawWord?.toUpperCase(),
      literal: literal?.slice(1, -1).replaceAll("''", "'"),
    });
  }
  flush(sql.length);
  return { operations, statementCount: operations.length };
}

export { extractSqlite };
