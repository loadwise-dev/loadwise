// SQL text helpers for the ORM rules that read literal statements: the code outside comments and
// literals, and the main statement with its parenthesized parts and WITH list dropped.
import { stripSqlCommentsAndLiterals } from '../request/sql-select-star.js';

// `WITH recent AS , archived AS MATERIALIZED ` once the parenthesized bodies are dropped.
const CTE_LIST = /^with\s+(?:recursive\s+)?(?:(?:[\w$]+|"[\w$]+"|"")\s+as\s+(?:not\s+)?(?:materialized\s+)?,?\s*)+/i;

// The text outside parentheses, with parenthesized text replaced by spaces at the same offsets; undefined when
// the parentheses do not balance.
function outsideParentheses(sql: string): string | undefined {
  let depth = 0;
  let outside = '';
  for (let index = 0; index < sql.length; index++) {
    const character = sql[index];
    if (character === '(') depth++;
    if (character === ')') {
      depth--;
      if (depth < 0) return;
    }
    outside += depth > 0 || character === ')' ? ' ' : character;
  }
  return depth === 0 ? outside : undefined;
}

// `WITH recent AS (SELECT ...) DELETE FROM t WHERE id IN (...)` -> `DELETE FROM t WHERE id IN`: a
// WHERE or LIMIT in a subquery or a CTE body does not filter the main statement. Expects text
// already passed through `sqlCode`.
function mainStatement(code: string, keepParentheses = false): string | undefined {
  const statement = code.trim();
  const outside = outsideParentheses(statement);
  if (outside === undefined) return;
  const cteLength = CTE_LIST.exec(outside)?.[0].length ?? 0;
  return (keepParentheses ? statement : outside).slice(cteLength).trim();
}

function sqlCodeWithIdentifiers(sql: string, mysql = false): string {
  return stripSqlCommentsAndLiterals(sql, mysql, true);
}

export { mainStatement, stripSqlCommentsAndLiterals as sqlCode, sqlCodeWithIdentifiers };
