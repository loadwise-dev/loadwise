// How a Kysely `$if`/`$call` callback changes the column projection of the query builder it is handed.
// Builder methods are immutable, so only the builder the callback returns decides the projection: one
// that continues the builder it was given keeps the earlier `selectAll()`, while one that clears the
// projection or builds a chain elsewhere replaces it. Unreadable callbacks and control flow may also
// replace it, so the wildcard is reported only when the callback provably keeps the projection.
import { ts } from '../../shared/analysis/compiler.js';
import { symbolDeclarations } from '../schema/ts-helpers.js';
import { memberAccess } from '../../shared/analysis/ast-semantics.js';
import { bindingUses } from './http-options-writes.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  Node,
  ParameterDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type Callback = ArrowFunction | FunctionExpression;
// `clearSelect` empties the projection; `$if`/`$call` hand the builder on to another callback.
const CLEARING_STEP = 'clearSelect';
const CALLBACK_STEPS = new Set(['$if', '$call']);

// The initializer of a local `const` binding, so a named callback or a builder alias is read like the
// inline form. A mutable binding may have been reassigned, so it is not evidence of the value used.
function localInitializer(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  for (const declaration of symbolDeclarations(identifier, checker)) {
    const list = declaration.parent;
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      ts.isVariableDeclarationList(list) &&
      hasBitFlag(list.flags, ts.NodeFlags.Const) &&
      declaration.getSourceFile() === identifier.getSourceFile()
    ) {
      return ts.skipOuterExpressions(declaration.initializer);
    }
  }
  return undefined;
}

function inlineCallback(argument: Expression | undefined, checker: CheckerAdapter): Callback | undefined {
  if (!argument) return;
  const value = ts.skipOuterExpressions(argument);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return value;
  if (!ts.isIdentifier(value)) return;
  const initializer = localInitializer(value, checker);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

// The callback a `$if`/`$call` step runs is its last argument.
function callbackArgument(call: CallExpression, checker: CheckerAdapter): Callback | undefined {
  return inlineCallback(call.arguments[call.arguments.length - 1], checker);
}

// The callback's own return expression. Returns inside another function belong to that function, and a
// branch or a bare return leaves the builder value uncertain.
function certainReturn(callback: Callback): Expression | undefined {
  if (!ts.isBlock(callback.body)) return callback.body;
  const statements = new Set<Node>(callback.body.statements);
  const returns: Expression[] = [];
  let bare = false;
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) {
      if (node.expression) returns.push(node.expression);
      else bare = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(callback.body);
  const [returned] = returns;
  if (bare || returns.length !== 1 || !returned || !statements.has(returned.parent)) return;
  return returned;
}

// A callback that writes its parameter hands on a builder the projection of which cannot be followed.
function writesParameter(callback: Callback, checker: CheckerAdapter): boolean {
  const [parameter] = callback.parameters;
  if (!parameter || !ts.isIdentifier(parameter.name)) return true;
  return bindingUses(parameter, checker).some((use) => ts.isAssignmentTarget(use) || ts.isDeleteExpression(use.parent));
}

// Whether the returned builder continues the parameter, and whether that chain clears the projection.
// A local alias is followed, so a builder stored before the return still counts.
function continuesParameter(
  expression: Expression,
  parameter: ParameterDeclaration | undefined,
  checker: CheckerAdapter,
  visited: Set<Node>,
): boolean {
  if (!parameter || !ts.isIdentifier(parameter.name)) return false;
  const name = parameter.name.text;
  let clears = false;
  let current = ts.skipOuterExpressions(expression);
  for (;;) {
    if (ts.isIdentifier(current)) {
      if (current.text === name) return !clears;
      if (visited.has(current)) return false;
      visited.add(current);
      const initializer = localInitializer(current, checker);
      if (!initializer) return false;
      current = initializer;
      continue;
    }
    if (ts.isCallExpression(current)) {
      const access = memberAccess(ts.skipOuterExpressions(current.expression));
      if (!access) return false;
      if (access.name === CLEARING_STEP) clears = true;
      else if (CALLBACK_STEPS.has(access.name) && callbackClearsOrReplacesProjection(current, checker, visited)) {
        clears = true;
      }
      current = ts.skipOuterExpressions(access.receiver);
      continue;
    }
    if (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
      current = ts.skipOuterExpressions(current.expression);
      continue;
    }
    if (ts.isAwaitExpression(current)) {
      current = ts.skipOuterExpressions(current.expression);
      continue;
    }
    return false;
  }
}

// True when a `$if`/`$call` step no longer provably continues with the builder it was given. `$if` only
// runs its callback when the condition holds, so an unproven condition leaves the wildcard in place.
function callbackClearsOrReplacesProjection(
  call: CallExpression,
  checker: CheckerAdapter,
  visited: Set<Node> = new Set(),
): boolean {
  const access = memberAccess(ts.skipOuterExpressions(call.expression));
  if (!access || !CALLBACK_STEPS.has(access.name)) return false;
  if (visited.has(call)) return true;
  visited.add(call);
  if (access.name === '$if') {
    const condition = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
    if (!condition || condition.kind !== ts.SyntaxKind.TrueKeyword) return false;
  }
  const callback = callbackArgument(call, checker);
  if (!callback || writesParameter(callback, checker)) return true;
  const returned = certainReturn(callback);
  if (!returned) return true;
  return !continuesParameter(returned, callback.parameters[0], checker, visited);
}

export { callbackClearsOrReplacesProjection };
