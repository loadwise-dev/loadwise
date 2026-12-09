import { ts } from '../engine/compiler.js';
import { awaitedResult, clientSideQuery, firstElementRead } from '../query-loops/query-results.js';
import { destructuredFirst } from '../orm/row-materialization.js';
import { maskOuterSql } from '../orm/row-sources.js';
import { directRowCount, reportRowReads } from './postgres.js';
import type { TaggedTemplateExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';
import type { RowReads } from './postgres.js';

const POSTGRES_PACKAGES = ['postgres'];
const SQL_TYPES = ['Sql', 'TransactionSql', 'ReservedSql'];
const orderedQuery = /\border\s+by\b/i;
const joinSql = /\bjoin\b|\bfrom\s+[a-z_][a-z0-9_$]*(?:\s+(?:as\s+)?[a-z_][a-z0-9_$]*)?\s*,/i;
const orSql = /\bor\b/i;
// An equality on a key column already reads one row when there is no join or OR branch.
const keyEquality = /\b(?:where|and)\s+(?:\w+\.)?id\s*=/i;

function isSingleRowEquality(statement: string): boolean {
  const outer = maskOuterSql(statement);
  return !joinSql.test(outer) && !orSql.test(outer) && keyEquality.test(outer);
}

// The statement with `$1`, `$2`... in place of interpolated values. A fragment, helper or nested
// query (anything typed by postgres.js itself) changes the SQL, so the text is unknown.
function queryText(node: TaggedTemplateExpression, context: PerformanceRuleContext): string | undefined {
  const { template } = node;
  if (ts.isNoSubstitutionTemplateLiteral(template)) return template.text;
  let text = template.head.text;
  for (const [index, span] of template.templateSpans.entries()) {
    const value = ts.skipOuterExpressions(span.expression);
    if (ts.isTaggedTemplateExpression(value) || context.isPackageType(value, POSTGRES_PACKAGES)) return;
    // An array can hold fragments (`${conditions}`) whose SQL is not visible here.
    const type = context.checker.getTypeAtLocation(value);
    if (context.checker.isArrayType(type) || context.checker.isTupleType?.(type)) return;
    text += `$${index + 1}${span.literal.text}`;
  }
  return text;
}

function checkPostgresJsTemplate(node: TaggedTemplateExpression, context: PerformanceRuleContext): void {
  const awaited = awaitedResult(node);
  if (!awaited) return;
  const indexed = firstElementRead(awaited)?.argumentExpression;
  const destructured = indexed ? undefined : destructuredFirst(awaited);
  const reads: RowReads = {
    count: directRowCount(awaited),
    first: indexed,
    clientSide: clientSideQuery(awaited, context.checker),
  };
  if (!reads.count && !reads.first && !destructured && !reads.clientSide) return;
  const statement = queryText(node, context);
  if (statement === undefined || !context.isPackageType(node.tag, POSTGRES_PACKAGES, SQL_TYPES)) return;
  // `const [row] = await sql`...`` is postgres.js's usual single-row read; only an ordered query is
  // clearly picking one row out of many.
  if (destructured && orderedQuery.test(statement)) reads.first = destructured;
  if (isSingleRowEquality(statement)) reads.first = undefined;
  reportRowReads(statement, undefined, reads, context);
}

export { checkPostgresJsTemplate };
