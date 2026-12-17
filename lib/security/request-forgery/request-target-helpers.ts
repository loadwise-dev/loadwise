// Basic lookups shared by the request-forgery rules: argument and option values, response receivers,
// hop tiering, and stable references to the traced value.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { stripExpression as strip } from '../bindings.js';
import { isReassigned } from '../taint/guards.js';
import type { CallExpression, Expression, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, Trace } from '../../shared/types.js';

const secondHopReason = 'Reached through two calls; confirm the intermediate functions do not validate the value.';
// Parameter names that hold an HTTP response (Express, Fastify, Koa, Hono) in practice.
const responseNames = new Set(['res', 'response', 'reply', 'ctx', 'context', 'c']);
// Response methods that return the response, so a chain through them still ends on it.
const chainedResponseMethods = new Set(['status', 'code', 'type', 'set', 'header', 'cookie', 'clearCookie']);
// Trace labels for the Host header: `req.headers.host`, `req.hostname`, `req.get('host')`,
// `@Headers('host') host`.
const hostHeaderLabel =
  /(?:headers?\W+(?:x-forwarded-)?host\b|\b(?:req|request|ctx)\.host(?:name)?\b|\.(?:get|header)\(['"`](?:x-forwarded-)?host['"`]|@HostParam)/i;

export function nameText(name: Node | undefined): string | undefined {
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

// The value of property `name` in an object literal argument, for `{ url }` and `{ url: target }`.
export function propertyValue(argument: Expression, name: string): Expression | undefined {
  const literal = strip(argument);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    if (ts.isPropertyAssignment(property) && nameText(property.name) === name) return property.initializer;
    if (ts.isShorthandPropertyAssignment(property) && property.name.text === name) return property.name;
  }
}

export function calleeName(call: CallExpression): string | undefined {
  const callee = strip(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

// `res.redirect(...)`: the receiver is an identifier named like a response, or `this.res`, possibly
// through chained setters such as `res.status(302).redirect(...)`.
export function isResponseReceiver(expression: Expression): boolean {
  let receiver = strip(expression);
  while (
    ts.isCallExpression(receiver) &&
    ts.isPropertyAccessExpression(receiver.expression) &&
    chainedResponseMethods.has(receiver.expression.name.text)
  )
    receiver = strip(receiver.expression.expression);
  if (ts.isIdentifier(receiver)) return responseNames.has(receiver.text);
  return (
    ts.isPropertyAccessExpression(receiver) &&
    receiver.expression.kind === ts.SyntaxKind.ThisKeyword &&
    responseNames.has(receiver.name.text)
  );
}

export function isHostHeader(trace: Trace): boolean {
  return hostHeaderLabel.test(trace.label);
}

export function hopReason(trace: Trace): string | undefined {
  return trace.hops >= 2 ? secondHopReason : undefined;
}

export function constantDeclaration(identifier: Identifier, checker: CheckerAdapter): VariableDeclaration | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  return hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ? declaration : undefined;
}

// The body of the function around `sink`, or its source file.
export function scopeOf(sink: Node): Node {
  const fn = ts.findAncestor(sink, ts.isFunctionLike);
  return (fn && 'body' in fn ? fn.body : undefined) ?? sink.getSourceFile();
}

export function stableIdentifier(
  node: Expression,
  sink: Node,
  checker: CheckerAdapter,
  properties = false,
): Identifier | undefined {
  const value = strip(node);
  if (!value || !ts.isIdentifier(value)) return;
  const symbol = checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !(ts.isParameter(declaration) || constantDeclaration(value, checker))) return;
  const sinkScope = scopeOf(sink);
  const readScope = scopeOf(value);
  const declarationScope = scopeOf(declaration);
  const reassignedAfter = (scope: Node, capture: Node) =>
    ts.isBlock(scope) || ts.isSourceFile(scope)
      ? scope.statements.some(
          (statement) => statement.end > capture.getStart() && isReassigned(statement, symbol, checker, properties),
        )
      : isReassigned(scope, symbol, checker, properties);
  if (
    !isReassigned(sinkScope, symbol, checker, properties) &&
    (readScope === sinkScope ||
      (!reassignedAfter(readScope, value) &&
        (declarationScope === readScope ||
          declarationScope === sinkScope ||
          !reassignedAfter(declarationScope, readScope))))
  ) {
    return value;
  }
}

export function sameValue(
  node: Expression | undefined,
  reference: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  const value = strip(node);
  const expected = strip(reference);
  if (!value || !expected) return false;
  if (ts.isStringLiteralLike(expected)) return ts.isStringLiteralLike(value) && value.text === expected.text;
  if (!ts.isIdentifier(value) || !ts.isIdentifier(expected)) return false;
  const symbol = checker.getSymbolAtLocation(expected);
  return !!symbol && checker.getSymbolAtLocation(value) === symbol;
}

/** `receiver.method(argument)` with exactly one argument. */
export interface MethodCall {
  call: CallExpression;
  receiver: Expression;
}

export function methodCall(node: Expression | undefined, method: string): MethodCall | undefined {
  if (!node || !ts.isCallExpression(node) || node.arguments.length !== 1) return;
  const callee = strip(node.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === method)
    return { call: node, receiver: callee.expression };
}
