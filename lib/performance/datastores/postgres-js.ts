import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import { typeFromPackage } from '../analysis/package-types.js';
import { awaitedResult, clientSideQuery, firstElementRead } from '../query-loops/query-results.js';
import { destructuredFirst } from '../orm/row-materialization.js';
import { maskOuterSql, maskSqlLiteralsAndComments } from '../orm/row-sources.js';
import { directRowCount, reportRowReads } from './postgres.js';
import type { TaggedTemplateExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';
import type { RowReads } from './postgres.js';

const POSTGRES_PACKAGES = ['postgres'];
const SQL_TYPES = ['Sql', 'TransactionSql', 'ReservedSql'];
const orderedQuery = /\border\s+by\b/i;
const joinSql = /\bjoin\b|\bfrom\s+[a-z_][a-z0-9_$]*(?:\s+(?:as\s+)?[a-z_][a-z0-9_$]*)?\s*,/i;
const orSql = /\bor\b/i;
// An equality on a key column already reads one row when there is no join or OR branch.
const keyEquality = /\b(?:where|and)\s+(?:\w+\.)?id\s*=(?!\s*(?:any|some|all)\b)/i;
const groupedKeyEquality = /\bwhere\s+\(\s*(?:\w+\.)?id\s*=(?!\s*(?:any|some|all)\b)/i;
const boundScalarFlags =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.Null;

function isBoundScalar(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.isUnion()) return !!type.types?.every((part) => isBoundScalar(part, checker));
  if (type.flags & ts.TypeFlags.Intersection) return !!type.types?.some((part) => isBoundScalar(part, checker));
  if (type.flags & boundScalarFlags) return true;
  const symbol = type.getSymbol();
  return (
    symbol?.name === 'Date' &&
    symbol.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile())) === true
  );
}

function hasOpaqueArrayElement(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const tuple = checker.isTupleType
    ? checker.isTupleType(type)
    : !!checker.getPropertyOfType(type, '0') && !!checker.getPropertyOfType(type, 'length');
  if (!checker.isArrayType(type) && !tuple) return false;
  const elements = checker.getTypeArguments(type);
  return !elements.length || !elements.every((element) => isBoundScalar(element, checker));
}

function changesSql(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.flags & (ts.TypeFlags.Union | ts.TypeFlags.Intersection))
    return !type.types?.length || type.types.some((part) => changesSql(part, checker));
  return typeFromPackage(type, POSTGRES_PACKAGES) || hasOpaqueArrayElement(type, checker);
}

function isSingleRowEquality(statement: string): boolean {
  const outer = maskOuterSql(statement);
  if (joinSql.test(outer) || orSql.test(outer)) return false;
  if (keyEquality.test(outer)) return true;
  const masked = maskSqlLiteralsAndComments(statement);
  return !joinSql.test(masked) && !orSql.test(masked) && groupedKeyEquality.test(masked);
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
    // postgres.js expands arrays of query fragments into SQL but binds ordinary scalar arrays.
    const { checker } = context;
    const type = checker.getTypeAtLocation(value);
    if (changesSql(type, checker)) return;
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
