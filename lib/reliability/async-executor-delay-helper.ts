import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type { CallExpression, Expression, Node, SignatureDeclaration } from 'typescript';

type DelayCandidate = SignatureDeclaration & { body?: Node };

function helperDeclaration(callee: Expression, checker: CheckerAdapter): DelayCandidate | undefined {
  let symbol = checker.getSymbolAtLocation(unwrapExpression(callee));
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (!declaration) return;
  if (ts.isFunctionDeclaration(declaration)) return declaration;
  if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  const initializer = declaration.initializer && unwrapExpression(declaration.initializer);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

// The single expression a function returns, ignoring empty statements.
function returnedExpression(helper: DelayCandidate): Expression | undefined {
  const body = helper.body;
  if (!body || ('asteriskToken' in helper && helper.asteriskToken)) return;
  if (!ts.isBlock(body)) return ts.isExpression(body) ? unwrapExpression(body) : undefined;
  const statements = body.statements.filter((statement) => !ts.isEmptyStatement(statement));
  const [only] = statements;
  return statements.length === 1 && ts.isReturnStatement(only) && only.expression
    ? unwrapExpression(only.expression)
    : undefined;
}

function singleStatementExpression(body: Node): Expression | undefined {
  if (!ts.isBlock(body)) return ts.isExpression(body) ? unwrapExpression(body) : undefined;
  const [only] = body.statements;
  return body.statements.length === 1 && ts.isExpressionStatement(only) ? unwrapExpression(only.expression) : undefined;
}

// `resolve`, or a parameterless callback that only calls `resolve()`.
function callsResolve(callback: Expression, resolveName: string): boolean {
  const value = unwrapExpression(callback);
  if (ts.isIdentifier(value)) return value.text === resolveName;
  if (!(ts.isArrowFunction(value) || ts.isFunctionExpression(value)) || value.parameters.length || value.asteriskToken)
    return false;
  const call = singleStatementExpression(value.body);
  if (!call || !ts.isCallExpression(call) || call.arguments.length > 0) return false;
  const callee = unwrapExpression(call.expression);
  return ts.isIdentifier(callee) && callee.text === resolveName;
}

function isHelperParameter(delay: Expression, helper: DelayCandidate): boolean {
  return (
    ts.isIdentifier(delay) &&
    helper.parameters.some(
      (parameter) => ts.isIdentifier(parameter.name) && !parameter.dotDotDotToken && parameter.name.text === delay.text,
    )
  );
}

// A default value or a destructuring pattern runs code at the call, which can throw before the helper starts.
function hasPlainParameters(helper: DelayCandidate): boolean {
  return helper.parameters.every((parameter) => ts.isIdentifier(parameter.name) && !parameter.initializer);
}

// Whether the helper only waits: `new Promise(resolve => setTimeout(resolve, ms))`, with no other way to settle.
function isPlainDelayHelper(helper: DelayCandidate, checker: CheckerAdapter): boolean {
  if (!hasPlainParameters(helper)) return false;
  const created = returnedExpression(helper);
  if (
    !created ||
    !ts.isNewExpression(created) ||
    !isUnshadowedGlobal(unwrapExpression(created.expression), 'Promise', checker)
  )
    return false;
  const executor = created.arguments?.length === 1 ? unwrapExpression(created.arguments[0]) : undefined;
  if (
    !executor ||
    !(ts.isArrowFunction(executor) || ts.isFunctionExpression(executor)) ||
    executor.asteriskToken ||
    executor.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  )
    return false;
  const [resolveParameter] = executor.parameters;
  const promiseCallbackCount = 2;
  if (!resolveParameter || !ts.isIdentifier(resolveParameter.name) || executor.parameters.length > promiseCallbackCount)
    return false;
  if (
    executor.parameters.some(
      (parameter) => !ts.isIdentifier(parameter.name) || parameter.initializer || parameter.dotDotDotToken,
    )
  )
    return false;
  const timer = singleStatementExpression(executor.body);
  if (
    !timer ||
    !ts.isCallExpression(timer) ||
    timer.arguments.length === 0 ||
    timer.arguments.length > 2 ||
    !isUnshadowedGlobal(unwrapExpression(timer.expression), 'setTimeout', checker) ||
    !callsResolve(timer.arguments[0], resolveParameter.name.text)
  )
    return false;
  const delay = timer.arguments[1] && unwrapExpression(timer.arguments[1]);
  return !delay || ts.isNumericLiteral(delay) || isHelperParameter(delay, helper);
}

// An awaited project helper that only sleeps cannot reject when its delay argument is a plain number.
function awaitsProjectDelayHelper(
  call: CallExpression,
  checker: CheckerAdapter,
  isSafeDelay: (expression: Expression) => boolean,
): boolean {
  if (call.arguments.some(ts.isSpreadElement)) return false;
  const helper = helperDeclaration(call.expression, checker);
  if (!helper || !isPlainDelayHelper(helper, checker)) return false;
  return call.arguments.every((argument) => isSafeDelay(argument));
}

export { awaitsProjectDelayHelper };
