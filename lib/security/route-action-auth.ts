// server-action-missing-auth for file-routed form actions: Remix / React Router `action` exports and
// SvelteKit `actions` objects that update or delete data without any sign of an auth check.
import path from 'node:path';
import { ts } from '../performance/engine/compiler.js';
import {
  effectiveProperty,
  isUnshadowedGlobal,
  neverEvaluatesRight,
  outermostExpression,
  staticFalsy,
  staticMemberName,
  staticNullish,
  staticPropertyName,
  staticTruthy,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { identifierReceiver, transactionOpener } from '../performance/query-loops/library-transactions.js';
import { containsMatchingNode } from '../performance/request/phase5-ast.js';
import {
  actionFunction,
  forwardedExport,
  isKnexBuilder,
  KNEX_FILTERS,
  resolveRouteValue,
  routeExports,
  routeLocalsArgument,
} from './route-action-values.js';
import type {
  BindingElement,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  SourceFile,
  SwitchStatement,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../shared/types.js';

import type { ActionFunction } from './route-action-values.js';

const RULE_ID = 'server-action-missing-auth';
const REMIX_MODULE = /^(?:@remix-run\/.+|react-router|@react-router\/.+)$/;
const REMIX_ROUTE_PATH = /(?:^|[/\\])app[/\\]routes[/\\]/;
const SVELTEKIT_PAGE_SERVER = /^\+page\.server\.[cm]?[jt]s$/;
const SVELTEKIT_HOOKS = /^hooks\.server\.[cm]?[jt]s$/;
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
const SPLIT_SIGN_IN_UP = /sign[-_.](?:in|up)(?![a-z0-9])/i;
// A call or receiver with one of these names is taken as an auth, session or signature check.
const AUTH_NAME = /auth|session|user|login|permission|guard|protect|verify|signature|constructEvent|^require|^ensure/i;
const LOCAL_AUTH_GUARD =
  /^(?:auth|authenticate|authorize|(?:require|ensure|assert|check|verify|authenticate|authorize)(?:Current)?(?:User|UserId|Session|Auth|Authorization|Permission|Permissions|Signature))$/i;
const LOCALS_AUTH_NAME = /user|session|auth/i;
// Middleware exported by a React Router route runs before its action.
const ROUTE_MIDDLEWARE_EXPORTS = new Set(['middleware', 'unstable_middleware']);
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
const MESSAGE =
  'Route action updates or deletes data without an authentication or session check. A parent loader does not protect an action: check the session (for example `requireUser(request)` or `locals.user`) in the action itself.';
const MIDDLEWARE_REASON =
  'The route exports middleware that may authenticate requests before the action runs; check that it covers the write.';
const MAX_HELPER_DEPTH = 16;
const MAX_HELPER_VISITS = 64;
const HOOKS_REASON =
  'A SvelteKit `hooks.server` file may reject unauthenticated requests before this action runs; check that it covers this route.';

const hooksAuthByProgram = new WeakMap<ProgramAdapter, boolean>();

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

type LocalParameters = ReadonlySet<ParameterDeclaration> | undefined;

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

function chainMentionsLocals(
  expression: Expression,
  checker: CheckerAdapter,
  trusted: LocalParameters,
  action: ActionFunction,
): boolean {
  let current: Expression = ts.skipOuterExpressions(expression);
  let sawLocalsMember = false;
  while (
    ts.isPropertyAccessExpression(current) ||
    ts.isElementAccessExpression(current) ||
    ts.isCallExpression(current)
  ) {
    if (!ts.isCallExpression(current) && staticMemberName(current) === 'locals') sawLocalsMember = true;
    current = ts.skipOuterExpressions(current.expression);
  }
  if (!ts.isIdentifier(current)) return false;
  if (!trusted) return sawLocalsMember || current.text === 'locals';
  const declaration = checker.getSymbolAtLocation(current)?.valueDeclaration;
  if (declaration && ts.isParameter(declaration) && trusted.has(declaration)) return true;
  if (!isActionLocalsBinding(declaration, action)) return false;
  return sawLocalsMember || isLocalsRootIdentifier(current, declaration, action);
}

function destructuresLocals(
  holder: Node,
  checker: CheckerAdapter,
  trusted: LocalParameters,
  action: ActionFunction,
): boolean {
  if (ts.isBindingElement(holder)) {
    if ((holder.propertyName ?? holder.name).getText() !== 'locals') return false;
    return !trusted || isActionLocalsBinding(holder, action);
  }
  if (ts.isParameter(holder)) return trusted?.has(holder) ?? false;
  return (
    ts.isVariableDeclaration(holder) &&
    holder.initializer !== undefined &&
    chainMentionsLocals(holder.initializer, checker, trusted, action)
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
): boolean {
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    const member = staticMemberName(node);
    return Boolean(
      member &&
      LOCALS_AUTH_NAME.test(member) &&
      chainMentionsLocals(node.expression, checker, trusted, action) &&
      !isMemberWriteTarget(node),
    );
  }
  if (!ts.isBindingElement(node) || !ts.isObjectBindingPattern(node.parent)) return false;
  const ownName = node.propertyName ?? node.name;
  return (
    destructuresLocals(node.parent.parent, checker, trusted, action) &&
    !ts.isObjectBindingPattern(ownName) &&
    !ts.isArrayBindingPattern(ownName) &&
    LOCALS_AUTH_NAME.test(ownName.getText())
  );
}

function isAuthCall(call: CallExpression): boolean {
  const name = callName(call);
  if (name === 'require') return false;
  const receiver = identifierReceiver(call);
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

type KnownArgument = Expression | 'unknown' | undefined;

// Walk the executed expressions in order. Auth found solely on an optional path must not
// carry forward to unrelated writes. A resolved helper is visited where it is called.
function hasUnguardedWrite(action: ActionFunction, checker: CheckerAdapter): boolean {
  let authSeen = false;
  let unguarded = false;
  let returnedWithoutAuth = false;
  let continueWithoutAuth = false;
  const active = new Set<ActionFunction>();
  let helperVisits = 0;
  let trustedLocals: LocalParameters;
  let boundCallbacks = new Map<Node, ActionFunction>();

  function argumentAt(call: CallExpression | undefined, index: number): KnownArgument {
    if (!call || index < 0 || call.arguments.slice(0, index + 1).some(ts.isSpreadElement)) return 'unknown';
    return unwrapExpression(call.arguments[index]);
  }

  function visitDefault(initializer: Expression | undefined, actual: KnownArgument): void {
    if (!initializer) return;
    if (
      actual === undefined ||
      (actual !== 'unknown' && (ts.isVoidExpression(actual) || isUnshadowedGlobal(actual, 'undefined', checker)))
    ) {
      visit(initializer);
    } else if (
      actual === 'unknown' ||
      (!staticTruthy(actual, checker) && !staticFalsy(actual, checker) && !staticNullish(actual, checker))
    ) {
      visitBranch(initializer);
    }
  }

  function visitBinding(element: BindingElement, actual: KnownArgument): boolean {
    if (isLocalsAuthRead(element, checker, trustedLocals, action)) authSeen = true;
    if (element.propertyName) visit(element.propertyName);
    visitDefault(element.initializer, actual);
    return visit(element.name);
  }

  function inspectParameter(parameter: ParameterDeclaration, actual: KnownArgument): void {
    if (ts.isIdentifier(parameter.name) && parameter.name.text === 'this') return;
    visitDefault(parameter.initializer, actual);
    const binding = parameter.name;
    if (
      !ts.isObjectBindingPattern(binding) ||
      !actual ||
      actual === 'unknown' ||
      !ts.isObjectLiteralExpression(actual) ||
      actual.properties.some(
        (property) =>
          ts.isSpreadAssignment(property) ||
          ts.isGetAccessorDeclaration(property) ||
          (ts.isPropertyAssignment(property) && staticPropertyName(property.name) === '__proto__'),
      )
    ) {
      visit(binding);
      return;
    }
    for (const element of binding.elements) {
      const name = element.propertyName ?? (ts.isIdentifier(element.name) ? element.name : undefined);
      const key = staticPropertyName(name);
      const property = key === undefined ? 'unknown' : effectiveProperty(actual, key);
      let provided: KnownArgument = 'unknown';
      if (property === undefined && key !== undefined && !Object.hasOwn(Object.prototype, key)) provided = undefined;
      else if (property && property !== 'unknown') {
        if (ts.isPropertyAssignment(property)) provided = unwrapExpression(property.initializer);
        else if (ts.isShorthandPropertyAssignment(property)) provided = property.name;
      }
      visitBinding(element, provided);
    }
  }

  function inspectFunction(
    handler: ActionFunction,
    propagate: boolean,
    call?: CallExpression,
    preserveLocals = false,
  ): void {
    if (active.has(handler) || active.size >= MAX_HELPER_DEPTH || helperVisits >= MAX_HELPER_VISITS) return;
    helperVisits++;
    const before = authSeen;
    const previousReturn = returnedWithoutAuth;
    returnedWithoutAuth = false;
    active.add(handler);
    const previousLocals = trustedLocals;
    const previousCallbacks = boundCallbacks;
    const typeOnlyReceiver = handler.parameters[0]?.name.getText() === 'this';
    const argumentsByParameter = handler.parameters.map((parameter, index) =>
      parameter.dotDotDotToken ? 'unknown' : argumentAt(call, index - Number(typeOnlyReceiver)),
    );
    if (call) {
      boundCallbacks = new Map(previousCallbacks);
      handler.parameters.forEach((parameter, index) => {
        const actual = argumentsByParameter[index];
        if (!actual || actual === 'unknown') return;
        const callback = resolveRouteValue(actual, checker, false);
        if (actionFunction(callback)) boundCallbacks.set(parameter, callback);
      });
    }
    if (!preserveLocals) {
      trustedLocals = call
        ? new Set(
            handler.parameters.filter((_parameter, index) => {
              const actual = argumentsByParameter[index];
              if (!actual || actual === 'unknown') return false;
              return previousLocals
                ? ts.isIdentifier(actual) && chainMentionsLocals(actual, checker, previousLocals, action)
                : routeLocalsArgument(actual, action, checker);
            }),
          )
        : undefined;
    }
    handler.parameters.forEach((parameter, index) => inspectParameter(parameter, argumentsByParameter[index]));
    if (handler.body) visit(handler.body);
    active.delete(handler);
    trustedLocals = previousLocals;
    boundCallbacks = previousCallbacks;
    authSeen = propagate && !returnedWithoutAuth ? authSeen : before;
    returnedWithoutAuth = previousReturn;
  }

  function visitCall(call: CallExpression): void {
    visit(call.expression);
    call.arguments.forEach(visit);
    if (isDataWrite(call, checker)) {
      unguarded ||= !authSeen;
      return;
    }
    const opener = transactionOpener(call, checker);
    if (opener) {
      inspectFunction(opener.callback, isAwaited(call), undefined, true);
      return;
    }
    const resolvedSignature =
      callName(call) === '$transaction' ? checker.getResolvedSignature(call)?.declaration : undefined;
    const projectTransactionMethod =
      resolvedSignature &&
      actionFunction(resolvedSignature) &&
      resolvedSignature.body &&
      !resolvedSignature.getSourceFile().isDeclarationFile &&
      !/(?:^|[\\/])node_modules[\\/]/.test(resolvedSignature.getSourceFile().fileName)
        ? resolvedSignature
        : undefined;
    if (callName(call) === '$transaction' && !projectTransactionMethod) {
      const callback = call.arguments
        .map((argument) => resolveRouteValue(argument, checker, false))
        .find(actionFunction);
      if (callback) {
        inspectFunction(callback, isAwaited(call), undefined, true);
        return;
      }
    }
    const callee = ts.skipOuterExpressions(call.expression);
    const boundCallback = ts.isIdentifier(callee)
      ? boundCallbacks.get(symbolOf(callee, checker)?.valueDeclaration ?? callee)
      : undefined;
    const helper = boundCallback ?? projectTransactionMethod ?? resolveRouteValue(call.expression, checker, false);
    if (actionFunction(helper)) {
      if ('asteriskToken' in helper && helper.asteriskToken) return;
      const isAsync = Boolean(
        ts.getModifiers(helper)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword),
      );
      const required = !isAsync || isAwaited(call);
      inspectFunction(helper, required, call);
      authSeen ||= required && LOCAL_AUTH_GUARD.test(callName(call) ?? '') && declaresFailureBranch(helper, checker);
    } else {
      if (!isAuthCall(call)) return;
      const result = checker.getTypeAtLocation(call);
      const cases = result.isUnion() ? (result.types ?? []) : [result];
      authSeen ||=
        isAwaited(call) ||
        !cases.some((type) => (type.flags & ts.TypeFlags.Unknown) !== 0 || type.getProperty('then') !== undefined);
    }
  }

  function visitBranch(node: Node | undefined): { exits: boolean; checked: boolean } {
    const before = authSeen;
    const exits = node ? visit(node) : false;
    const checked = authSeen;
    authSeen = before;
    return { exits, checked };
  }

  function visitLoop(node: Node): boolean {
    const previousContinue = continueWithoutAuth;
    continueWithoutAuth = false;
    try {
      if (ts.isForStatement(node)) {
        if (node.initializer) visit(node.initializer);
        if (node.condition) visit(node.condition);
        const beforeBody = authSeen;
        const body = visitBranch(node.statement);
        const incrementorGuarded = !continueWithoutAuth && (body.exits || body.checked);
        if (node.incrementor) {
          if (incrementorGuarded) authSeen = true;
          visitBranch(node.incrementor);
          authSeen = beforeBody;
        }
        return true;
      }
      if (ts.isWhileStatement(node)) {
        visit(node.expression);
        visitBranch(node.statement);
        return true;
      }
      if (ts.isForInStatement(node) || ts.isForOfStatement(node)) {
        visit(node.expression);
        visitBranch(node.initializer);
        visitBranch(node.statement);
        return true;
      }
      if (ts.isDoStatement(node)) {
        if (
          containsMatchingNode(node.statement, (child) => ts.isBreakStatement(child) || ts.isContinueStatement(child))
        ) {
          visitBranch(node.statement);
          visitBranch(node.expression);
        } else if (!visit(node.statement)) {
          visit(node.expression);
        }
        return true;
      }
      return false;
    } finally {
      continueWithoutAuth = previousContinue;
    }
  }

  function visitSwitch(node: SwitchStatement): void {
    visit(node.expression);
    const before = authSeen;
    let allPathsChecked = node.caseBlock.clauses.some(ts.isDefaultClause);
    let canFallThrough = false;
    let fallThroughChecked = false;
    for (const clause of node.caseBlock.clauses) {
      const direct = ts.isCaseClause(clause) ? visitBranch(clause.expression) : { exits: false, checked: before };
      authSeen = canFallThrough ? direct.checked && fallThroughChecked : direct.checked;
      let exits = false;
      let breaksOut = false;
      let canJumpUnchecked = false;
      for (const statement of clause.statements) {
        if (ts.isBreakStatement(statement) || ts.isContinueStatement(statement)) {
          breaksOut = true;
          break;
        }
        if (
          !authSeen &&
          containsMatchingNode(statement, (jump) => ts.isBreakStatement(jump) || ts.isContinueStatement(jump))
        )
          canJumpUnchecked = true;
        exits = visit(statement);
        if (exits) break;
      }
      canFallThrough = !exits && !breaksOut;
      fallThroughChecked = authSeen;
      allPathsChecked &&= !canJumpUnchecked && (exits || authSeen);
      authSeen = before;
    }
    authSeen ||= allPathsChecked;
  }

  function visitBranches(node: Node): boolean | undefined {
    if (ts.isIfStatement(node)) {
      visit(node.expression);
      const yes = visitBranch(node.thenStatement);
      const no = visitBranch(node.elseStatement);
      authSeen = (yes.exits || yes.checked) && (no.exits || no.checked);
      return yes.exits && no.exits;
    }
    if (ts.isConditionalExpression(node)) {
      visit(node.condition);
      const yes = visitBranch(node.whenTrue);
      const no = visitBranch(node.whenFalse);
      authSeen = yes.checked && no.checked;
      return false;
    }
    if (ts.isBinaryExpression(node) && shortCircuits(node.operatorToken.kind)) {
      visit(node.left);
      if (neverEvaluatesRight(node, checker)) return false;
      const operator = node.operatorToken.kind;
      const required =
        (operator === ts.SyntaxKind.AmpersandAmpersandToken && staticTruthy(node.left, checker)) ||
        (operator === ts.SyntaxKind.BarBarToken && staticFalsy(node.left, checker)) ||
        (operator === ts.SyntaxKind.QuestionQuestionToken && staticNullish(node.left, checker));
      if (required) visit(node.right);
      else visitBranch(node.right);
      return false;
    }
    if (ts.isBinaryExpression(node)) {
      const operator = node.operatorToken.kind;
      if (
        operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken ||
        operator === ts.SyntaxKind.BarBarEqualsToken ||
        operator === ts.SyntaxKind.QuestionQuestionEqualsToken
      ) {
        visit(node.left);
        visitBranch(node.right);
        return false;
      }
    }
    if (visitLoop(node)) return false;
    if (ts.isSwitchStatement(node)) {
      visitSwitch(node);
      return false;
    }
    if (ts.isTryStatement(node)) {
      const previousReturned = returnedWithoutAuth;
      if (node.finallyBlock) returnedWithoutAuth = false;
      const attempt = visitBranch(node.tryBlock);
      const recovered = node.catchClause ? visitBranch(node.catchClause) : undefined;
      const checked = (attempt.exits || attempt.checked) && (!recovered || recovered.exits || recovered.checked);
      const tryOrCatchReturnedWithoutAuth = returnedWithoutAuth;
      if (node.finallyBlock) returnedWithoutAuth = previousReturned;
      // A finally block can also run after an exception before a guard in the try block.
      const finallyExits = node.finallyBlock ? visit(node.finallyBlock) : false;
      if (node.finallyBlock && tryOrCatchReturnedWithoutAuth && !authSeen) returnedWithoutAuth = true;
      authSeen ||= checked;
      return finallyExits || (attempt.exits && (!recovered || recovered.exits));
    }
  }

  function visit(node: Node): boolean {
    if (unguarded || ts.isFunctionLike(node)) return false;
    if (ts.isBindingElement(node)) return visitBinding(node, 'unknown');
    if (isLocalsAuthRead(node, checker, trustedLocals, action)) authSeen = true;
    if (ts.isContinueStatement(node)) {
      if (!authSeen) continueWithoutAuth = true;
      return true;
    }
    if (ts.isCallExpression(node)) {
      visitCall(node);
      return false;
    }

    if (ts.isBlock(node)) return node.statements.some(visit);
    if (ts.isCatchClause(node)) {
      visitBranch(node.variableDeclaration);
      return visit(node.block);
    }
    if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) {
      if (node.expression) visit(node.expression);
      if (ts.isReturnStatement(node) && !authSeen) returnedWithoutAuth = true;
      return true;
    }
    const branchesExit = visitBranches(node);
    if (branchesExit !== undefined) return branchesExit;
    ts.forEachChild(node, (child) => {
      visit(child);
    });
    return false;
  }

  inspectFunction(action, true);
  return unguarded;
}

function importsModule(sourceFile: SourceFile, pattern: RegExp): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      pattern.test(statement.moduleSpecifier.text),
  );
}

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
  return (
    PUBLIC_ROUTE_WORDS.has(leaf) ||
    SPLIT_SIGN_IN_UP.test(leaf) ||
    leaf
      .split(/[^a-z0-9]+/)
      .some((word) => word !== 'auth' && word !== 'webhook' && word !== 'webhooks' && PUBLIC_ROUTE_WORDS.has(word))
  );
}

function report(action: ActionFunction, anchor: Node, context: SecurityRuleContext, reason?: string): void {
  if (!hasUnguardedWrite(action, context.checker)) return;
  context.report(action.getSourceFile() === context.sourceFile ? action : anchor, RULE_ID, MESSAGE, reason);
}

function checkRemixAction(sourceFile: SourceFile, exports: Map<string, Node>, context: SecurityRuleContext): void {
  const isRemixRoute =
    importsModule(sourceFile, REMIX_MODULE) ||
    importsModule(sourceFile, /^\.\/\+types\//) ||
    REMIX_ROUTE_PATH.test(sourceFile.fileName);
  if (!isRemixRoute) return;
  const published = exports.get('action');
  const forwarded = published ? undefined : forwardedExport(sourceFile, 'action', context.checker);
  const value = published ?? forwarded?.value;
  if (!value) return;
  const action = resolveRouteValue(value, context.checker);
  if (!actionFunction(action)) return;
  const reason = [...ROUTE_MIDDLEWARE_EXPORTS].some(
    (name) => exports.has(name) || forwardedExport(sourceFile, name, context.checker) !== undefined,
  )
    ? MIDDLEWARE_REASON
    : undefined;
  report(action, forwarded?.anchor ?? value, context, reason);
}

// The TypeScript 7 program lists its project sources only through getToolingSourceFiles.
function sourceFilesOf(program: ProgramAdapter): readonly SourceFile[] {
  return program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
}

// Any `hooks.server` file that reads a session or redirects may gate every route.
function hooksMayGateRoutes(program: ProgramAdapter): boolean {
  let gated = hooksAuthByProgram.get(program);
  if (gated === undefined) {
    gated = sourceFilesOf(program).some(
      (file) => SVELTEKIT_HOOKS.test(path.basename(file.fileName)) && /auth|session|user|redirect/i.test(file.text),
    );
    hooksAuthByProgram.set(program, gated);
  }
  return gated;
}

function checkSvelteKitActions(sourceFile: SourceFile, exports: Map<string, Node>, context: SecurityRuleContext): void {
  if (!SVELTEKIT_PAGE_SERVER.test(path.basename(sourceFile.fileName))) return;
  const published = exports.get('actions');
  const forwarded = published ? undefined : forwardedExport(sourceFile, 'actions', context.checker);
  const value = published ?? forwarded?.value;
  if (!value) return;
  const actions = resolveRouteValue(value, context.checker);
  if (!ts.isObjectLiteralExpression(actions)) return;
  const reason = hooksMayGateRoutes(context.program) ? HOOKS_REASON : undefined;
  for (const property of actions.properties) {
    const written = ts.isPropertyAssignment(property)
      ? unwrapExpression(property.initializer)
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : property;
    const action = resolveRouteValue(written, context.checker);
    if (actionFunction(action)) report(action, forwarded?.anchor ?? value, context, reason);
  }
}

function checkRouteActions(sourceFile: SourceFile, context: SecurityRuleContext): void {
  if (!/\baction|\bexport\s*\*/.test(sourceFile.text) || isPublicRoute(sourceFile.fileName)) return;
  const exports = routeExports(sourceFile);
  checkRemixAction(sourceFile, exports, context);
  checkSvelteKitActions(sourceFile, exports, context);
}

export { checkRouteActions };
