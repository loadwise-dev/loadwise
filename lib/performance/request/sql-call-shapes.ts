// Raw-SQL call shapes shared by sql-select-star-in-query and webhook-missing-idempotency-check:
// which packages expose query methods, and the SQL text of a call argument when it is static.
import { ts } from '../../shared/analysis/compiler.js';
import type { Node } from 'typescript';

const SQL_QUERY_PACKAGES = [
  'pg',
  '@types/pg',
  'pg-pool',
  '@types/pg-pool',
  'mysql2',
  'knex',
  '@prisma/client',
  '.prisma',
];
const SQL_QUERY_METHODS = new Set(['query', 'execute', 'raw', '$queryRawUnsafe', 'rawQuery']);

function staticSqlText(node: Node | undefined): string | undefined {
  if (!node) return;
  const expression = ts.skipOuterExpressions(node);
  if (ts.isStringLiteralLike(expression)) return expression.text;
  if (ts.isTemplateExpression(expression)) {
    return expression.head.text + expression.templateSpans.map((span) => ` ? ${span.literal.text}`).join('');
  }
}

export { SQL_QUERY_METHODS, SQL_QUERY_PACKAGES, staticSqlText };
