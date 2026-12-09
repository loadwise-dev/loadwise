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
  staticNullish,
  staticPropertyName,
  staticTruthy,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { transactionOpener } from '../performance/query-loops/library-transactions.js';
import { containsMatchingNode } from '../performance/request/phase5-ast.js';
import {
  callName,
  chainMentionsLocals,
  collectOwnLabels,
  declaresFailureBranch,
  importsModule,
  isAuthCall,
  isAwaited,
  isBooleanAuthCall,
  isDataWrite,
  isLocalsAuthRead,
  isLogicalAssignment,
  isPublicRoute,
  LOCAL_AUTH_GUARD,
  recordDoLoopJump,
  shortCircuits,
  SVELTEKIT_PAGE_SERVER,
} from './route-action-predicates.js';
import {
  actionFunction,
  forwardedExport,
  resolveRouteValue,
  routeExports,
  routeLocalsArgument,
} from './route-action-values.js';
import type {
  BinaryExpression,
  BindingElement,
  BreakStatement,
  CallExpression,
  ContinueStatement,
  DoStatement,
  Expression,
  Node,
  ParameterDeclaration,
  SourceFile,
  SwitchStatement,
  TryStatement,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../shared/types.js';
import type { DoLoopContext, LocalParameters } from './route-action-predicates.js';
import type { ActionFunction } from './route-action-values.js';

const RULE_ID = 'server-action-missing-auth';
const REMIX_MODULE = /^(?:@remix-run\/.+|react-router|@react-router\/.+)$/;
const REMIX_ROUTE_PATH = /(?:^|[/\\])app[/\\]routes[/\\]/;
const SVELTEKIT_HOOKS = /^hooks\.server\.[cm]?[jt]s$/;
// Middleware exported by a React Router route runs before its action.
const ROUTE_MIDDLEWARE_EXPORTS = new Set(['middleware', 'unstable_middleware']);
const MESSAGE =
  'Route action updates or deletes data without an authentication or session check. A parent loader does not protect an action: check the session (for example `requireUser(request)` or `locals.user`) in the action itself.';
const MIDDLEWARE_REASON =
  'The route exports middleware that may authenticate requests before the action runs; check that it covers the write.';
const MAX_HELPER_DEPTH = 16;
const MAX_HELPER_VISITS = 64;
const HOOKS_REASON =
  'A SvelteKit `hooks.server` file may reject unauthenticated requests before this action runs; check that it covers this route.';

const hooksAuthByProgram = new WeakMap<ProgramAdapter, boolean>();

type KnownArgument = Expression | 'unknown' | undefined;

// Walk the executed expressions in order. Auth found solely on an optional path must not
// carry forward to unrelated writes. A resolved helper is visited where it is called.
function hasUnguardedWrite(action: ActionFunction, checker: CheckerAdapter): boolean {
  let authSeen = false;
  let unguarded = false;
  let returnedWithoutAuth = false;
  let continueWithoutAuth = false;
  let ignoreBooleanAuthCalls = false;
  let ignoreBooleanAuthReturns = false;
  const active = new Set<ActionFunction>();
  let helperVisits = 0;
  let trustedLocals: LocalParameters;
  let boundCallbacks = new Map<Node, ActionFunction>();
  const activeDoLoops: DoLoopContext[] = [];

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
      intersectCallbacks(visitBranch(initializer).callbacks);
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
    const previousIgnoreBooleanAuthCalls = ignoreBooleanAuthCalls;
    const previousIgnoreBooleanAuthReturns = ignoreBooleanAuthReturns;
    returnedWithoutAuth = false;
    ignoreBooleanAuthReturns = ignoreBooleanAuthCalls;
    ignoreBooleanAuthCalls = false;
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
    if (handler.body) visitWithIgnoredBooleanAuth(handler.body, ignoreBooleanAuthReturns && !ts.isBlock(handler.body));
    active.delete(handler);
    trustedLocals = previousLocals;
    if (call && propagate) retainCallbacks(previousCallbacks, boundCallbacks);
    boundCallbacks = previousCallbacks;
    authSeen = propagate && !returnedWithoutAuth ? authSeen : before;
    returnedWithoutAuth = previousReturn;
    ignoreBooleanAuthCalls = previousIgnoreBooleanAuthCalls;
    ignoreBooleanAuthReturns = previousIgnoreBooleanAuthReturns;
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
      if (ignoreBooleanAuthCalls && isBooleanAuthCall(call, checker)) return;
      const result = checker.getTypeAtLocation(call);
      const cases = result.isUnion() ? (result.types ?? []) : [result];
      authSeen ||=
        isAwaited(call) ||
        !cases.some((type) => (type.flags & ts.TypeFlags.Unknown) !== 0 || type.getProperty('then') !== undefined);
    }
  }

  function retainCallbacks(target: Map<Node, ActionFunction>, branch: Map<Node, ActionFunction>): void {
    for (const key of target.keys()) {
      if (!branch.has(key)) target.delete(key);
    }
  }

  function intersectCallbacks(branch: Map<Node, ActionFunction>): void {
    retainCallbacks(boundCallbacks, branch);
  }

  function invalidateBoundCallback(node: Node): void {
    if (boundCallbacks.size === 0 || !ts.isIdentifier(node) || !ts.isAssignmentTarget(outermostExpression(node)))
      return;
    const declaration = symbolOf(node, checker)?.valueDeclaration;
    if (declaration) boundCallbacks.delete(declaration);
  }

  function visitBranch(node: Node | undefined): {
    exits: boolean;
    checked: boolean;
    callbacks: Map<Node, ActionFunction>;
  } {
    const before = authSeen;
    const beforeCallbacks = new Map(boundCallbacks);
    const exits = node ? visit(node) : false;
    const checked = authSeen;
    const callbacks = boundCallbacks;
    authSeen = before;
    boundCallbacks = beforeCallbacks;
    return { exits, checked, callbacks };
  }

  function visitWithIgnoredBooleanAuth(node: Node, ignore: boolean): boolean {
    if (!ignore) return visit(node);
    const previous = ignoreBooleanAuthCalls;
    ignoreBooleanAuthCalls = true;
    try {
      return visit(node);
    } finally {
      ignoreBooleanAuthCalls = previous;
    }
  }

  function recordJump(jump: BreakStatement | ContinueStatement): void {
    if (ts.isContinueStatement(jump) && !authSeen) continueWithoutAuth = true;
    recordDoLoopJump(jump, activeDoLoops, authSeen);
  }

  function visitDoStatement(node: DoStatement): void {
    const beforeBody = authSeen;
    const ctx: DoLoopContext = {
      node,
      ownLabels: collectOwnLabels(node),
      continuedToLoop: false,
      continueWithoutAuth: false,
      exitsLoop: false,
      exitsWithoutAuth: false,
    };
    activeDoLoops.push(ctx);
    let bodyExits = false;
    try {
      bodyExits = visit(node.statement);
    } finally {
      activeDoLoops.pop();
    }
    const reachesCondition = !bodyExits || ctx.continuedToLoop;
    if (reachesCondition) {
      authSeen = bodyExits ? !ctx.continueWithoutAuth : authSeen && !ctx.continueWithoutAuth;
      visitWithIgnoredBooleanAuth(node.expression, true);
    }
    if (ctx.exitsLoop) {
      if (ctx.exitsWithoutAuth) authSeen = beforeBody;
      else if (!reachesCondition) authSeen = true;
    }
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
        intersectCallbacks(body.callbacks);
        const incrementorGuarded = !continueWithoutAuth && (body.exits || body.checked);
        if (node.incrementor) {
          if (incrementorGuarded) authSeen = true;
          intersectCallbacks(visitBranch(node.incrementor).callbacks);
          authSeen = beforeBody;
        }
        return true;
      }
      if (ts.isWhileStatement(node)) {
        visit(node.expression);
        intersectCallbacks(visitBranch(node.statement).callbacks);
        return true;
      }
      if (ts.isForInStatement(node) || ts.isForOfStatement(node)) {
        visit(node.expression);
        intersectCallbacks(visitBranch(node.initializer).callbacks);
        intersectCallbacks(visitBranch(node.statement).callbacks);
        return true;
      }
      if (ts.isDoStatement(node)) {
        visitDoStatement(node);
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
    const searchCallbacks = new Map(boundCallbacks);
    const survivingCallbacks = new Map(boundCallbacks);
    let allPathsChecked = node.caseBlock.clauses.some(ts.isDefaultClause);
    let canFallThrough = false;
    let fallThroughChecked = false;
    for (const clause of node.caseBlock.clauses) {
      const fallThroughCallbacks = boundCallbacks;
      boundCallbacks = searchCallbacks;
      const direct = ts.isCaseClause(clause)
        ? visitBranch(clause.expression)
        : { exits: false, checked: before, callbacks: searchCallbacks };
      retainCallbacks(searchCallbacks, direct.callbacks);
      if (canFallThrough) {
        boundCallbacks = fallThroughCallbacks;
        intersectCallbacks(searchCallbacks);
      } else {
        boundCallbacks = new Map(searchCallbacks);
      }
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
      if (!exits) retainCallbacks(survivingCallbacks, boundCallbacks);
      authSeen = before;
    }
    if (!node.caseBlock.clauses.some(ts.isDefaultClause)) retainCallbacks(survivingCallbacks, searchCallbacks);
    boundCallbacks = survivingCallbacks;
    authSeen ||= allPathsChecked;
  }

  function visitShortCircuit(node: BinaryExpression): boolean {
    visit(node.left);
    if (neverEvaluatesRight(node, checker)) return false;
    const operator = node.operatorToken.kind;
    const required =
      (operator === ts.SyntaxKind.AmpersandAmpersandToken && staticTruthy(node.left, checker)) ||
      (operator === ts.SyntaxKind.BarBarToken && staticFalsy(node.left, checker)) ||
      (operator === ts.SyntaxKind.QuestionQuestionToken && staticNullish(node.left, checker));
    if (required) visit(node.right);
    else intersectCallbacks(visitBranch(node.right).callbacks);
    return false;
  }

  function visitTryStatement(node: TryStatement): boolean {
    const previousReturned = returnedWithoutAuth;
    if (node.finallyBlock) returnedWithoutAuth = false;
    const preTryCallbacks = new Map(boundCallbacks);
    const attempt = visitBranch(node.tryBlock);
    let recovered: { exits: boolean; checked: boolean; callbacks: Map<Node, ActionFunction> } | undefined;
    if (node.catchClause) {
      boundCallbacks = new Map(preTryCallbacks);
      intersectCallbacks(attempt.callbacks);
      recovered = visitBranch(node.catchClause);
    }
    const postTryCallbacks = new Map(preTryCallbacks);
    if (!attempt.exits) retainCallbacks(postTryCallbacks, attempt.callbacks);
    if (recovered && !recovered.exits) retainCallbacks(postTryCallbacks, recovered.callbacks);
    const checked = (attempt.exits || attempt.checked) && (!recovered || recovered.exits || recovered.checked);
    const tryOrCatchReturnedWithoutAuth = returnedWithoutAuth;
    if (node.finallyBlock) returnedWithoutAuth = previousReturned;
    // A finally block can also run after an exception before a guard in the try block.
    let finallyExits = false;
    if (node.finallyBlock) {
      boundCallbacks = new Map(preTryCallbacks);
      intersectCallbacks(attempt.callbacks);
      if (recovered) intersectCallbacks(recovered.callbacks);
      finallyExits = visit(node.finallyBlock);
      retainCallbacks(postTryCallbacks, boundCallbacks);
    }
    boundCallbacks = postTryCallbacks;
    if (node.finallyBlock && tryOrCatchReturnedWithoutAuth && !authSeen) returnedWithoutAuth = true;
    authSeen ||= checked;
    return finallyExits || (attempt.exits && (!recovered || recovered.exits));
  }

  function visitBranches(node: Node): boolean | undefined {
    if (ts.isIfStatement(node)) {
      visit(node.expression);
      const yes = visitBranch(node.thenStatement);
      const no = visitBranch(node.elseStatement);
      if (!yes.exits) intersectCallbacks(yes.callbacks);
      if (!no.exits) intersectCallbacks(no.callbacks);
      authSeen = (yes.exits || yes.checked) && (no.exits || no.checked);
      return yes.exits && no.exits;
    }
    if (ts.isConditionalExpression(node)) {
      visit(node.condition);
      const yes = visitBranch(node.whenTrue);
      const no = visitBranch(node.whenFalse);
      intersectCallbacks(yes.callbacks);
      intersectCallbacks(no.callbacks);
      authSeen = yes.checked && no.checked;
      return false;
    }
    if (ts.isBinaryExpression(node) && shortCircuits(node.operatorToken.kind)) return visitShortCircuit(node);
    if (ts.isBinaryExpression(node) && isLogicalAssignment(node.operatorToken.kind)) {
      if (ts.isIdentifier(unwrapExpression(node.left))) {
        intersectCallbacks(visitBranch(node.right).callbacks);
        visit(node.left);
      } else {
        visit(node.left);
        intersectCallbacks(visitBranch(node.right).callbacks);
      }
      return false;
    }
    if (visitLoop(node)) return false;
    if (ts.isSwitchStatement(node)) {
      visitSwitch(node);
      return false;
    }
    if (ts.isTryStatement(node)) return visitTryStatement(node);
    return undefined;
  }

  function visitAssignment(node: Node): boolean {
    if (
      !ts.isBinaryExpression(node) ||
      !ts.isAssignmentOperator(node.operatorToken.kind) ||
      !ts.isIdentifier(unwrapExpression(node.left))
    )
      return false;
    visit(node.right);
    visit(node.left);
    return true;
  }

  function visit(node: Node): boolean {
    if (unguarded || ts.isFunctionLike(node)) return false;
    if (ts.isBindingElement(node)) return visitBinding(node, 'unknown');
    invalidateBoundCallback(node);
    if (isLocalsAuthRead(node, checker, trustedLocals, action)) authSeen = true;
    if (ts.isContinueStatement(node) || ts.isBreakStatement(node)) {
      recordJump(node);
      return true;
    }
    if (ts.isCallExpression(node)) {
      visitCall(node);
      return false;
    }

    if (ts.isBlock(node)) return node.statements.some(visit);
    if (ts.isCatchClause(node)) {
      intersectCallbacks(visitBranch(node.variableDeclaration).callbacks);
      return visit(node.block);
    }
    if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) {
      if (node.expression) {
        visitWithIgnoredBooleanAuth(node.expression, ts.isReturnStatement(node) && ignoreBooleanAuthReturns);
      }
      if (ts.isReturnStatement(node) && !authSeen) returnedWithoutAuth = true;
      return true;
    }
    const branchesExit = visitBranches(node);
    if (branchesExit !== undefined) return branchesExit;
    if (visitAssignment(node)) return false;
    ts.forEachChild(node, (child) => {
      visit(child);
    });
    return false;
  }

  inspectFunction(action, true);
  return unguarded;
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
