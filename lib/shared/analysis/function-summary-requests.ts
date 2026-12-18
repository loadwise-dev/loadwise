import { ts } from './compiler.js';
import { isConst, returnStatements, valueLeaves } from './function-syntax.js';
import { strip } from '../../security/request-forgery/shared.js';
import { parameterSource } from '../../security/taint/sources.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../types.js';
import type { FunctionWithBody, RequestData } from '../types/function-summaries.js';

// Request fields that carry client input; req.user, req.session and ctx.state are server data.
const requestFields = new Set([
  'body',
  'query',
  'params',
  'param',
  'headers',
  'header',
  'cookies',
  'signedCookies',
  'url',
  'originalUrl',
  'path',
  'hostname',
  'get',
  'input',
  'request',
  'req',
]);
export const requestParameterNames = new Set(['req', 'request', 'ctx']);

// Reads what a function returns from a request parameter, remembering each function it has judged.
export function createRequestReturnReader(
  checker: CheckerAdapter,
  calleeOf: (call: CallExpression) => FunctionWithBody | undefined,
) {
  const requestReturns = new WeakMap<FunctionWithBody, RequestData | undefined>();

  function requestReturnOf(fn: FunctionWithBody): RequestData | undefined {
    if (requestReturns.has(fn)) return requestReturns.get(fn);
    requestReturns.set(fn, undefined);
    const { body } = fn;
    const returned: (Expression | undefined)[] = ts.isBlock(body)
      ? returnStatements(fn).map((statement) => statement.expression)
      : [body];
    let found: RequestData | undefined;
    for (const leaf of returned.flatMap((expression: Expression | undefined) =>
      expression ? valueLeaves(expression) : [],
    )) {
      found = requestValue(leaf, fn, 0);
      if (found) break;
    }
    requestReturns.set(fn, found);
    return found;
  }

  // { parameterIndex, path } when `node` reads client input from a request parameter of `fn`.
  function requestValue(node: Node | undefined, fn: FunctionWithBody, aliasDepth: number): RequestData | undefined {
    const value = strip(node);
    if (!value) return;
    if (ts.isCallExpression(value)) {
      const forwarded = forwardedRequestValue(value, fn);
      if (forwarded) return forwarded;
    }
    const fields: string[] = [];
    let current: Node | undefined = value;
    for (;;) {
      if (ts.isCallExpression(current)) current = strip(current.expression);
      else if (ts.isPropertyAccessExpression(current)) {
        fields.unshift(current.name.text);
        current = strip(current.expression);
      } else if (ts.isElementAccessExpression(current)) current = strip(current.expression);
      else break;
    }
    if (!ts.isIdentifier(current)) return;
    const declaration = checker.getSymbolAtLocation(current)?.valueDeclaration;
    if (declaration && isConst(declaration) && aliasDepth === 0 && fields.length === 0)
      return requestValue(declaration.initializer, fn, aliasDepth + 1);
    if (!declaration || !ts.isParameter(declaration) || declaration.parent !== fn) return;
    const parameterIndex = fn.parameters.indexOf(declaration);
    const source = parameterSource(declaration, checker);
    if (source === null) return;
    if (source?.taint) return { parameterIndex, path: fields.join('.') };
    const named = ts.isIdentifier(declaration.name) && requestParameterNames.has(declaration.name.text);
    if ((source || named) && requestFields.has(fields[0])) return { parameterIndex, path: fields.join('.') };
  }

  // `return readNext(req)` where readNext returns request data from the parameter given `req`.
  function forwardedRequestValue(call: CallExpression, fn: FunctionWithBody): RequestData | undefined {
    const callee = calleeOf(call);
    const inner = callee && requestReturnOf(callee);
    const argument = inner && strip(call.arguments[inner.parameterIndex]);
    if (!argument || !ts.isIdentifier(argument)) return;
    const declaration = checker.getSymbolAtLocation(argument)?.valueDeclaration;
    if (declaration && ts.isParameter(declaration) && declaration.parent === fn)
      return { parameterIndex: fn.parameters.indexOf(declaration), path: inner.path };
  }

  return requestReturnOf;
}
