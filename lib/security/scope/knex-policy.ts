// `knex-scope-unverified`: an awaited Knex query on a table that `knexScopes` protects must pin the
// configured column to the trusted authorization helper with `.where({ column: value })`,
// `.where(column, value)` or `.where(column, '=', value)`. Needs resolved knex types.
import { ts } from '../../performance/engine/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  outermostExpression,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { declaredInPackage, stringValue } from '../../performance/schema/ts-helpers.js';
import { tokenizeRange } from '../../performance/sql/mysql-tokens.js';
import { plainSyntax, resolvedDeclaration, scopeMessage, scopedDocument, scopedFilter } from './object-filter.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  VariableDeclaration,
} from 'typescript';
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

function tableReferenceText(argument: Expression | undefined, checker: CheckerAdapter): string | undefined {
  let value = argument && ts.skipOuterExpressions(argument);
  const visited = new Set<Expression>();
  while (value && ts.isIdentifier(value) && !visited.has(value)) {
    visited.add(value);
    value = constInitializer(value, checker);
  }
  return stringValue(value);
}

// Knex accepts literal table references and object maps of aliases to tables.
function tableOfAlias(property: Node, checker: CheckerAdapter): string | undefined {
  const value = ts.isPropertyAssignment(property)
    ? property.initializer
    : ts.isShorthandPropertyAssignment(property)
      ? property.name
      : undefined;
  const table = tableReferenceText(value, checker);
  const match = table && tableReference.exec(table);
  if (match && !match[2]) return match[1];
}

function readTableReferences(argument: Expression | undefined, checker: CheckerAdapter): TableTarget[] {
  if (!argument) return [];
  const value = ts.skipOuterExpressions(argument);
  const reference = tableReferenceText(value, checker);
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
    const table = tableOfAlias(property, checker);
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
      if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) continue;
      const alias = staticPropertyName(property.name);
      if (alias !== undefined && !uncertainAliases.has(alias)) continue;
      const table = tableOfAlias(property, checker);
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
  const tables = readTableReferences(reference, checker);
  const site = ts.isPropertyAccessExpression(top.expression) ? top.expression.name : top.expression;
  return { tables, steps, site };
}

// The chain ends here and its result is awaited, returned or chained with `then`.
function isComposedArgument(expression: Expression, checker: CheckerAdapter): boolean {
  let argument = outermostExpression(expression);
  while (true) {
    const parent = argument.parent;
    if (
      (ts.isSpreadAssignment(parent) || ts.isPropertyAssignment(parent)) &&
      ts.isObjectLiteralExpression(parent.parent)
    )
      argument = outermostExpression(parent.parent);
    else if (ts.isSpreadElement(parent) && ts.isArrayLiteralExpression(parent.parent))
      argument = outermostExpression(parent.parent);
    else if (ts.isArrayLiteralExpression(parent)) argument = outermostExpression(parent);
    else if (ts.isConditionalExpression(parent) && (argument === parent.whenTrue || argument === parent.whenFalse))
      argument = outermostExpression(parent);
    else if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name) && parent.initializer === argument) {
      const use = singleLocalReference(parent, checker);
      if (!use) return false;
      argument = outermostExpression(use);
    } else break;
  }
  const composition = argument.parent;
  if (
    !ts.isCallExpression(composition) ||
    !ts.isPropertyAccessExpression(composition.expression) ||
    !declaredInPackage(composition.expression.name, checker, packages)
  )
    return false;
  const method = composition.expression.name.text;
  if (method === 'union' || method === 'unionAll') return composition.arguments.some((item) => item === argument);
  return method !== 'joinRaw' && joins.test(method) && composition.arguments[0] === argument;
}

function executedTop(call: CallExpression, checker: CheckerAdapter): boolean {
  const node = outermostExpression(call);
  const parent = node.parent;
  // The composition checks callback-owned builders and getter results where they are consumed.
  if (ts.isReturnStatement(parent)) {
    const owner = ts.findAncestor(parent, ts.isFunctionLike);
    if (
      owner &&
      ts.isGetAccessorDeclaration(owner) &&
      ts.isObjectLiteralExpression(owner.parent) &&
      isComposedArgument(owner.parent, checker)
    )
      return false;
    if (owner && (ts.isFunctionExpression(owner) || ts.isArrowFunction(owner)) && isComposedArgument(owner, checker))
      return false;
  }
  if (ts.isArrowFunction(parent) && isComposedArgument(parent, checker)) return false;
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

function missingEvidence(
  query: KnexQuery,
  target: TableTarget,
  scope: ScopePolicy,
  context: SecurityRuleContext,
  insideComposition: boolean,
) {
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
  const joined = !insideComposition && names.some((name) => joins.test(name));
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

function directlyJoinedTables(step: Step, checker: CheckerAdapter): TableTarget[] {
  if (step.name !== 'joinRaw') return readTableReferences(step.call.arguments[0], checker);
  const sql = stringValue(step.call.arguments[0]);
  if (!sql) return [];
  const tables = new Set(rawTokenizations(sql).flatMap(rawJoinedTableNames));
  return [...tables].map((table) => ({ table, alias: undefined }));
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

function builderDeclaration(name: Identifier, checker: CheckerAdapter): Node | undefined {
  if (ts.isShorthandPropertyAssignment(name.parent))
    return checker.getShorthandAssignmentValueSymbol(name.parent)?.valueDeclaration;
  return resolvedDeclaration(name, checker);
}

function singleLocalReference(declaration: VariableDeclaration, checker: CheckerAdapter): Identifier | undefined {
  const source = declaration.getSourceFile();
  const statement = declaration.parent.parent;
  if (
    !ts.isIdentifier(declaration.name) ||
    !ts.isVariableStatement(statement) ||
    !(statement.declarationList.flags & ts.NodeFlags.Const) ||
    ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword) ||
    (ts.isSourceFile(statement.parent) && !ts.isExternalModule(source))
  )
    return;
  const name = declaration.name;
  let use: Identifier | undefined;
  const visit = (node: Node): true | undefined => {
    if (
      node !== name &&
      ts.isIdentifier(node) &&
      node.text === name.text &&
      builderDeclaration(node, checker) === declaration
    ) {
      if (use) return true;
      use = node;
    }
    return ts.forEachChild(node, visit);
  };
  if (!visit(source)) return use;
}

function singleUseInitializer(name: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = builderDeclaration(name, checker);
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.getSourceFile() === name.getSourceFile() &&
    declaration.pos < name.pos &&
    singleLocalReference(declaration, checker) === name
  )
    return declaration.initializer;
}

function callbackBuilder(
  callback: ArrowFunction | FunctionExpression,
  checker: CheckerAdapter,
): CallExpression | undefined {
  const body = callback.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const expression = ts.isBlock(body)
    ? statement && (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement))
      ? statement.expression
      : undefined
    : body;
  const call = expression && plain(expression);
  if (!call || !ts.isCallExpression(call)) return;
  let root: Expression = call;
  while (ts.isCallExpression(root) && ts.isPropertyAccessExpression(root.expression))
    root = plain(root.expression.expression);
  if (root.kind === ts.SyntaxKind.ThisKeyword && ts.isFunctionExpression(callback)) return call;
  const parameter = callback.parameters.find(
    (candidate) => !(ts.isIdentifier(candidate.name) && candidate.name.text === 'this'),
  );
  if (parameter && ts.isIdentifier(root) && resolvedDeclaration(root, checker) === parameter) return call;
}

function composedBuilders(argument: Expression | undefined, checker: CheckerAdapter): CallExpression[] {
  const builders: CallExpression[] = [];
  const addBuilder = (expression: Expression | undefined): void => {
    const candidate = expression && ts.skipOuterExpressions(expression);
    if (!candidate) return;
    if (ts.isCallExpression(candidate)) builders.push(candidate);
    else if (ts.isIdentifier(candidate)) addBuilder(singleUseInitializer(candidate, checker));
    else if (ts.isArrowFunction(candidate) || ts.isFunctionExpression(candidate))
      addBuilder(callbackBuilder(candidate, checker));
    else if (ts.isConditionalExpression(candidate)) {
      const condition = ts.skipOuterExpressions(candidate.condition);
      if (condition.kind !== ts.SyntaxKind.FalseKeyword) addBuilder(candidate.whenTrue);
      if (condition.kind !== ts.SyntaxKind.TrueKeyword) addBuilder(candidate.whenFalse);
    } else if (ts.isArrayLiteralExpression(candidate)) {
      for (const item of candidate.elements) addBuilder(ts.isSpreadElement(item) ? item.expression : item);
    } else if (ts.isObjectLiteralExpression(candidate)) visitAliases(candidate, candidate);
  };
  const visitReturn = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) addBuilder(node.expression);
    else ts.forEachChild(node, visitReturn);
  };
  const visitAliases = (object: ObjectLiteralExpression, root: ObjectLiteralExpression): void => {
    for (const property of object.properties) {
      if (ts.isSpreadAssignment(property)) {
        const expression = ts.skipOuterExpressions(property.expression);
        const spread = ts.isIdentifier(expression) ? singleUseInitializer(expression, checker) : expression;
        if (spread && ts.isObjectLiteralExpression(spread)) visitAliases(spread, root);
        continue;
      }
      const name = staticPropertyName(property.name);
      const selected = name === undefined ? undefined : effectiveProperty(root, name);
      if (name !== undefined && selected !== property && selected !== 'unknown') continue;
      if (ts.isPropertyAssignment(property)) addBuilder(property.initializer);
      if (ts.isShorthandPropertyAssignment(property)) addBuilder(singleUseInitializer(property.name, checker));
      if (ts.isGetAccessorDeclaration(property) && property.body) visitReturn(property.body);
    }
  };
  addBuilder(argument);
  return builders;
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
  if (!scopes || ts.isOptionalChain(call) || !executedTop(call, context.checker)) return;
  const query = readQuery(call, context.checker);
  if (query) checkQuery(query, scopes, context);
}

function checkQuery(
  query: KnexQuery,
  scopes: Readonly<Record<string, ScopePolicy>>,
  context: SecurityRuleContext,
  insideComposition = false,
  visited = new Set<Node>(),
): void {
  const { checker } = context;
  if (visited.has(query.site)) return;
  visited.add(query.site);
  const checkBuilder = (builder: CallExpression): void => {
    const nested = readQuery(builder, checker);
    if (nested) checkQuery(nested, scopes, context, true, visited);
  };
  const nestedReason = insideComposition ? 'Verify the scope applied to this branch of the composed query.' : undefined;
  const schema = selectedSchema(
    query.steps.findLast((step) => step.name === 'withSchema'),
    checker,
  );
  for (const target of query.tables) {
    for (const name of policyNames(scopes, target.table, schema)) {
      const evidence = missingEvidence(query, target, scopes[name], context, insideComposition);
      if (!evidence) continue;
      const reason = uncertainTable(target, name, schema)
        ? 'Verify the effective table alias and schema selected by the query.'
        : undefined;
      context.report(
        query.site,
        ruleId,
        scopeMessage(name, evidence.detail),
        evidence.contextualReason ?? reason ?? nestedReason,
      );
    }
  }
  reportJoins(query, scopes, context, checkBuilder, nestedReason);
}

function checkComposedStep(join: Step, checker: CheckerAdapter, checkBuilder: (builder: CallExpression) => void): void {
  if (join.name === 'union' || join.name === 'unionAll') {
    for (const branch of join.call.arguments) composedBuilders(branch, checker).forEach(checkBuilder);
    return;
  }
  if (join.name !== 'joinRaw' && joins.test(join.name))
    composedBuilders(join.call.arguments[0], checker).forEach(checkBuilder);
}

function reportJoins(
  query: KnexQuery,
  scopes: Readonly<Record<string, ScopePolicy>>,
  context: SecurityRuleContext,
  checkBuilder: (builder: CallExpression) => void,
  nestedReason: string | undefined,
) {
  const widened = query.steps.some((step) => widensScope(step) || step.name === 'joinRaw');
  let joinSchema: SelectedSchema;
  for (const join of query.steps) {
    if (join.name === 'withSchema') joinSchema = selectedSchema(join, context.checker);
    checkComposedStep(join, context.checker, checkBuilder);
    if (!joins.test(join.name)) continue;
    const schema = join.name === 'joinRaw' ? undefined : joinSchema;
    for (const target of directlyJoinedTables(join, context.checker)) {
      reportJoinedTarget(query, target, { join, schema, widened, scopes, nestedReason }, context);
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
    nestedReason,
  }: {
    join: Step;
    schema: SelectedSchema;
    widened: boolean;
    scopes: Readonly<Record<string, ScopePolicy>>;
    nestedReason: string | undefined;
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
      contextual ? 'Review raw, composed, or scope-dependent join conditions and schemas separately.' : nestedReason,
    );
  }
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
