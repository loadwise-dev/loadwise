import { ts } from '../../shared/analysis/compiler.js';
import { walkNodes } from '../../reliability/walk.js';
import { constInitializer, outermostExpression, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { declaredTypeImport } from '../bindings.js';
import { isExpressRegistration } from '../express-registration.js';
import { isReassigned } from '../taint/guards.js';
import type { CallExpression, Expression, Identifier, Node, ParameterDeclaration } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

type MediaType = 'html' | 'non-html' | 'unknown';
const chainMethods = new Set(['status', 'type', 'contentType', 'header', 'set', 'setHeader']);
const routeMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'all', 'use', 'head', 'options']);
const responseWrites = new WeakMap<CheckerAdapter, WeakMap<SymbolAdapter, boolean>>();

function mediaType(value: Expression | undefined, shorthand: boolean): MediaType {
  if (!value || !ts.isStringLiteralLike(value)) return 'unknown';
  const literal = value.text.toLowerCase();
  const mime = literal.split(';', 1)[0].trim();
  if (mime === 'text/html' || (shorthand && literal === 'html')) return 'html';
  if (mime === 'text/plain' || mime === 'application/json' || (shorthand && ['txt', 'text', 'json'].includes(literal)))
    return 'non-html';
  return 'unknown';
}

function responseChain(expression: Expression) {
  let receiver = ts.skipOuterExpressions(expression);
  let type: MediaType | undefined;
  let status: number | 'unknown' | undefined;
  while (ts.isCallExpression(receiver) && ts.isPropertyAccessExpression(receiver.expression)) {
    const method = receiver.expression.name.text;
    if (!chainMethods.has(method) || ts.isOptionalChain(receiver)) break;
    const [first, second] = receiver.arguments;
    if (receiver.arguments.some((argument) => !ts.isStringLiteralLike(argument) && !ts.isNumericLiteral(argument))) {
      type ??= 'unknown';
      status ??= 'unknown';
    } else if (method === 'status') status ??= first && ts.isNumericLiteral(first) ? Number(first.text) : 'unknown';
    else if (method === 'type' || method === 'contentType') type ??= mediaType(first, true);
    else {
      if (!first || !ts.isStringLiteralLike(first)) type ??= 'unknown';
      else if (first.text.toLowerCase() === 'content-type') type ??= mediaType(second, false);
    }
    receiver = ts.skipOuterExpressions(receiver.expression.expression);
  }
  return { receiver, type, status };
}

function expressParameter(receiver: Identifier, context: SecurityRuleContext): ParameterDeclaration | undefined {
  const symbol = context.checker.getSymbolAtLocation(receiver);
  const parameter = symbol?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !symbol) return;
  const handler = parameter.parent;
  if (!ts.isFunctionLike(handler) || handler.parameters[1] !== parameter) return;
  const declared = declaredTypeImport(receiver, context.checker);
  const registration = handler.parent;
  const typed =
    parameter.type &&
    ts.isTypeReferenceNode(parameter.type) &&
    declared?.module === 'express' &&
    declared.exported === 'Response';
  if (
    !typed &&
    !(
      ts.isCallExpression(registration) &&
      registration.arguments.some((argument) => argument === handler) &&
      ts.isPropertyAccessExpression(registration.expression) &&
      routeMethods.has(registration.expression.name.text) &&
      isExpressRegistration(registration, context)
    )
  )
    return;
  let bySymbol = responseWrites.get(context.checker);
  if (!bySymbol) {
    bySymbol = new WeakMap();
    responseWrites.set(context.checker, bySymbol);
  }
  let written = bySymbol.get(symbol);
  if (written === undefined) {
    written = isReassigned(handler, symbol, context.checker, true);
    bySymbol.set(symbol, written);
  }
  return written ? undefined : parameter;
}

// Only inherit an unconditional header immediately before the sink. An intervening
// call or branch can replace the content type, including through an alias.
function precedingResponse(call: CallExpression, receiver: Identifier, context: SecurityRuleContext) {
  const statement = call.parent;
  if ((!ts.isExpressionStatement(statement) && !ts.isReturnStatement(statement)) || !ts.isBlock(statement.parent))
    return;
  const siblings = statement.parent.statements;
  const previous = siblings[siblings.indexOf(statement) - 1];
  if (!previous || !ts.isExpressionStatement(previous)) return;
  const prior = responseChain(previous.expression);
  return ts.isIdentifier(prior.receiver) &&
    context.checker.getSymbolAtLocation(prior.receiver) === context.checker.getSymbolAtLocation(receiver)
    ? prior
    : undefined;
}

function refersToResponse(identifier: Identifier, response: SymbolAdapter, checker: CheckerAdapter): boolean {
  const seen = new Set<Expression>();
  let current: Expression | undefined = identifier;
  while (current && ts.isIdentifier(current) && !seen.has(current)) {
    if (checker.getSymbolAtLocation(current) === response) return true;
    seen.add(current);
    current = constInitializer(current, checker);
  }
  return false;
}

function readsStatusCode(identifier: Identifier): boolean {
  const receiver = outermostExpression(identifier);
  const access = receiver.parent;
  if (
    (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
    access.expression !== receiver ||
    staticMemberName(access) !== 'statusCode'
  )
    return false;
  const target = outermostExpression(access);
  return !ts.isAssignmentTarget(target) && !ts.isDeleteExpression(target.parent);
}

function directHelperBody(call: CallExpression, checker: CheckerAdapter): Node | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const declaration = checker.getSymbolAtLocation(callee)?.valueDeclaration;
  if (declaration && ts.isFunctionDeclaration(declaration) && !declaration.asteriskToken) return declaration.body;
  const initializer = constInitializer(callee, checker);
  if (
    initializer &&
    (ts.isArrowFunction(initializer) || (ts.isFunctionExpression(initializer) && !initializer.asteriskToken))
  )
    return initializer.body;
}

function mayUseResponse(root: Node, response: SymbolAdapter, checker: CheckerAdapter, checkHelpers: boolean): boolean {
  let changed = false;
  walkNodes(root, (node) => {
    if (ts.isIdentifier(node)) {
      changed = refersToResponse(node, response, checker) && !readsStatusCode(node);
    } else if (checkHelpers && ts.isCallExpression(node)) {
      // One directly invoked same-file helper can close over the response without passing it as an argument.
      const body = directHelperBody(node, checker);
      changed =
        body !== undefined &&
        body.getSourceFile() === root.getSourceFile() &&
        mayUseResponse(body, response, checker, false);
    }
    return changed;
  });
  return changed;
}

function sinkArgumentsMayChangeResponse(call: CallExpression, receiver: Identifier, checker: CheckerAdapter): boolean {
  const response = checker.getSymbolAtLocation(receiver);
  if (!response) return true;
  return call.arguments.some((argument) => mayUseResponse(argument, response, checker, true));
}

function hasNoBody(call: CallExpression, status: number | 'unknown' | undefined, method: string): boolean {
  if (typeof status !== 'number' || !Number.isInteger(status)) return false;
  // Express 4's two-argument send overload may supply its own status code.
  if (method === 'send' && (call.arguments.length !== 1 || ts.isSpreadElement(call.arguments[0]))) return false;
  // Node's end skips the body for these statuses. Express send also clears a 205 body.
  return status === 204 || status === 304 || (status >= 100 && status < 200) || (status === 205 && method === 'send');
}

function expressResponseType(call: CallExpression, context: SecurityRuleContext) {
  if (!ts.isPropertyAccessExpression(call.expression) || ts.isOptionalChain(call)) return;
  const { receiver, type, status } = responseChain(call.expression.expression);
  if (!ts.isIdentifier(receiver)) return;
  const parameter = expressParameter(receiver, context);
  if (!parameter) return;
  const prior = type === undefined || status === undefined ? precedingResponse(call, receiver, context) : undefined;
  const media = type ?? prior?.type;
  const responseStatus = status ?? prior?.status;
  // Arguments run after the chain and before send/end. A response reference can replace either setting.
  const hasEvidence = media === 'html' || media === 'non-html' || typeof responseStatus === 'number';
  if (hasEvidence && sinkArgumentsMayChangeResponse(call, receiver, context.checker)) return { parameter };
  return { parameter, type: media, noBody: hasNoBody(call, responseStatus, call.expression.name.text) };
}

export { expressResponseType };
