// MySQL's EXPLAIN names a table by its alias (`FROM orders o` gives table_name `o`), so plan
// entries are resolved through the aliases the statement declares.
import { tokenizeRange } from '../sql/mysql-tokens.js';
import type { MysqlToken } from '../types/mysql-statements.js';

export interface AliasedTable {
  schema?: string;
  name: string;
}

// EXPLAIN can reuse a name in different query blocks. Null marks a name with conflicting targets.
export type MysqlAliases = Map<string, AliasedTable | null>;

// Words that can follow a table reference and are not an alias.
const clauseWords = new Set([
  'WHERE',
  'JOIN',
  'INNER',
  'LEFT',
  'RIGHT',
  'CROSS',
  'NATURAL',
  'STRAIGHT_JOIN',
  'ON',
  'USING',
  'USE',
  'FORCE',
  'IGNORE',
  'PARTITION',
  'GROUP',
  'ORDER',
  'HAVING',
  'WINDOW',
  'LIMIT',
  'UNION',
  'EXCEPT',
  'INTERSECT',
  'FOR',
  'LOCK',
  'INTO',
]);

function isNameToken(token: MysqlToken | undefined): token is MysqlToken {
  return token !== undefined && (token.type === 'ident' || token.type === 'word');
}

function isAliasToken(token: MysqlToken | undefined): token is MysqlToken {
  return isNameToken(token) && (token.type === 'ident' || !clauseWords.has(token.upper));
}

// Reads `[schema.]table [AS] alias` at `position`; returns the position after it.
function readTableReference(tokens: MysqlToken[], position: number, aliases: MysqlAliases) {
  const first = tokens[position];
  if (!isNameToken(first)) return position;
  const qualified = tokens[position + 1]?.value === '.' && isNameToken(tokens[position + 2]);
  const table: AliasedTable = qualified
    ? { schema: first.value, name: tokens[position + 2].value }
    : { name: first.value };
  let cursor = position + (qualified ? 3 : 1);
  if (tokens[cursor]?.upper === 'AS') cursor += 1;
  const alias = tokens[cursor];
  const name = isAliasToken(alias) ? alias.value : table.name;
  const previous = aliases.get(name);
  if (previous === undefined) aliases.set(name, table);
  else if (previous && (previous.name !== table.name || previous.schema !== table.schema)) aliases.set(name, null);
  return isAliasToken(alias) ? cursor + 1 : cursor;
}

/** Table aliases declared after FROM and JOIN, including comma-separated FROM lists. */
export function mysqlTableAliases(sql: string): MysqlAliases {
  const aliases: MysqlAliases = new Map();
  const tokens = tokenizeRange(sql, 0, sql.length);
  for (const [position, token] of tokens.entries()) {
    if (token.type !== 'word' || (token.upper !== 'FROM' && token.upper !== 'JOIN')) continue;
    let cursor = readTableReference(tokens, position + 1, aliases);
    while (tokens[cursor]?.value === ',') cursor = readTableReference(tokens, cursor + 1, aliases);
  }
  return aliases;
}
