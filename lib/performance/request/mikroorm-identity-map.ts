// mikroorm-missing-identity-map-bypass: a MikroORM EntityManager read whose entities are only
// returned or serialized, so registering them in the identity map for change tracking is wasted.
// Modeled on mongoose-missing-lean; any sign that the entities are changed or persisted keeps it quiet.
import { ts } from '../engine/compiler.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import { declaredMikroOrmManager } from '../orm/orm-owners.js';
import { isUnshadowedGlobal, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import { enclosingRequestHandler, isRequestHandler } from './request-handlers.js';
import {
  initializedVariable,
  isJsonSerializationCall,
  isSafeMemberUse,
  isSafeTruthinessCheck,
} from './read-result-uses.js';
import type {
  BindingElement,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Node,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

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
// Calls that change or persist entities through the unit of work.
const PERSISTENCE_CALLS = new Set([
  'flush',
  'persist',
  'persistAndFlush',
  'assign',
  'wrap',
  'merge',
  'remove',
  'removeAndFlush',
]);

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

function calledName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

// A built-in assign between fresh object literals with no getters or dynamic values cannot change an entity.
function assignsOnlyFreshObjects(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'assign') return false;
  if (!isUnshadowedGlobal(callee.expression, 'Object', checker)) return false;
  return (
    call.arguments.length > 0 &&
    call.arguments.every((argument) => {
      const object = ts.skipOuterExpressions(argument);
      return (
        ts.isObjectLiteralExpression(object) &&
        object.properties.every((property) => {
          if (!ts.isPropertyAssignment(property) || staticPropertyName(property.name) === undefined) return false;
          const value = ts.skipOuterExpressions(property.initializer);
          return (
            ts.isLiteralExpression(value) ||
            value.kind === ts.SyntaxKind.TrueKeyword ||
            value.kind === ts.SyntaxKind.FalseKeyword ||
            value.kind === ts.SyntaxKind.NullKeyword
          );
        })
      );
    })
  );
}

function isPersistenceCall(node: CallExpression, context: PerformanceRuleContext): boolean {
  const name = calledName(node);
  if (!name || !PERSISTENCE_CALLS.has(name)) return false;
  if (name === 'assign' && assignsOnlyFreshObjects(node, context.checker)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (name === 'wrap') {
    return context.isPackageType(node, MIKRO_ORM_PACKAGES, ['WrappedEntity']);
  }
  if (!ts.isPropertyAccessExpression(callee)) return false;
  if (isEntityManager(callee.expression, context)) return true;
  if (name === 'assign') {
    return (
      isUnshadowedGlobal(callee.expression, 'Object', context.checker) ||
      context.isPackageType(callee.expression, MIKRO_ORM_PACKAGES, ['WrappedEntity'])
    );
  }
  return false;
}

// The function holding the read flushes, persists, assigns or wraps something; the read may feed it.
function persistsNearby(call: CallExpression, context: PerformanceRuleContext): boolean {
  // A read in a callback still feeds a flush elsewhere in its request handler.
  const scope =
    enclosingRequestHandler(call) ?? ts.findAncestor(call.parent, ts.isFunctionLike) ?? call.getSourceFile();
  function visit(node: Node): boolean {
    if (ts.isCallExpression(node) && isPersistenceCall(node, context)) return true;
    return ts.forEachChild(node, visit) ?? false;
  }
  return visit(scope);
}

function returnsFromHandler(returned: Node): boolean {
  const owner = ts.isArrowFunction(returned.parent) ? returned.parent : ts.findAncestor(returned, ts.isFunctionLike);
  return !!owner && isRequestHandler(owner);
}

function isSerializedExpression(node: Expression): boolean {
  let current = outsideWrappers(node);
  while (current.parent) {
    const parent = current.parent;
    if (isJsonSerializationCall(parent, current)) return true;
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
  declaration: VariableDeclaration | BindingElement,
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

function readUseKind(outer: Expression, method: string, context: PerformanceRuleContext): ReadOnlyUse | undefined {
  const direct = directUse(outer);
  if (direct === 'return') return returnsFromHandler(outer) ? 'return' : undefined;
  if (direct) return direct;
  if (method === 'findAndCount') {
    const rowsBinding = destructuredFindAndCountRows(outer);
    return rowsBinding ? variableUseForDeclaration(rowsBinding, true, context, new Set([rowsBinding])) : undefined;
  }
  const storedUse = variableUse(outer, true, context);
  if (storedUse) return storedUse;
  if (
    !ts.isPropertyAccessExpression(outer.parent) ||
    outer.parent.expression !== outer ||
    !isSafeMemberUse(outer.parent, true, context.checker, true)
  ) {
    return undefined;
  }
  const memberCall = safeMemberCallUse(outer.parent, context, new Set());
  return memberCall.ok ? memberCall.use : undefined;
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
  if (!use || persistsNearby(call, context)) return;
  context.report(
    call,
    RULE_ID,
    `MikroORM \`em.${method}()\` result is only returned or serialized, yet every entity it loads is registered in the identity map and tracked for changes. Pass \`${BYPASS_OPTION}: true\` in the options for a read-only result.`,
  );
}

export { checkMikroOrmIdentityMap };
