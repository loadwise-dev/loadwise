import fs from 'node:fs';
import path from 'node:path';
import { readBoundedFixText } from '../../shared/fix/read-fix-text.js';
import { MAX_EVIDENCE_BYTES } from '../evidence/read-evidence-file.js';
import { localStatements } from '../sql/local-statements.js';
import { isSqliteSelect, sqliteTokens } from '../sql/sqlite-tokens.js';
import { createPositionIndex } from '../sql/locations.js';
import type { DbFinding } from '../types/db-model.js';
import type { DatabaseSync } from 'node:sqlite';

const largeTableRows = 1_000;
const sqliteScanRule = 'db-sqlite-large-scan';
// Only bind a scan to an unaliased outer table. An alias or CTE can shadow a real table.
function unaliasedFilteredTable(sql: string): string | undefined {
  const outer: string[] = [];
  let depth = 0;
  for (const { trivia, punctuation, text } of sqliteTokens(sql)) {
    if (trivia) continue;
    if (punctuation === '(') depth++;
    if (depth === 0) outer.push(text.toLowerCase());
    if (punctuation === ')') depth--;
  }
  const select = outer.indexOf('select');
  const from = outer.indexOf('from', select + 1);
  if (select < 0 || from < 0 || outer[from + 2] !== 'where') return;
  const unquote = (token: string) => token.replaceAll(/^(?:"|`|\[)|(?:"|`|\])$/g, '');
  const name = unquote(outer[from + 1]);
  if (outer.slice(0, select).some((token) => unquote(token) === name)) return;
  return name;
}
const asciiTableName = /^[a-z_]\w*$/i;
const tableAccess = /^(?:SCAN|SEARCH)\b/;

/** The database file could not be opened or its catalog read; a usage error, not a crash. */
export class SqliteReadError extends Error {}

function readCatalog(database: DatabaseSync) {
  try {
    database.exec('PRAGMA query_only = ON; PRAGMA trusted_schema = OFF;');
    const tables = new Map(
      database
        .prepare("SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table'")
        .all()
        .map(({ name }) => String(name))
        .filter((name) => asciiTableName.test(name))
        .map((name) => [name.toLowerCase(), name]),
    );
    const version = database.prepare('SELECT sqlite_version() AS version').get();
    return { tables, version };
  } catch {
    throw new SqliteReadError('Could not read the SQLite database file. Check that it is a readable SQLite database.');
  }
}

export async function inspectSqlite(directory: string, databaseFile: string, queryFile: string) {
  const filename = path.resolve(directory, databaseFile);
  if (!fs.statSync(filename, { throwIfNoEntry: false })?.isFile())
    throw new Error('SQLite needs an existing database file.');
  let text: string | undefined;
  try {
    text = readBoundedFixText(path.resolve(directory, queryFile), MAX_EVIDENCE_BYTES);
  } catch {
    throw new SqliteReadError('Could not read the --queries file.');
  }
  if (text === undefined) {
    throw new SqliteReadError(`Pass a regular UTF-8 --queries file of at most ${MAX_EVIDENCE_BYTES} bytes.`);
  }
  const { DatabaseSync } = await import('node:sqlite');
  let database: DatabaseSync;
  try {
    database = new DatabaseSync(filename, { readOnly: true, allowExtension: false });
  } catch {
    throw new SqliteReadError('Could not open the SQLite database file read-only.');
  }
  const plans: { line: number; column: number; details: string[] }[] = [];
  const notes: string[] = [];
  const findings: DbFinding[] = [];
  try {
    const { tables, version } = readCatalog(database);
    const position = createPositionIndex(text);
    const knownLarge = new Map<string, boolean>();
    for (const statement of localStatements(text)) {
      const { line, column } = position.fromCharOffset(statement.offset);
      if (!isSqliteSelect(statement.text)) {
        notes.push(`${queryFile}:${line} is not a SELECT and was skipped.`);
        continue;
      }
      try {
        const details = database
          .prepare('EXPLAIN QUERY PLAN ' + statement.text)
          .all()
          .map(({ detail }) => String(detail));
        plans.push({ line, column, details });
        // Plan entries name aliases, so several table accesses cannot prove which relation was
        // scanned. Other entries (USE TEMP B-TREE FOR ORDER BY) read no table.
        const accesses = details.filter((detail) => tableAccess.test(detail));
        if (accesses.length !== 1) continue;
        const filteredTable = unaliasedFilteredTable(statement.text);
        const scannedTable = /^SCAN (?:TABLE )?([a-z_]\w*)$/i.exec(accesses[0])?.[1]?.toLowerCase();
        if (!filteredTable || scannedTable !== filteredTable) continue;
        const table = tables.get(filteredTable);
        if (!table) continue;
        if (!knownLarge.has(table)) {
          const identifier = '"' + table.replaceAll('"', '""') + '"';
          const sampled = database
            .prepare(`SELECT count(*) AS size FROM (SELECT 1 FROM main.${identifier} LIMIT ${largeTableRows + 1})`)
            .get();
          knownLarge.set(table, Number(sampled?.size) > largeTableRows);
        }
        if (knownLarge.get(table))
          findings.push({
            ruleId: sqliteScanRule,
            file: queryFile,
            line,
            column,
            message: `SQLite plans an unindexed scan of ${table} with over ${largeTableRows} rows. Review the filter and whether a suitable index can narrow the lookup.`,
          });
      } catch {
        notes.push(`${queryFile}:${line} could not be explained by SQLite and was skipped.`);
      }
    }
    return { serverVersion: String(version?.version), plans, notes, findings };
  } finally {
    database.close();
  }
}
