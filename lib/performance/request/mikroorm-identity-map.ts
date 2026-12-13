// mikroorm-missing-identity-map-bypass: a MikroORM EntityManager read whose entities are only
// returned or serialized, so registering them in the identity map for change tracking is wasted.
// Modeled on mongoose-missing-lean; any sign that the entities are changed or persisted keeps it quiet.
import { ts } from '../../shared/analysis/compiler.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import { declaredMikroOrmManager } from '../orm/orm-owners.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import { isRequestHandler } from './request-handlers.js';
import {
  initializedVariable,
  isJsonSerializationCall,
  isResponseBodyAssignment,
  isSafeMemberUse,
  isSafeTruthinessCheck,
} from './read-result-uses.js';
import type {
  BindingElement,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'mikroorm-missing-identity-map-bypass';
// The argument index of the options object for each EntityManager read.
const OPTIONS_INDEX_BY_METHOD = new Map([
  ['find', 2],
  ['findAll', 1],
  ['findAndCount', 2],
]);
const MIKRO_ORM_PACKAGES = [
  '@mikro-orm/core',
  '@mikro-orm/knex',
  '@mikro-orm/sql',
  '@mikro-orm/postgresql',
  '@mikro-orm/mysql',
  '@mikro-orm/mariadb',
  '@mikro-orm/sqlite',
  '@mikro-orm/better-sqlite',
  '@mikro-orm/libsql',
  '@mikro-orm/mssql',
  '@mikro-orm/mongodb',
];
const ENTITY_MANAGER_TYPES = ['EntityManager', 'SqlEntityManager', 'MongoEntityManager'];
const BYPASS_OPTION = 'disableIdentityMap';
// Population and locking can affect managed entities. An explicit bypass setting is a choice.
const TRACKING_OPTIONS = new Set(['populate', 'lockMode', BYPASS_OPTION]);

type ReadOnlyUse = 'return' | 'serialize';

function isEntityManager(receiver: Expression, context: PerformanceRuleContext): boolean {
  return (
    context.isPackageType(receiver, MIKRO_ORM_PACKAGES, ENTITY_MANAGER_TYPES) ||
    declaredMikroOrmManager(receiver, context.checker)
  );
}

// No options, or an object literal without spreads, computed keys or an option that needs tracking.
function canBypassIdentityMap(options: Expression | undefined): boolean {
  if (!options) return true;
  const literal = ts.skipOuterExpressions(options);
  if (!ts.isObjectLiteralExpression(literal)) return false;
  return literal.properties.every((property) => {
    if (ts.isSpreadAssignment(property)) return false;
    const name = staticPropertyName(property.name);
    // A managed refresh affects existing entities, unlike a detached read.
    if (name === 'refresh') {
      return (
        ts.isPropertyAssignment(property) &&
        ts.skipOuterExpressions(property.initializer).kind === ts.SyntaxKind.FalseKeyword
      );
    }
    return name !== undefined && !TRACKING_OPTIONS.has(name);
  });
}

function returnsFromHandler(returned: Node): boolean {
  const owner = ts.isArrowFunction(returned.parent) ? returned.parent : ts.findAncestor(returned, ts.isFunctionLike);
  return !!owner && isRequestHandler(owner);
}

function isSerializedExpression(node: Expression): boolean {
  let current = outsideWrappers(node);
  while (current.parent) {
    const parent = current.parent;
    if (isJsonSerializationCall(parent, current) || isResponseBodyAssignment(parent, current)) return true;
    if (
      (ts.isPropertyAssignment(parent) && parent.initializer === current) ||
      (ts.isShorthandPropertyAssignment(parent) && parent.name === current) ||
      ts.isSpreadAssignment(parent) ||
      ts.isSpreadElement(parent)
    ) {
      current = outsideWrappers(parent.parent);
      continue;
    }
    if (ts.isArrayLiteralExpression(parent)) {
      current = outsideWrappers(parent);
      continue;
    }
    // A literal the request handler returns is the response body, so the entities it holds are serialized.
    if (
      (ts.isReturnStatement(parent) && parent.expression === current) ||
      (ts.isArrowFunction(parent) && parent.body === current)
    ) {
      return returnsFromHandler(current);
    }
    return false;
  }
  return false;
}

function directUse(outer: Expression): ReadOnlyUse | undefined {
  const parent = outer.parent;
  if (
    (ts.isReturnStatement(parent) && parent.expression === outer) ||
    (ts.isArrowFunction(parent) && parent.body === outer)
  )
    return 'return';
  if (isSerializedExpression(outer)) return 'serialize';
}

function memberChainEnd(access: PropertyAccessExpression | ElementAccessExpression): Expression {
  let end = outsideWrappers(access);
  while (
    (ts.isPropertyAccessExpression(end.parent) || ts.isElementAccessExpression(end.parent)) &&
    end.parent.expression === end
  )
    end = outsideWrappers(end.parent);
  return end;
}

// `orders[0]` (or a member of it, however deep) written or deleted, stored in another variable,
// assigned elsewhere, passed to a call or placed in a literal: the entity is changed or escapes where
// its later changes and flushes go unseen.
function exposesEntity(access: Node): boolean {
  if (!ts.isElementAccessExpression(access)) return false;
  const end = memberChainEnd(access);
  const holder = end.parent;
  return (
    ts.isAssignmentTarget(end) ||
    ts.isDeleteExpression(holder) ||
    (ts.isVariableDeclaration(holder) && holder.initializer === end) ||
    (ts.isBinaryExpression(holder) && holder.right === end) ||
    (ts.isCallExpression(holder) && !isJsonSerializationCall(holder, end)) ||
    ts.isNewExpression(holder) ||
    ts.isPropertyAssignment(holder) ||
    ts.isArrayLiteralExpression(holder) ||
    ts.isSpreadElement(holder) ||
    ts.isSpreadAssignment(holder)
  );
}

function transformedResultUse(
  call: CallExpression,
  context: PerformanceRuleContext,
  visited: Set<Node>,
): ReadOnlyUse | undefined {
  const mappedOuter = outsideWrappers(call);
  const direct = directUse(mappedOuter);
  if (direct === 'return') return returnsFromHandler(mappedOuter) ? 'return' : undefined;
  if (direct === 'serialize') return 'serialize';
  const nextDeclaration = initializedVariable(mappedOuter);
  if (!nextDeclaration || visited.has(nextDeclaration)) return;
  visited.add(nextDeclaration);
  return variableUseForDeclaration(nextDeclaration, true, context, visited);
}

function safeMemberCallUse(
  member: PropertyAccessExpression | ElementAccessExpression,
  context: PerformanceRuleContext,
  visited: Set<Node>,
): { ok: boolean; use?: ReadOnlyUse } {
  if (
    !ts.isPropertyAccessExpression(member) ||
    !ts.isCallExpression(member.parent) ||
    member.parent.expression !== member
  ) {
    return { ok: true };
  }
  const mapped = transformedResultUse(member.parent, context, visited);
  if (ts.isVariableDeclaration(outsideWrappers(member.parent).parent) && !mapped) {
    return { ok: false };
  }
  return { ok: true, use: mapped };
}

// How a variable holding the result is used: only read, checked, returned or serialized, never
// assigned, passed on, or asked to run an entity method.
function variableUseForDeclaration(
  declaration: VariableDeclaration | BindingElement | ParameterDeclaration,
  isArrayRead: boolean,
  context: PerformanceRuleContext,
  visited: Set<Node>,
): ReadOnlyUse | undefined {
  let use: ReadOnlyUse | undefined;
  for (const reference of bindingUses(declaration, context.checker)) {
    const result = outsideWrappers(reference);
    const parent = result.parent;
    if (ts.isAssignmentTarget(result)) return;
    if (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
      parent.expression === result
    ) {
      if (exposesEntity(parent) || !isSafeMemberUse(parent, isArrayRead, context.checker, true)) return;
      if (isJsonSerializationCall(memberChainEnd(parent).parent, memberChainEnd(parent))) {
        use ??= 'serialize';
        continue;
      }
      const memberCall = safeMemberCallUse(parent, context, visited);
      if (!memberCall.ok) return;
      if (memberCall.use) use ??= memberCall.use;
      continue;
    }
    if (ts.isReturnStatement(parent) && parent.expression === result) {
      if (!returnsFromHandler(parent)) return;
      use = 'return';
      continue;
    }
    if (isSerializedExpression(result)) {
      use ??= 'serialize';
      continue;
    }
    if (!isSafeTruthinessCheck(result, parent)) return;
  }
  return use;
}

function variableUse(
  outer: Expression,
  isArrayRead: boolean,
  context: PerformanceRuleContext,
): ReadOnlyUse | undefined {
  const declaration = initializedVariable(outer);
  if (!declaration) return;
  return variableUseForDeclaration(declaration, isArrayRead, context, new Set([declaration]));
}

function destructuredFindAndCountRows(outer: Expression): BindingElement | undefined {
  const declaration = outer.parent;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== outer ||
    !ts.isArrayBindingPattern(declaration.name)
  ) {
    return;
  }
  const first = declaration.name.elements[0];
  if (!first || !ts.isBindingElement(first) || first.dotDotDotToken || !ts.isIdentifier(first.name)) return;
  return first;
}

function awaitedResult(call: CallExpression): Expression {
  let outer: Expression = call;
  while (ts.isAwaitExpression(outer.parent) || ts.isParenthesizedExpression(outer.parent)) outer = outer.parent;
  return outer;
}

// The rows a stored `[rows, count]` tuple yields when a later declaration destructures it: `const [rows] = page`.
function destructuredStoredRows(
  declaration: VariableDeclaration,
  context: PerformanceRuleContext,
): ReadOnlyUse | undefined {
  for (const use of bindingUses(declaration, context.checker)) {
    const result = outsideWrappers(use);
    const parent = result.parent;
    if (!ts.isVariableDeclaration(parent) || parent.initializer !== result || !ts.isArrayBindingPattern(parent.name)) {
      continue;
    }
    const [first] = parent.name.elements;
    if (!first || !ts.isBindingElement(first) || first.dotDotDotToken || !ts.isIdentifier(first.name)) continue;
    const rowsUse = variableUseForDeclaration(first, true, context, new Set([first]));
    if (rowsUse) return rowsUse;
  }
}

// The `[rows, count]` tuple a `findAndCount` read returns: its rows binding when it is destructured,
// otherwise the stored tuple whose entity rows still reach the response.
function findAndCountUse(outer: Expression, context: PerformanceRuleContext): ReadOnlyUse | undefined {
  const rows = destructuredFindAndCountRows(outer);
  if (rows) return variableUseForDeclaration(rows, true, context, new Set([rows]));
  const declaration = initializedVariable(outer);
  if (!declaration) return;
  return (
    destructuredStoredRows(declaration, context) ??
    variableUseForDeclaration(declaration, true, context, new Set([declaration]))
  );
}

// `em.find(...).then((rows) => res.json(rows))`: the callback receives the read result, so its uses are
// the read's uses.
function promiseCallbackUse(outer: Expression, context: PerformanceRuleContext): ReadOnlyUse | undefined {
  const access = outer.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== outer || access.name.text !== 'then') return;
  const call = access.parent;
  if (!ts.isCallExpression(call) || call.expression !== access) return;
  const [argument] = call.arguments;
  const callback = argument && ts.skipOuterExpressions(argument);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const [parameter] = callback.parameters;
  if (!parameter || !ts.isIdentifier(parameter.name)) return;
  return variableUseForDeclaration(parameter, true, context, new Set([parameter]));
}

// An inline member read of the result: `res.json((await em.find(...))[0])`, a `.map` projection, or a
// member chain the response serializes.
function memberUse(outer: Expression, context: PerformanceRuleContext): ReadOnlyUse | undefined {
  const access = outer.parent;
  if (
    !access ||
    (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
    access.expression !== outer ||
    !isSafeMemberUse(access, true, context.checker, true)
  ) {
    return;
  }
  const direct = directUse(access);
  if (direct === 'return') return returnsFromHandler(access) ? 'return' : undefined;
  if (direct) return direct;
  const memberCall = safeMemberCallUse(access, context, new Set());
  return memberCall.ok ? memberCall.use : undefined;
}

function readUseKind(outer: Expression, method: string, context: PerformanceRuleContext): ReadOnlyUse | undefined {
  const direct = directUse(outer);
  if (direct === 'return') return returnsFromHandler(outer) ? 'return' : undefined;
  if (direct) return direct;
  if (method === 'findAndCount') return findAndCountUse(outer, context);
  const storedUse = variableUse(outer, true, context);
  if (storedUse) return storedUse;
  return promiseCallbackUse(outer, context) ?? memberUse(outer, context);
}

function checkMikroOrmIdentityMap(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  const optionsIndex = OPTIONS_INDEX_BY_METHOD.get(method);
  if (optionsIndex === undefined || call.arguments.length > optionsIndex + 1) return;
  if (!canBypassIdentityMap(call.arguments[optionsIndex])) return;
  if (!isEntityManager(callee.expression, context)) return;
  const use = readUseKind(awaitedResult(call), method, context);
  if (!use) return;
  context.report(
    call,
    RULE_ID,
    `MikroORM \`em.${method}()\` result is only returned or serialized, yet every entity it loads is registered in the identity map and tracked for changes. Pass \`${BYPASS_OPTION}: true\` in the options for a read-only result.`,
  );
}

export { checkMikroOrmIdentityMap };
