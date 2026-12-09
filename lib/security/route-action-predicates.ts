import path from 'node:path';
import { ts } from '../performance/engine/compiler.js';
import {
  isUnshadowedGlobal,
  outermostExpression,
  staticFalsy,
  staticMemberName,
  staticNullish,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { identifierReceiver } from '../performance/query-loops/library-transactions.js';
import { containsMatchingNode } from '../performance/request/phase5-ast.js';
import { actionFunction, isKnexBuilder, KNEX_FILTERS, resolveRouteValue } from './route-action-values.js';
import type {
  BreakStatement,
  CallExpression,
  ContinueStatement,
  DoStatement,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  SwitchStatement,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import type { ActionFunction } from './route-action-values.js';

// A call or receiver with one of these names is taken as an auth, session or signature check.
const AUTH_NAME = /auth|session|user|login|permission|guard|protect|verify|signature|constructEvent|^require|^ensure/i;
const LOCAL_AUTH_GUARD =
  /^(?:auth|authenticate|authorize|(?:require|ensure|assert|check|verify|authenticate|authorize)(?:Current)?(?:User|UserId|Session|Auth|Authorization|Permission|Permissions|Signature))$/i;
const LOCALS_AUTH_NAME = /user|session|auth/i;
// Unambiguous ORM and driver write methods (Mongoose, MongoDB, Prisma bulk, Kysely).
const NAMED_WRITE_METHODS = new Set([
  'updateMany',
  'deleteMany',
  'updateOne',
  'deleteOne',
  'replaceOne',
  'findByIdAndUpdate',
  'findByIdAndDelete',
  'findOneAndUpdate',
  'findOneAndDelete',
  'findOneAndReplace',
  'updateTable',
  'deleteFrom',
]);
// Writes that need a `where` object to tell them apart from `Map#delete` and the like (Prisma, Sequelize).
const WHERE_WRITE_METHODS = new Set(['update', 'delete', 'upsert', 'destroy']);
// `db.update(table).set(...)` (Drizzle) and `knex('t').where(...).del()`.
const CHAINED_WRITE_METHODS = new Set(['update', 'delete', 'del']);
const DRIZZLE_CHAIN_NEXT = new Set(['set', 'where', 'returning']);

type LocalParameters = ReadonlySet<ParameterDeclaration> | undefined;

function callName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)
    ? staticMemberName(callee)
    : undefined;
}

function hasWhereObject(call: CallExpression): boolean {
  return call.arguments.some((argument) => {
    const value = ts.skipOuterExpressions(argument);
    return (
      ts.isObjectLiteralExpression(value) &&
      value.properties.some((property) => staticPropertyName(property.name) === 'where')
    );
  });
}

function isChainedWrite(call: CallExpression, method: string, checker: CheckerAdapter): boolean {
  if (!CHAINED_WRITE_METHODS.has(method)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (ts.isCallExpression(receiver) && KNEX_FILTERS.has(callName(receiver) ?? '')) return true;
  if (method === 'delete' || method === 'del') {
    const builder = resolveRouteValue(receiver, checker, false);
    if (ts.isCallExpression(builder) && isKnexBuilder(builder, checker)) return true;
  }
  const next = call.parent;
  return (
    method !== 'del' &&
    call.arguments.length === 1 &&
    (ts.isPropertyAccessExpression(next) || ts.isElementAccessExpression(next)) &&
    next.expression === call &&
    DRIZZLE_CHAIN_NEXT.has(staticMemberName(next) ?? '')
  );
}

function isDataWrite(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee);
  if (!method) return false;
  if (NAMED_WRITE_METHODS.has(method)) return true;
  if (WHERE_WRITE_METHODS.has(method) && hasWhereObject(call)) return true;
  return isChainedWrite(call, method, checker);
}

function isActionLocalsBinding(declaration: Node | undefined, action: ActionFunction): boolean {
  let current = declaration;
  while (current && ts.isBindingElement(current)) current = current.parent.parent;
  return Boolean(current && ts.isParameter(current) && current.parent === action);
}

function isLocalsRootIdentifier(
  identifier: Identifier,
  declaration: Node | undefined,
  action: ActionFunction,
): boolean {
  if (identifier.text === 'locals') return true;
  return Boolean(
    declaration &&
    ts.isBindingElement(declaration) &&
    isActionLocalsBinding(declaration, action) &&
    (declaration.propertyName ?? declaration.name).getText() === 'locals',
  );
}

function isImmutableVariable(declaration: Node): declaration is VariableDeclaration {
  return (
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer !== undefined &&
    ts.isVariableDeclarationList(declaration.parent) &&
    (declaration.parent.flags & ts.NodeFlags.Const) !== 0
  );
}

const MAX_LOCALS_ALIAS_DEPTH = 16;

function nextLocalsAlias(
  declaration: Node,
  sawLocalsMember: boolean,
): { expr: Expression; sawLocalsMember: boolean } | undefined {
  if (isImmutableVariable(declaration) && declaration.initializer) {
    return { expr: declaration.initializer, sawLocalsMember };
  }
  if (
    !ts.isBindingElement(declaration) ||
    !ts.isObjectBindingPattern(declaration.parent) ||
    !isImmutableVariable(declaration.parent.parent)
  ) {
    return undefined;
  }
  const varDecl = declaration.parent.parent;
  const propName = declaration.propertyName ?? declaration.name;
  const key =
    !ts.isObjectBindingPattern(propName) && !ts.isArrayBindingPattern(propName)
      ? staticPropertyName(propName)
      : undefined;
  if (!varDecl.initializer || (!sawLocalsMember && key !== 'locals')) return undefined;
  return { expr: varDecl.initializer, sawLocalsMember: sawLocalsMember || key === 'locals' };
}

function chainMentionsLocals(
  expression: Expression,
  checker: CheckerAdapter,
  trusted: LocalParameters,
  action: ActionFunction,
  noteBudget?: () => void,
): boolean {
  const seen = new Set<Node>();
  let currentExpr: Expression = expression;
  let sawLocalsMember = false;
  let steps = 0;
  while (true) {
    let current: Expression = ts.skipOuterExpressions(currentExpr);
    while (
      ts.isPropertyAccessExpression(current) ||
      ts.isElementAccessExpression(current) ||
      ts.isCallExpression(current)
    ) {
      if (!ts.isCallExpression(current) && staticMemberName(current) === 'locals') sawLocalsMember = true;
      current = ts.skipOuterExpressions(current.expression);
    }
    if (!ts.isIdentifier(current)) return false;
    const declaration = checker.getSymbolAtLocation(current)?.valueDeclaration;
    if (!declaration) return !trusted && current.text === 'locals';
    if (trusted && ts.isParameter(declaration) && trusted.has(declaration)) return true;
    if (isActionLocalsBinding(declaration, action)) {
      return sawLocalsMember || isLocalsRootIdentifier(current, declaration, action);
    }
    if (seen.has(declaration)) return false;
    seen.add(declaration);
    const next = nextLocalsAlias(declaration, sawLocalsMember);
    if (!next) return false;
    if (steps >= MAX_LOCALS_ALIAS_DEPTH) {
      noteBudget?.();
      return false;
    }
    steps++;
    currentExpr = next.expr;
    sawLocalsMember = next.sawLocalsMember;
  }
}

function destructuresLocals(
  holder: Node,
  checker: CheckerAdapter,
  trusted: LocalParameters,
  action: ActionFunction,
  noteBudget?: () => void,
): boolean {
  if (ts.isBindingElement(holder)) {
    if ((holder.propertyName ?? holder.name).getText() !== 'locals') return false;
    return (
      (trusted !== undefined && ts.isParameter(holder.parent.parent) && trusted.has(holder.parent.parent)) ||
      isActionLocalsBinding(holder, action)
    );
  }
  if (ts.isParameter(holder)) return trusted?.has(holder) ?? false;
  return (
    ts.isVariableDeclaration(holder) &&
    holder.initializer !== undefined &&
    chainMentionsLocals(holder.initializer, checker, trusted, action, noteBudget)
  );
}

function isMemberWriteTarget(node: Node): boolean {
  let target = outermostExpression(node);
  while (
    (ts.isPropertyAccessExpression(target.parent) || ts.isElementAccessExpression(target.parent)) &&
    target.parent.expression === target
  ) {
    target = outermostExpression(target.parent);
  }
  return ts.isAssignmentTarget(target) || ts.isDeleteExpression(target.parent);
}

// `locals.user`, `locals['user']`, `event.locals.session`, `locals.pb.authStore`, or a destructured
// `user` from `locals`.
function isLocalsAuthRead(
  node: Node,
  checker: CheckerAdapter,
  trusted: LocalParameters,
  action: ActionFunction,
  noteBudget?: () => void,
): boolean {
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    const member = staticMemberName(node);
    return Boolean(
      member &&
      LOCALS_AUTH_NAME.test(member) &&
      chainMentionsLocals(node.expression, checker, trusted, action, noteBudget) &&
      !isMemberWriteTarget(node),
    );
  }
  if (!ts.isBindingElement(node) || !ts.isObjectBindingPattern(node.parent)) return false;
  const ownName = node.propertyName ?? node.name;
  return (
    destructuresLocals(node.parent.parent, checker, trusted, action, noteBudget) &&
    !ts.isObjectBindingPattern(ownName) &&
    !ts.isArrayBindingPattern(ownName) &&
    LOCALS_AUTH_NAME.test(ownName.getText())
  );
}

function isAuthCall(call: CallExpression): boolean {
  const name = callName(call);
  if (name === 'require') return false;
  const receiver = identifierReceiver(call)?.text;
  return Boolean((name && AUTH_NAME.test(name)) || (receiver && AUTH_NAME.test(receiver)));
}

function isAwaited(call: CallExpression): boolean {
  let outer: Node = call;
  while (outer.parent && unwrapExpression(outer.parent) === call) outer = outer.parent;
  return Boolean(outer.parent && ts.isAwaitExpression(outer.parent));
}

function shortCircuits(operator: number): boolean {
  return (
    operator === ts.SyntaxKind.AmpersandAmpersandToken ||
    operator === ts.SyntaxKind.BarBarToken ||
    operator === ts.SyntaxKind.QuestionQuestionToken
  );
}

function isLogicalAssignment(operator: number): boolean {
  return (
    operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken ||
    operator === ts.SyntaxKind.BarBarEqualsToken ||
    operator === ts.SyntaxKind.QuestionQuestionEqualsToken
  );
}

function isAuthIdentifierNode(node: Node): boolean {
  return containsMatchingNode(node, (child) => ts.isIdentifier(child) && LOCALS_AUTH_NAME.test(child.text));
}

function isNullishCheck(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  const lhs = ts.skipOuterExpressions(left);
  const rhs = ts.skipOuterExpressions(right);
  if (staticNullish(rhs, checker) && isAuthIdentifierNode(lhs)) return true;
  if (staticNullish(lhs, checker) && isAuthIdentifierNode(rhs)) return true;
  if (
    ts.isTypeOfExpression(lhs) &&
    ts.isStringLiteral(rhs) &&
    rhs.text === 'undefined' &&
    isAuthIdentifierNode(lhs.expression)
  )
    return true;
  return (
    ts.isTypeOfExpression(rhs) &&
    ts.isStringLiteral(lhs) &&
    lhs.text === 'undefined' &&
    isAuthIdentifierNode(rhs.expression)
  );
}

function rejectsMissingCredential(expression: Expression, checker: CheckerAdapter): boolean {
  const current = ts.skipOuterExpressions(expression);
  if (ts.isPrefixUnaryExpression(current) && current.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = ts.skipOuterExpressions(current.operand);
    if (ts.isPrefixUnaryExpression(operand) && operand.operator === ts.SyntaxKind.ExclamationToken) return false;
    return isAuthIdentifierNode(operand);
  }
  if (!ts.isBinaryExpression(current)) return false;
  const operator = current.operatorToken.kind;
  if (operator === ts.SyntaxKind.BarBarToken) {
    return rejectsMissingCredential(current.left, checker) || rejectsMissingCredential(current.right, checker);
  }
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken) {
    return isNullishCheck(current.left, current.right, checker);
  }
  return false;
}

function declaresFailureBranch(handler: ActionFunction, checker: CheckerAdapter): boolean {
  const body = handler.body;
  const first = body && ts.isBlock(body) ? body.statements[0] : undefined;
  if (!first || !ts.isIfStatement(first) || staticFalsy(first.expression, checker)) return false;
  if (!rejectsMissingCredential(first.expression, checker)) return false;
  const failure = first.thenStatement;
  return (
    ts.isThrowStatement(failure) ||
    (ts.isBlock(failure) && failure.statements.length === 1 && ts.isThrowStatement(failure.statements[0]))
  );
}

// A jump only skips this branch's throw when it leaves the branch itself. A `break` or `continue`
// that targets a loop, switch or label inside the branch falls through to the throw instead.
function jumpBypassesBranch(jump: BreakStatement | ContinueStatement, branch: Node): boolean {
  const target = resolveJumpTarget(jump);
  return !target || !isDescendantOf(target, branch);
}

function bypassesBranch(node: Node, branch: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isReturnStatement(node)) return true;
  if (ts.isBreakStatement(node) || ts.isContinueStatement(node)) return jumpBypassesBranch(node, branch);
  let found = false;
  node.forEachChild((child) => {
    if (!found && bypassesBranch(child, branch)) found = true;
  });
  return found;
}

// A switch rejects every path only when it has a default and each clause it can enter reaches a
// throw before a jump leaves the switch. Fall-through continues into the later clauses.
function switchEntryRejects(node: SwitchStatement, entry: number): boolean {
  const clauses = node.caseBlock.clauses;
  for (let index = entry; index < clauses.length; index++) {
    for (const statement of clauses[index].statements) {
      if (isThrowBranch(statement)) return true;
      if (bypassesBranch(statement, node)) return false;
    }
  }
  return false;
}

function switchRejectsEveryPath(node: SwitchStatement): boolean {
  const clauses = node.caseBlock.clauses;
  return clauses.some(ts.isDefaultClause) && clauses.every((_clause, entry) => switchEntryRejects(node, entry));
}

function isThrowBranch(node: Node | undefined): boolean {
  if (!node) return false;
  if (ts.isThrowStatement(node)) return true;
  if (ts.isBlock(node)) {
    for (const statement of node.statements) {
      if (isThrowBranch(statement)) return true;
      if (bypassesBranch(statement, node)) return false;
    }
    return false;
  }
  if (ts.isIfStatement(node)) return isThrowBranch(node.thenStatement) && isThrowBranch(node.elseStatement);
  if (ts.isSwitchStatement(node)) return switchRejectsEveryPath(node);
  if (ts.isTryStatement(node)) {
    // A `finally` that only cleans up lets the throw escape, but one that returns or jumps out
    // replaces it. A `catch` clause also decides whether the throw can leave the branch at all.
    if (node.finallyBlock && bypassesBranch(node.finallyBlock, node)) return false;
    if (!isThrowBranch(node.tryBlock)) return false;
    return node.catchClause ? isThrowBranch(node.catchClause.block) : true;
  }
  return false;
}

const BOOLEAN_AUTH_NAME = /^(?:is|has|can)(?=[A-Z_])/;

type DoLoopContext = {
  node: DoStatement;
  ownLabels: Set<string>;
  continuedToLoop: boolean;
  continueWithoutAuth: boolean;
  exitsLoop: boolean;
  exitsWithoutAuth: boolean;
};

function isBooleanAuthCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const helper = resolveRouteValue(call.expression, checker, false);
  if (actionFunction(helper) && declaresFailureBranch(helper, checker)) return false;
  const result = checker.getTypeAtLocation(call);
  const cases = result.isUnion() ? (result.types ?? []) : [result];
  if (cases.some((type) => (type.flags & ts.TypeFlags.BooleanLike) !== 0)) return true;
  const name = callName(call);
  if (!name || !BOOLEAN_AUTH_NAME.test(name)) return false;
  // The name fallback covers predicates the checker cannot classify: unresolved, `any` or `unknown`
  // results and thenables, where `BooleanLike` does not see through the promise. A resolved
  // synchronous non-Boolean result is ordinary evidence, so its name cannot make it Boolean-only.
  return cases.some(
    (type) => type.getProperty('then') !== undefined || (type.flags & (ts.TypeFlags.Unknown | ts.TypeFlags.Any)) !== 0,
  );
}

function collectOwnLabels(node: Node): Set<string> {
  const labels = new Set<string>();
  let current = node.parent;
  while (current && ts.isLabeledStatement(current)) {
    labels.add(current.label.text);
    current = current.parent;
  }
  return labels;
}

function isDescendantOf(node: Node, ancestor: Node): boolean {
  let current: Node | undefined = node.parent;
  while (current) {
    if (current === ancestor) return true;
    current = current.parent;
  }
  return false;
}

function resolveJumpTarget(jump: BreakStatement | ContinueStatement): Node | undefined {
  const label = jump.label?.text;
  let current: Node | undefined = jump.parent;
  while (current && !ts.isFunctionLike(current)) {
    if (label) {
      if (ts.isLabeledStatement(current) && current.label.text === label) return current;
    } else if (
      ts.isIterationStatement(current, false) ||
      (ts.isBreakStatement(jump) && ts.isSwitchStatement(current))
    ) {
      return current;
    }
    current = current.parent;
  }
  return undefined;
}

// A `continue` re-runs the do-loop condition; a `break` (or a jump out of a nested loop to a
// descendant of the do body) skips it. Track both so the condition guard is only credited when
// every path that reaches it has run it.
function recordDoLoopJump(
  jump: BreakStatement | ContinueStatement,
  activeDoLoops: readonly DoLoopContext[],
  authSeen: boolean,
): void {
  const target = resolveJumpTarget(jump);
  if (!target) return;
  const isContinue = ts.isContinueStatement(jump);
  for (const ctx of activeDoLoops) {
    const targetsThisDo =
      isContinue && (target === ctx.node || (ts.isLabeledStatement(target) && ctx.ownLabels.has(target.label.text)));
    if (targetsThisDo) {
      ctx.continuedToLoop = true;
      if (!authSeen) ctx.continueWithoutAuth = true;
      continue;
    }
    if (target === ctx.node || isDescendantOf(ctx.node, target)) {
      ctx.exitsLoop = true;
      if (!authSeen) ctx.exitsWithoutAuth = true;
    }
  }
}

const SVELTEKIT_PAGE_SERVER = /^\+page\.server\.[cm]?[jt]s$/;
// Route name words for routes that are public by design, or authenticate by a signature or token
// instead of a session.
const PUBLIC_ROUTE_WORDS = new Set([
  'webhook',
  'webhooks',
  'unsubscribe',
  'reset',
  'verify',
  'confirm',
  'callback',
  'login',
  'signin',
  'signup',
  'register',
  'join',
  'forgot',
  'invite',
  'oauth',
  'auth',
]);
// `sign-in`, `sign_up` and the like; a bare `sign` segment (document signing) is not public.
const SPLIT_SIGN_IN_UP = /^sign[-_.](?:in|up)$/;
const PUBLIC_COMPOUND_ROUTES = /^(?:forgot|reset)[-_.]password$/;

// Ignore public-looking parent directories and flat Remix route parents. Retain the conventional
// two-part webhook basename, where the suffix identifies the provider.
function isPublicRoute(fileName: string): boolean {
  const normalized = fileName.replaceAll('\\', '/');
  const base = path.posix.basename(normalized);
  const slug =
    SVELTEKIT_PAGE_SERVER.test(base) || /^route\.(?:[cm]?[jt]s|[jt]sx)$/.test(base)
      ? path.posix.basename(path.posix.dirname(normalized))
      : path.posix.basename(base, path.posix.extname(base));
  const parts = slug.toLowerCase().split('.');
  if (parts.length === 2 && (parts[0] === 'webhook' || parts[0] === 'webhooks')) return true;
  const leaf = parts.filter((part) => part !== '_index').at(-1) ?? '';
  return PUBLIC_ROUTE_WORDS.has(leaf) || SPLIT_SIGN_IN_UP.test(leaf) || PUBLIC_COMPOUND_ROUTES.test(leaf);
}

function isAssignmentOrDestructuringTarget(node: Node): boolean {
  let target: Node = outermostExpression(node);
  while (target.parent) {
    const parent = target.parent;
    if (ts.isArrayLiteralExpression(parent) || ts.isObjectLiteralExpression(parent)) {
      target = outermostExpression(parent);
    } else if ((ts.isSpreadElement(parent) || ts.isSpreadAssignment(parent)) && parent.expression === target) {
      target = parent;
    } else if (ts.isShorthandPropertyAssignment(parent) && parent.name === target) {
      target = parent;
    } else if (ts.isPropertyAssignment(parent) && parent.initializer === target) {
      target = parent;
    } else {
      break;
    }
  }
  if (ts.isAssignmentTarget(target)) return true;
  return Boolean(
    target.parent &&
    (ts.isForInStatement(target.parent) || ts.isForOfStatement(target.parent)) &&
    target.parent.initializer === target,
  );
}

const ARRAY_CALLBACK_METHODS = new Set([
  'forEach',
  'map',
  'flatMap',
  'filter',
  'some',
  'every',
  'find',
  'findIndex',
  'findLast',
  'findLastIndex',
  'reduce',
  'reduceRight',
]);

const PROMISE_CALLBACK_METHODS = new Set(['then', 'catch', 'finally']);

function hasArrayContract(receiver: Expression, checker: CheckerAdapter): boolean {
  const unwrapped = ts.skipOuterExpressions(receiver);
  if (ts.isArrayLiteralExpression(unwrapped)) return true;
  const type = checker.getTypeAtLocation(unwrapped);
  const cases = type.isUnion() ? (type.types ?? []) : [type];
  return cases.some((entry) => checker.isArrayType(entry) || checker.isTupleType?.(entry) === true);
}

function hasPromiseContract(receiver: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(ts.skipOuterExpressions(receiver));
  const cases = type.isUnion() ? (type.types ?? []) : [type];
  return cases.some((entry) => entry.getProperty('then') !== undefined);
}

function isOptionalCall(call: CallExpression): boolean {
  return (
    ts.isOptionalChain(call) ||
    call.questionDotToken !== undefined ||
    ts.isOptionalChain(ts.skipOuterExpressions(call.expression))
  );
}

function invokedCallbackIndexes(call: CallExpression, checker: CheckerAdapter): number[] | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) {
    const name = callName(call);
    if (name && ARRAY_CALLBACK_METHODS.has(name) && hasArrayContract(callee.expression, checker)) return [0];
    if (name && PROMISE_CALLBACK_METHODS.has(name) && hasPromiseContract(callee.expression, checker)) {
      return name === 'then' ? [0, 1] : [0];
    }
    if (
      name === 'from' &&
      ts.isIdentifier(callee.expression) &&
      callee.expression.text === 'Array' &&
      isUnshadowedGlobal(callee.expression, 'Array', checker)
    ) {
      return [1];
    }
    return undefined;
  }
  if (
    ts.isIdentifier(callee) &&
    callee.text === 'queueMicrotask' &&
    isUnshadowedGlobal(callee, 'queueMicrotask', checker)
  ) {
    return [0];
  }
  return undefined;
}

export {
  callName,
  chainMentionsLocals,
  collectOwnLabels,
  declaresFailureBranch,
  invokedCallbackIndexes,
  isAssignmentOrDestructuringTarget,
  isAuthCall,
  isAwaited,
  isBooleanAuthCall,
  isDataWrite,
  isLocalsAuthRead,
  isLogicalAssignment,
  isOptionalCall,
  isPublicRoute,
  isThrowBranch,
  LOCAL_AUTH_GUARD,
  recordDoLoopJump,
  shortCircuits,
  SVELTEKIT_PAGE_SERVER,
};
export type { DoLoopContext, LocalParameters };
