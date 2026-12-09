// `knex-scope-unverified`: an awaited Knex query on a table that `knexScopes` protects must pin the
// configured column to the trusted authorization helper with `.where({ column: value })`,
// `.where(column, value)` or `.where(column, '=', value)`. Needs resolved knex types.
import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, effectiveProperty, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { declaredInPackage, stringValue } from '../../performance/schema/ts-helpers.js';
import { tokenizeRange } from '../../performance/sql/mysql-tokens.js';
import { plainSyntax, scopeMessage, scopedDocument, scopedFilter } from './object-filter.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { MysqlToken } from '../../performance/types/mysql-statements.js';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain, scalar, trustedValue } = scopeEvidence();
const ruleId = 'knex-scope-unverified';
const packages = ['knex'];
// `'invoice'` or `'invoice as i'`: the table and its optional alias.
const tableReference = /^([a-z_]\w*(?:\.[a-z_]\w*)?)(?:\s+as\s+([a-z_$][\w$]*))?$/i;
const sqlQuotedParts =
  /--[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:\\[\s\S]|""|[^"\\])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1/g;
const standardQuotedParts =
  /--[^\r\n]*|#(?:>>?|-)|#(?=(?:\s|\/\*(?:(?!\*\/)[\s\S])*\*\/)*(?:[+~-]\s*)?(?:[0-9]|'[+-]?[0-9]+'|\?|:[a-zA-Z_]\w*\b|\(|[\p{L}_][\p{L}\p{N}_$.]*\s*(?:[<>=+\-*/&|^#(]|\b(?:AND|OR|IS|IN|BETWEEN)\b)))|#[^\r\n]*|\/\*[\s\S]*?\*\/|\b[Ee]'(?:\\[\s\S]|''|[^'\\])*'|'(?:''|[^'])*'|"(?:""|[^"])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1/gu;
const identifier = /^[a-z_]\w*$/i;
const tableSteps = new Set(['from', 'table', 'into', 'fromRaw']);
const scopingSteps = new Set(['where', 'andWhere']);
// Steps that replace or widen the WHERE, or hand the builder to other code.
const widening = /^(?:or[A-Z]|union|clear|modify$|with(?!Schema$))/;
const joins = /Join$|^join(?:Raw)?$/;

interface Step {
  name: string;
  call: CallExpression;
}

interface TableTarget {
  table: string;
  alias: string | undefined;
  requireQualifier?: boolean;
  unknownAlias?: boolean;
  maybeOverridden?: boolean;
}

interface KnexQuery {
  tables: TableTarget[];
  steps: Step[];
  site: Node;
}

function isKnexInstance(node: Expression, checker: CheckerAdapter): boolean {
  return typeFromPackage(checker.getTypeAtLocation(node), packages, ['Knex', 'Transaction']);
}

function collectAliases(object: ObjectLiteralExpression, aliases: Set<string>): number {
  let unresolvedAliases = 0;
  for (const property of object.properties) {
    if (ts.isSpreadAssignment(property)) {
      const spread = ts.skipOuterExpressions(property.expression);
      if (ts.isObjectLiteralExpression(spread)) unresolvedAliases += collectAliases(spread, aliases);
      // An opaque spread can contribute multiple aliases.
      else unresolvedAliases += 2;
      continue;
    }
    const name = staticPropertyName(property.name);
    if (name === undefined) {
      unresolvedAliases++;
      continue;
    }
    if (name === '__proto__' && ts.isPropertyAssignment(property) && !ts.isComputedPropertyName(property.name))
      continue;
    aliases.add(name);
  }
  return unresolvedAliases;
}

// Knex accepts literal table references and object maps of aliases to tables.
function tableOfAlias(property: Node): string | undefined {
  if (!ts.isPropertyAssignment(property)) return;
  const table = stringValue(ts.skipOuterExpressions(property.initializer));
  const match = table && tableReference.exec(table);
  if (match && !match[2]) return match[1];
}

function readTableReferences(argument: Expression | undefined): TableTarget[] {
  if (!argument) return [];
  const value = ts.skipOuterExpressions(argument);
  const reference = stringValue(value);
  if (reference !== undefined) {
    const match = tableReference.exec(reference);
    return match ? [{ table: match[1], alias: match[2] }] : [];
  }
  if (!ts.isObjectLiteralExpression(value)) return [];
  const aliases = new Set<string>();
  const unresolvedAliases = collectAliases(value, aliases);
  const targets: TableTarget[] = [];
  const requireQualifier = aliases.size + unresolvedAliases > 1;
  const uncertainAliases = new Set<string>();
  for (const alias of aliases) {
    const property = effectiveProperty(value, alias);
    if (property === 'unknown') {
      uncertainAliases.add(alias);
      continue;
    }
    if (!property) continue;
    const table = tableOfAlias(property);
    if (table) targets.push({ table, alias, requireQualifier });
  }
  const collectPossibleAliases = (object: ObjectLiteralExpression, laterMayOverride = false): void => {
    for (const property of object.properties) {
      const maybeOverridden = laterMayOverride || property !== object.properties.at(-1);
      if (ts.isSpreadAssignment(property)) {
        const spread = ts.skipOuterExpressions(property.expression);
        if (ts.isObjectLiteralExpression(spread)) collectPossibleAliases(spread, maybeOverridden);
        continue;
      }
      if (!ts.isPropertyAssignment(property)) continue;
      const alias = staticPropertyName(property.name);
      if (alias !== undefined && !uncertainAliases.has(alias)) continue;
      const table = tableOfAlias(property);
      if (table && !targets.some((target) => target.table === table && target.alias === alias))
        targets.push({
          table,
          alias,
          unknownAlias: alias === undefined,
          requireQualifier,
          maybeOverridden: maybeOverridden || alias !== undefined,
        });
    }
  };
  collectPossibleAliases(value);
  return targets;
}

// Walks from the outermost call down to `db('invoice')` or `db.from('invoice')`.
function readQuery(top: CallExpression, checker: CheckerAdapter): KnexQuery | undefined {
  const steps: Step[] = [];
  let reference: Expression | undefined;
  let current: Expression = top;
  while (ts.isCallExpression(current)) {
    const callee = plain(current.expression);
    // `db('invoice')` or `this.knex('invoice')`.
    if (isKnexInstance(callee, checker)) {
      reference = current.arguments[0];
      break;
    }
    if (!ts.isPropertyAccessExpression(callee) || !declaredInPackage(callee.name, checker, packages)) return;
    const name = callee.name.text;
    steps.unshift({ name, call: current });
    current = plain(callee.expression);
  }
  // The last table setter replaces earlier selections, including a callable Knex root.
  const tableSelection = steps.findLast((step) => tableSteps.has(step.name));
  if (tableSelection) reference = tableSelection.name === 'fromRaw' ? undefined : tableSelection.call.arguments[0];
  const tables = readTableReferences(reference);
  const site = ts.isPropertyAccessExpression(top.expression) ? top.expression.name : top.expression;
  return { tables, steps, site };
}

// The chain ends here and its result is awaited, returned or chained with `then`.
function executedTop(call: CallExpression): boolean {
  let node: Node = call;
  while (ts.isParenthesizedExpression(node.parent)) node = node.parent;
  const parent = node.parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === node) return parent.name.text === 'then';
  return (
    ts.isAwaitExpression(parent) || ts.isReturnStatement(parent) || (ts.isArrowFunction(parent) && parent.body === node)
  );
}

function scopedPredicate(
  step: Step,
  target: TableTarget,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  requireQualifier: boolean,
): boolean {
  if (requireQualifier && target.unknownAlias) return false;
  const table = unqualifiedTable(target.table);
  const qualifiers = target.alias ? [target.alias] : [target.table, table];
  const syntax = requireQualifier
    ? { fieldKeys: new Set(qualifiers.map((qualifier) => qualifier + '.' + scope.field)) }
    : plainSyntax(scope.field, [target.table, table, ...(target.alias ? [target.alias] : [])]);
  const [first, second, third] = step.call.arguments;
  if (step.call.arguments.length === 1) return scopedFilter(first, scope, checker, syntax);
  const column = stringValue(first);
  const value = step.call.arguments.length === 2 ? second : stringValue(second) === '=' ? third : undefined;
  if (!column || !syntax.fieldKeys.has(column) || !value || step.call.arguments.length > 3) return false;
  return scalar(checker.getTypeAtLocation(value), false) && trustedValue(value, scope, checker);
}

function missingEvidence(query: KnexQuery, target: TableTarget, scope: ScopePolicy, context: SecurityRuleContext) {
  const checker = context.checker;
  if (!context.strictNullChecks) return { detail: 'Enable strictNullChecks to verify the scope value.' };
  const names = query.steps.map((step) => step.name);
  const insert = query.steps.find((step) => step.name === 'insert');
  if (insert) {
    const data = plain(insert.call.arguments[0]);
    const rows = data && ts.isArrayLiteralExpression(data) ? data.elements : [data];
    if (!rows.length || !rows.every((row) => scopedDocument(row, scope, checker, true)))
      return { detail: 'Each inserted row needs ' + scope.field + ' set by the configured authorization function.' };
    return;
  }
  const update = query.steps.find((step) => step.name === 'update');
  if (
    update &&
    // `update(data, returning, options)`: only the first argument assigns values.
    !(update.call.arguments.length >= 1 && scopedDocument(update.call.arguments[0], scope, checker, false))
  )
    return { detail: 'Verify the update preserves the authorized scope with an explicit object.' };
  if (names.includes('truncate')) return { detail: "Truncating removes every tenant's rows." };
  const verified = query.steps.some(
    (step) =>
      scopingSteps.has(step.name) && scopedPredicate(step, target, scope, checker, target.requireQualifier === true),
  );
  const widened = query.steps.some(widensScope);
  const joined = names.some((name) => joins.test(name));
  if (verified && !widened && !joined) return;
  return {
    detail:
      "Constrain the query with where('" +
      scope.field +
      "', <authorized scope>) from the configured authorization function.",
    contextualReason:
      verified && (widened || joined)
        ? 'Review OR conditions, joins and composed builders for the configured scope.'
        : undefined,
  };
}

function unqualifiedTable(table: string): string {
  return table.slice(table.lastIndexOf('.') + 1);
}

// Undefined means no explicit schema. Null means a withSchema argument could not be resolved.
type SelectedSchema = string | null | undefined;

function selectedSchema(step: Step | undefined, checker: CheckerAdapter): SelectedSchema {
  if (!step) return;
  const argument = step.call.arguments[0] && ts.skipOuterExpressions(step.call.arguments[0]);
  const value = argument && ts.isIdentifier(argument) ? constInitializer(argument, checker) : argument;
  const schema = stringValue(value);
  return schema && identifier.test(schema) ? schema : null;
}

function policyNames(scopes: Readonly<Record<string, ScopePolicy>>, table: string, schema: SelectedSchema): string[] {
  const exact = schema && !table.includes('.') ? schema + '.' + table : table;
  const explicit = table.includes('.') || typeof schema === 'string';
  if (explicit || (schema === undefined && Object.hasOwn(scopes, table))) {
    const selected = Object.hasOwn(scopes, exact) ? exact : unqualifiedTable(table);
    return Object.hasOwn(scopes, selected) ? [selected] : [];
  }
  return Object.keys(scopes).filter((name) => name === table || name.endsWith('.' + table));
}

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
  if (name && identifier.test(name)) return { name, next: index + (bracketed ? 3 : 1) };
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

const hashLeftOperand = /[\p{L}\p{M}\p{N}_$)\]'"]$/u;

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

function incompleteStandardQuote(token: MysqlToken): boolean {
  return token.type === 'string' && (token.value.startsWith("'") || !/^"(?:[^"]|"")*"$/.test(token.value));
}

function widensScope(step: Step): boolean {
  if (widening.test(step.name)) return true;
  if (step.name !== 'whereRaw' && step.name !== 'andWhereRaw') return false;
  const sql = stringValue(step.call.arguments[0]);
  if (sql === undefined) return true;
  const variants = rawTokenizations(sql).map(topLevelRawDisjunction);
  return variants.includes(true) || variants.every((value) => value === undefined);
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
    if (token.type === 'word' && token.upper === 'OR') hasDisjunction = true;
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

function directlyJoinedTables(step: Step): TableTarget[] {
  if (step.name !== 'joinRaw') return readTableReferences(step.call.arguments[0]);
  const sql = stringValue(step.call.arguments[0]);
  if (!sql) return [];
  const tables = new Set(rawTokenizations(sql).flatMap(rawJoinedTableNames));
  return [...tables].map((table) => ({ table, alias: undefined }));
}

function rawRelationName(tokens: readonly MysqlToken[], index: number): string | undefined {
  const first = rawIdentifier(tokens, index);
  if (!first) return;
  const qualified = tokens[first.next]?.value === '.';
  const second = qualified ? rawIdentifier(tokens, first.next + 1) : undefined;
  if (qualified && !second) return;
  if (tokens[second?.next ?? first.next]?.value === '(') return;
  return second ? first.name + '.' + second.name : first.name;
}

type RelationGroup = 'projection' | 'from' | 'join';

function readRawRelations(
  tokens: readonly MysqlToken[],
  start: number,
  depth: number,
  groups: Map<number, RelationGroup>,
  tables: string[],
): void {
  let target = start;
  let groupDepth = depth;
  while (target < tokens.length) {
    const token = tokens[target];
    if (token.type === 'word' && ['LATERAL', 'ONLY'].includes(token.upper)) {
      target++;
      continue;
    }
    if (token.type !== 'punct' || token.value !== '(') break;
    groupDepth++;
    target++;
    if (tokens[target]?.type === 'word') {
      if (tokens[target].upper === 'SELECT' || tokens[target].upper === 'WITH') {
        groups.set(groupDepth, 'projection');
        return;
      }
      if (tokens[target].upper === 'TABLE') {
        groups.set(groupDepth, 'projection');
        target++;
        continue;
      }
    }
    groups.set(groupDepth, 'join');
  }
  const table = rawRelationName(tokens, target);
  if (table) tables.push(table);
}

function entersRawRelation(
  tokens: readonly MysqlToken[],
  index: number,
  depth: number,
  groups: Map<number, RelationGroup>,
): boolean {
  const token = tokens[index];
  const group = groups.get(depth);
  if (depth !== 0 && !group) return false;
  if (token.type === 'punct') return token.value === ',' && group !== 'projection';
  if (token.type !== 'word') return false;
  if (group !== undefined && group !== 'join' && token.upper === 'FROM') {
    groups.set(depth, 'from');
    return true;
  }
  if (
    group === 'from' &&
    /^(?:WHERE|GROUP|HAVING|WINDOW|ORDER|LIMIT|OFFSET|FETCH|UNION|INTERSECT|EXCEPT|FOR)$/.test(token.upper)
  )
    groups.set(depth, 'projection');
  if (token.upper === 'APPLY') {
    const modifier = tokens[index - 1];
    return modifier?.type === 'word' && (modifier.upper === 'CROSS' || modifier.upper === 'OUTER');
  }
  return token.upper === 'JOIN' || token.upper === 'STRAIGHT_JOIN';
}

function escapedClosingBracket(token: MysqlToken, next: MysqlToken | undefined): boolean {
  return next?.type === 'punct' && next.value === ']' && next.start === token.end;
}

function isBracketIdentifierStart(tokens: readonly MysqlToken[], index: number): boolean {
  const token = tokens[index];
  if (token?.type !== 'punct' || token.value !== '[') return false;
  const previous = tokens[index - 1];
  if (!previous) return true;
  if (previous.end < token.start) return true;
  return previous.type === 'punct' && previous.value !== ')' && previous.value !== ']';
}

function bracketIdentifierEnd(tokens: readonly MysqlToken[], start: number): number | undefined {
  if (!isBracketIdentifierStart(tokens, start)) return;
  for (let index = start + 1; index < tokens.length; index++) {
    const token = tokens[index];
    if (token.type !== 'punct' || token.value !== ']') continue;
    if (!escapedClosingBracket(token, tokens[index + 1])) return index;
    index++;
  }
}

function enterRawParenGroup(
  tokens: readonly MysqlToken[],
  index: number,
  depth: number,
  groups: Map<number, RelationGroup>,
  tables: string[],
): number {
  const inGroup = groups.has(depth);
  const nextDepth = depth + 1;
  const next = tokens[index + 1];
  if (!inGroup || next?.type !== 'word') return nextDepth;
  if (next.upper === 'SELECT' || next.upper === 'WITH') {
    groups.set(nextDepth, 'projection');
  } else if (next.upper === 'TABLE' && !groups.has(nextDepth)) {
    groups.set(nextDepth, 'projection');
    readRawRelations(tokens, index + 2, nextDepth, groups, tables);
  }
  return nextDepth;
}

function rawJoinedTableNames(tokens: readonly MysqlToken[]): string[] {
  const tables: string[] = [];
  const groups = new Map<number, RelationGroup>();
  let depth = 0;
  let brackets = 0;
  for (let index = 0; index < tokens.length; index++) {
    const token = tokens[index];
    const identifierEnd = brackets === 0 ? bracketIdentifierEnd(tokens, index) : undefined;
    if (identifierEnd !== undefined) {
      index = identifierEnd;
      continue;
    }
    if (token.type === 'punct' && token.value === '[') brackets++;
    if (brackets && token.type === 'punct' && token.value === ']') {
      if (brackets === 1 && escapedClosingBracket(token, tokens[index + 1])) index++;
      else brackets--;
      continue;
    }
    if (brackets) continue;
    if (token.type === 'punct' && token.value === '(') {
      depth = enterRawParenGroup(tokens, index, depth, groups, tables);
    }
    if (token.type === 'punct' && token.value === ')') {
      groups.delete(depth);
      depth--;
    }
    if (entersRawRelation(tokens, index, depth, groups)) readRawRelations(tokens, index + 1, depth, groups, tables);
  }
  return tables;
}

function opaqueJoin(step: Step, scope: ScopePolicy): boolean {
  const [, left, operatorOrRight, explicitRight] = step.call.arguments;
  if (!left) return step.name !== 'crossJoin';
  if (step.call.arguments.length !== 3 && step.call.arguments.length !== 4) return true;
  const right = explicitRight ?? operatorOrRight;
  // An equality on the scope column could carry the scope through the other side.
  const simpleOtherColumn = (argument: Expression) => {
    const column = stringValue(argument);
    return !!column && unqualifiedTable(column) !== scope.field;
  };
  return (
    (explicitRight !== undefined && stringValue(operatorOrRight) !== '=') ||
    !simpleOtherColumn(left) ||
    !simpleOtherColumn(right)
  );
}

function uncertainTable(target: TableTarget, name: string, schema: SelectedSchema): boolean {
  return (
    schema === null ||
    target.maybeOverridden === true ||
    (typeof schema !== 'string' && !target.table.includes('.') && name.includes('.'))
  );
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.knexScopes;
  if (!scopes || ts.isOptionalChain(call) || !executedTop(call)) return;
  const query = readQuery(call, context.checker);
  if (!query) return;
  const { checker } = context;
  const schema = selectedSchema(
    query.steps.findLast((step) => step.name === 'withSchema'),
    checker,
  );
  for (const target of query.tables) {
    for (const name of policyNames(scopes, target.table, schema)) {
      const evidence = missingEvidence(query, target, scopes[name], context);
      if (!evidence) continue;
      const reason = uncertainTable(target, name, schema)
        ? 'Verify the effective table alias and schema selected by the query.'
        : undefined;
      context.report(query.site, ruleId, scopeMessage(name, evidence.detail), evidence.contextualReason ?? reason);
    }
  }
  reportJoins(query, scopes, context);
}

function reportJoins(query: KnexQuery, scopes: Readonly<Record<string, ScopePolicy>>, context: SecurityRuleContext) {
  const widened = query.steps.some((step) => widensScope(step) || step.name === 'joinRaw');
  let joinSchema: SelectedSchema;
  for (const join of query.steps) {
    if (join.name === 'withSchema') joinSchema = selectedSchema(join, context.checker);
    if (!joins.test(join.name)) continue;
    const schema = join.name === 'joinRaw' ? undefined : joinSchema;
    for (const target of directlyJoinedTables(join)) {
      reportJoinedTarget(query, target, { join, schema, widened, scopes }, context);
    }
  }
}

function reportJoinedTarget(
  query: KnexQuery,
  target: TableTarget,
  {
    join,
    schema,
    widened,
    scopes,
  }: {
    join: Step;
    schema: SelectedSchema;
    widened: boolean;
    scopes: Readonly<Record<string, ScopePolicy>>;
  },
  context: SecurityRuleContext,
) {
  for (const name of policyNames(scopes, target.table, schema)) {
    const scope = scopes[name];
    const verified =
      context.strictNullChecks &&
      query.steps.some(
        (step) => scopingSteps.has(step.name) && scopedPredicate(step, target, scope, context.checker, true),
      );
    if (verified && !widened) continue;
    const contextual =
      (verified && widened) ||
      join.name === 'joinRaw' ||
      opaqueJoin(join, scope) ||
      uncertainTable(target, name, schema);
    context.report(
      query.site,
      ruleId,
      scopeMessage(name, 'Constrain the joined table ' + (target.alias ?? target.table) + ' to the configured scope.'),
      contextual ? 'Review raw, composed, or scope-dependent join conditions and schemas separately.' : undefined,
    );
  }
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
