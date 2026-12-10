import { ts } from '../../performance/engine/compiler.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { declaredInPackage, stringValue } from '../../performance/schema/ts-helpers.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const { plain, scalar, trustedValue } = scopeEvidence();
const ruleId = 'kysely-scope-unverified';
const packageNames = ['kysely'];
const selectBuilderTypes = ['SelectQueryBuilder'];
const executors = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);
// `'invoice'` or `'invoice as i'`: the table and its optional alias.
const joinedTableName = /^([a-z_]\w*)(?:\s+as\s+([a-z_]\w*))?$/i;
const joins = new Set([
  'crossJoin',
  'crossJoinLateral',
  'fullJoin',
  'innerJoin',
  'innerJoinLateral',
  'leftJoin',
  'leftJoinLateral',
  'rightJoin',
]);
const composedSources = new Set(['$if', 'except', 'exceptAll', 'intersect', 'intersectAll', 'union', 'unionAll']);
type PossibleScopeSource = (table: string | undefined) => boolean;

function simpleProjection(argument: Expression | undefined): boolean {
  const expression = plain(argument);
  if (!expression) return false;
  const columns = ts.isArrayLiteralExpression(expression) ? expression.elements : [expression];
  return columns.length > 0 && columns.every((column) => /^[\w]+(?:\.[\w]+)?$/.test(stringValue(column) ?? ''));
}

function readChain(receiver: Expression, checker: CheckerAdapter) {
  const predicates: CallExpression[] = [];
  const projections: CallExpression[] = [];
  const sources: (string | undefined)[] = [];
  const visited = new Set<Node>();
  let opaque = false;
  let current: Expression | undefined = plain(receiver);
  while (current && !visited.has(current)) {
    visited.add(current);
    if (ts.isIdentifier(current)) {
      const declaration: Node | undefined = checker.getSymbolAtLocation(current)?.valueDeclaration;
      if (!declaration || !ts.isVariableDeclaration(declaration)) break;
      if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) break;
      opaque = true;
      current = plain(declaration.initializer);
      continue;
    }
    if (!ts.isCallExpression(current) || !ts.isPropertyAccessExpression(current.expression)) break;
    const access = current.expression;
    if (!declaredInPackage(access, checker, packageNames)) break;
    const name = access.name.text;
    if (name === 'selectFrom') return { root: current, predicates, projections, sources, opaque };
    if (joins.has(name)) sources.push(joinedTableName.exec(stringValue(current.arguments[0]) ?? '')?.[1]);
    if (composedSources.has(name)) sources.push(undefined);
    if (name === 'where') predicates.push(current);
    else if (name === 'select' && current.arguments.length === 1) {
      if (!simpleProjection(current.arguments[0])) {
        projections.push(current);
        opaque = true;
      }
    } else if (name !== 'selectAll' || current.arguments.length) opaque = true;
    current = plain(access.expression);
  }
}

function isSelectBuilder(node: Expression, checker: CheckerAdapter): boolean {
  return typeFromPackage(checker.getTypeAtLocation(node), packageNames, selectBuilderTypes);
}

function visitReturns(body: Node, visit: (node: Node) => true | undefined): true | undefined {
  if (ts.isReturnStatement(body)) return body.expression && visit(body.expression);
  if (ts.isFunctionLike(body) || ts.isClassLike(body)) return;
  return ts.forEachChild(body, (child) => visitReturns(child, visit));
}

type QueryChain = NonNullable<ReturnType<typeof readChain>>;

function nestedReadMayReachScope(
  chain: QueryChain,
  checker: CheckerAdapter,
  isScopeSource: PossibleScopeSource,
): boolean {
  const visited = new Set<Node>();
  function readArguments(call: CallExpression): boolean {
    return call.arguments.some((argument) => visit(argument) === true);
  }
  function readNestedOperands(query: QueryChain): boolean {
    return query.predicates.some(readArguments) || query.projections.some(readArguments);
  }
  function visit(node: Node): true | undefined {
    if (visited.has(node)) return;
    visited.add(node);
    if (ts.isArrowFunction(node) || ts.isFunctionExpression(node))
      return ts.isBlock(node.body) ? visitReturns(node.body, visit) : visit(node.body);
    if (ts.isCallExpression(node) || ts.isIdentifier(node) || ts.isPropertyAccessExpression(node)) {
      const query = readChain(node, checker);
      if (query) {
        const table = joinedTableName.exec(stringValue(query.root.arguments[0]) ?? '')?.[1];
        if (query.root.arguments.length !== 1 || isScopeSource(table) || query.sources.some(isScopeSource)) return true;
        // Const aliases can move the builder's operands outside the current syntax tree.
        if (readNestedOperands(query)) return true;
      } else if (isSelectBuilder(node, checker)) return true;
    }
    return ts.forEachChild(node, visit);
  }
  return readNestedOperands(chain);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.kyselyScopes;
  const access = call.expression;
  const checker = context.checker;
  if (!scopes || !ts.isPropertyAccessExpression(access) || !executors.has(access.name.text)) return;
  if (!declaredInPackage(access, checker, packageNames)) return;
  const chain = readChain(access.expression, checker);
  const dynamicTableReason = 'Static table identity is needed to verify the Kysely row scope.';
  const complexQueryReason = 'Review Kysely query composition before relying on the configured row scope.';
  const message = 'This Kysely read has no verified predicate for the configured row scope.';
  if (!chain) {
    if (isSelectBuilder(access.expression, checker)) context.report(access.name, ruleId, message, dynamicTableReason);
    return;
  }

  const root =
    chain.root.arguments.length === 1 ? joinedTableName.exec(stringValue(chain.root.arguments[0]) ?? '') : null;
  const table = root?.[1];
  if (!table) {
    context.report(access.name, ruleId, message, dynamicTableReason);
    return;
  }
  const isScopeSource: PossibleScopeSource = (source) => source === undefined || Object.hasOwn(scopes, source);
  const nestedRead = () => nestedReadMayReachScope(chain, checker, isScopeSource);
  if (!Object.hasOwn(scopes, table)) {
    if (chain.sources.some(isScopeSource) || nestedRead())
      context.report(access.name, ruleId, message, complexQueryReason);
    return;
  }
  const scope = scopes[table];
  // An aliased table is referenced through its alias; the bare column also resolves to it.
  const scopeFields = new Set([scope.field, `${table}.${scope.field}`, `${root?.[2] ?? table}.${scope.field}`]);

  let opaque = chain.opaque || !context.strictNullChecks;
  let verified = false;
  for (const predicate of chain.predicates) {
    const [column, comparison, argument] = predicate.arguments;
    const field = stringValue(column);
    if (predicate.arguments.length === 3 && field && !scopeFields.has(field)) continue;
    const value = plain(argument);
    if (
      predicate.arguments.length !== 3 ||
      !field ||
      stringValue(comparison) !== '=' ||
      !value ||
      ts.isAsExpression(value) ||
      ts.isTypeAssertionExpression(value) ||
      !scalar(checker.getTypeAtLocation(value), false)
    ) {
      opaque = true;
      continue;
    }
    verified ||= scopeFields.has(field) && trustedValue(value, scope, checker);
  }
  if (verified && !opaque && !nestedRead()) return;
  context.report(access.name, ruleId, message, opaque || verified ? complexQueryReason : undefined);
}

const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
export { checks };
