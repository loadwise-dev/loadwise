import { ts } from '../../shared/analysis/compiler.js';
import type { enclosingRequestHandler } from './request-handlers.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { containsMatchingNode, identifiersByName, valueSymbol } from './phase5-ast.js';
import type { CallExpression, Identifier, Node, PropertyAccessExpression, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const READ_STREAM_LOCAL_METHODS = new Set(['on', 'addListener', 'once', 'destroy', 'pipe']);
const TEARDOWN_EVENTS = new Set(['close', 'aborted']);
const TEARDOWN_SUBSCRIBE_METHODS = new Set(['on', 'once', 'addListener']);

function directMemberCall(node: Node | undefined): CallExpression | undefined {
  return node && ts.isExpressionStatement(node) && ts.isCallExpression(node.expression) ? node.expression : undefined;
}

function destroyCallbackTarget(callback: Node): Identifier | undefined {
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return;
  const body = callback.body;
  const destroy = ts.isBlock(body)
    ? body.statements.length === 1 && directMemberCall(body.statements[0])
    : ts.isCallExpression(body) && body;
  if (
    !destroy ||
    destroy.questionDotToken ||
    destroy.arguments.length ||
    !ts.isPropertyAccessExpression(destroy.expression)
  )
    return;
  const target = destroy.expression;
  if (!target.questionDotToken && target.name.text === 'destroy' && ts.isIdentifier(target.expression))
    return target.expression;
}

function isDisconnectHelperBody(callee: Identifier, checker: CheckerAdapter): boolean {
  let symbol = valueSymbol(callee, checker);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  const fn =
    declaration && ts.isFunctionLike(declaration)
      ? declaration
      : declaration && ts.isVariableDeclaration(declaration) && declaration.initializer
        ? unwrapExpression(declaration.initializer)
        : undefined;
  if (!fn || !ts.isFunctionLike(fn) || !('body' in fn) || !fn.body || fn.parameters.length < 2) return false;
  const body = fn.body;
  const targetParam = fn.parameters[0].name;
  const destroyParam = fn.parameters[1].name;
  if (!ts.isIdentifier(targetParam) || !ts.isIdentifier(destroyParam)) return false;
  const targetSymbol = valueSymbol(targetParam, checker);
  const destroySymbol = valueSymbol(destroyParam, checker);
  if (!targetSymbol || !destroySymbol) return false;
  return containsMatchingNode(
    body,
    (node) => {
      if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
      const access = node.expression;
      if (!TEARDOWN_SUBSCRIBE_METHODS.has(access.name.text) || !ts.isIdentifier(access.expression)) return false;
      if (valueSymbol(access.expression, checker) !== targetSymbol) return false;
      const [event, cb] = node.arguments;
      if (!event || !ts.isStringLiteralLike(event) || !TEARDOWN_EVENTS.has(event.text) || !cb) return false;
      return containsMatchingNode(
        cb,
        (inner) =>
          ts.isCallExpression(inner) &&
          ts.isIdentifier(inner.expression) &&
          valueSymbol(inner.expression, checker) === destroySymbol,
        false,
      );
    },
    false,
  );
}

function requestTeardownDestination(
  statement: Node,
  handler: NonNullable<ReturnType<typeof enclosingRequestHandler>>,
  checker: CheckerAdapter,
): Identifier | undefined {
  const condition = ts.isIfStatement(statement) ? unwrapExpression(statement.expression) : undefined;
  const cleanup = directMemberCall(statement) ?? (condition && ts.isCallExpression(condition) ? condition : undefined);
  if (!cleanup || cleanup.questionDotToken) return;
  const callee = cleanup.expression;
  if (ts.isPropertyAccessExpression(callee) && !callee.questionDotToken && callee.name.text === 'once') {
    const [event, callback] = cleanup.arguments;
    if (!event || !ts.isStringLiteralLike(event) || !callback || !ts.isIdentifier(callee.expression)) return;
    const owner = valueSymbol(callee.expression, checker)?.valueDeclaration;
    if (!owner || (owner !== handler.parameters[0] && owner !== handler.parameters[1])) return;
    if (event.text !== 'close' && (event.text !== 'aborted' || owner !== handler.parameters[0])) return;
    return destroyCallbackTarget(callback);
  }
  if (ts.isIdentifier(callee) && cleanup.arguments.length >= 2) {
    const [ownerArg, callback] = cleanup.arguments;
    if (!ownerArg || !ts.isIdentifier(ownerArg) || !callback) return;
    const owner = valueSymbol(ownerArg, checker)?.valueDeclaration;
    if (!owner || (owner !== handler.parameters[0] && owner !== handler.parameters[1])) return;
    if (!isDisconnectHelperBody(callee, checker)) return;
    return destroyCallbackTarget(callback);
  }
}

function enclosingChainedStatement(call: CallExpression): Node {
  let current: Node = call;
  while (
    ts.isPropertyAccessExpression(current.parent) &&
    current.parent.expression === current &&
    ts.isCallExpression(current.parent.parent) &&
    current.parent.parent.expression === current.parent
  ) {
    current = current.parent.parent;
  }
  return current.parent;
}

function isRequestOwnedReadStream(
  call: CallExpression,
  declaration: VariableDeclaration,
  receiver: Identifier,
  handler: NonNullable<ReturnType<typeof enclosingRequestHandler>>,
  checker: CheckerAdapter,
): boolean {
  const body = handler.body;
  const statement = declaration.parent.parent;
  const registrationStatement = enclosingChainedStatement(call);
  if (
    !ts.isBlock(body) ||
    !ts.isVariableStatement(statement) ||
    statement.parent !== body ||
    !ts.isExpressionStatement(registrationStatement) ||
    registrationStatement.parent !== body
  )
    return false;
  const start = body.statements.indexOf(statement);
  const registration = body.statements.indexOf(registrationStatement);
  if (start < 0 || registration <= start) return false;
  const symbol = valueSymbol(receiver, checker);
  const hasTeardown = body.statements.slice(start + 1, registration).some((candidate) => {
    const target = requestTeardownDestination(candidate, handler, checker);
    return target !== undefined && valueSymbol(target, checker) === symbol;
  });
  if (!hasTeardown) return false;
  return (identifiersByName(body).get(receiver.text) ?? []).every((reference) => {
    if (reference === declaration.name || valueSymbol(reference, checker) !== symbol) return true;
    const member = reference.parent;
    if (
      !ts.isPropertyAccessExpression(member) ||
      member.expression !== reference ||
      !READ_STREAM_LOCAL_METHODS.has(member.name.text)
    )
      return false;
    const use = member.parent;
    if (!ts.isCallExpression(use) || use.expression !== member) return false;
    const terminal = enclosingChainedStatement(use);
    return ts.isExpressionStatement(terminal) || (ts.isArrowFunction(use.parent) && use.parent.body === use);
  });
}

function isRequestOwnedStreamCall(
  callee: PropertyAccessExpression,
  call: CallExpression,
  handler: NonNullable<ReturnType<typeof enclosingRequestHandler>>,
  checker: CheckerAdapter,
): boolean {
  const receiver = callee.expression;
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = valueSymbol(receiver, checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isVariableStatement(declaration.parent.parent))
    return false;
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
  const init = declaration.initializer ? unwrapExpression(declaration.initializer) : undefined;
  const callInit = init && ts.isAwaitExpression(init) ? unwrapExpression(init.expression) : init;
  if (!callInit || !ts.isCallExpression(callInit)) return false;
  return isRequestOwnedReadStream(call, declaration, receiver, handler, checker);
}

export { isRequestOwnedReadStream, isRequestOwnedStreamCall };
