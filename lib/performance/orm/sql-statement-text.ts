// SQL text helpers for the ORM rules that read literal statements: the code outside comments and
// literals, and the main statement with its parenthesized parts and WITH list dropped.
import { stripSqlCommentsAndLiterals } from '../request/sql-select-star.js';

// `WITH recent AS , archived AS MATERIALIZED ` once the parenthesized bodies are dropped.
const CTE_LIST = /^with\s+(?:recursive\s+)?(?:\w+\s+as\s+(?:not\s+)?(?:materialized\s+)?,?\s*)+/i;

// The text outside parentheses, with each parenthesized part replaced by a space; undefined when
// the parentheses do not balance.
function outsideParentheses(sql: string): string | undefined {
  let depth = 0;
  let outside = '';
  for (const character of sql) {
    if (character === '(') {
      if (depth === 0) outside += ' ';
      depth++;
    } else if (character === ')') {
      depth--;
      if (depth < 0) return;
    } else if (depth === 0) {
      outside += character;
    }
  }
  return depth === 0 ? outside : undefined;
}

// `WITH recent AS (SELECT ...) DELETE FROM t WHERE id IN (...)` -> `DELETE FROM t WHERE id IN`: a
// WHERE or LIMIT in a subquery or a CTE body does not filter the main statement. Expects text
// already passed through `sqlCode`.
function mainStatement(code: string): string | undefined {
  return outsideParentheses(code)?.trim().replace(CTE_LIST, '');
}

export { mainStatement, stripSqlCommentsAndLiterals as sqlCode };
