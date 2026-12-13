// Request inputs of handlers that do not read through an Express-style `req.query`: Koa's `ctx`,
// Hono's `c.req`, Web `Request` handlers (Next.js, SvelteKit, Remix), h3 events and AdonisJS's
// context, including destructured `({ request, url, params })` parameters.
import { ts } from '../../shared/analysis/compiler.js';
import type { BindingName, CallExpression, Expression, Identifier, Node, ParameterDeclaration } from 'typescript';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import { frameworkHandlerKind, h3HelperName, isFrameworkGlobal } from './framework-request-handlers.js';
import { bindingScopeOf } from '../../security/lexical-declaration.js';
import { isHonoHandler, isNextRouteHandler } from './request-handlers.js';

// Reads that hand back client data. Validated reads (`c.req.valid`, `getValidatedQuery`,
// `readValidatedBody`, `request.validateUsing`) are not listed, so a value read through them is
// never raw input.
const ACCESSOR_METHODS = new Set([
  'get',
  'getAll',
  'query',
  'queries',
  'param',
  'json',
  'formData',
  'parseBody',
  'input',
  'qs',
  'all',
  'only',
  'body',
]);
const H3_INPUT_CALLS = new Set(['getQuery', 'getRouterParam', 'getRouterParams', 'readBody', 'readFormData']);
const URL_CONSTRUCTOR = 'URL';
const ANY_KEY = '*';
// Fields of a destructured SvelteKit event, Remix arguments or Adonis context that carry client data.
const DESTRUCTURED_REQUEST_FIELDS = new Set(['request', 'url', 'params']);

// Where client data starts, as a path from the handler's parameter.
const KOA_INPUTS = ['query', 'params', 'request.query', 'request.body'];
const HONO_INPUTS = ['req.query()', 'req.queries()', 'req.param()', 'req.json()', 'req.formData()', 'req.parseBody()'];
const WEB_REQUEST_INPUTS = ['url', 'nextUrl', 'formData()', 'json()'];
const WEB_EVENT_INPUTS = ['url', 'params', ...WEB_REQUEST_INPUTS.map((input) => `request.${input}`)];
const NEXT_CONTEXT_INPUTS = ['params'];
const H3_INPUTS = [...H3_INPUT_CALLS].map((name) => `${name}()`);
const ADONIS_INPUTS = [
  'params',
  ...['input', 'qs', 'all', 'param', 'body', 'only'].map((method) => `request.${method}()`),
];

interface InputPath {
  root: Identifier;
  segments: string[];
}

function isUrlConstructor(expression: Expression): boolean {
  const callee = ts.skipOuterExpressions(expression);
  return ts.isIdentifier(callee) && callee.text === URL_CONSTRUCTOR && isFrameworkGlobal(callee);
}

// The receiver an input read is made on: `x` for `x.get('k')`, `event` for `getQuery(event)`.
function accessorTarget(call: CallExpression): { target: Expression; segment: string } | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && ACCESSOR_METHODS.has(callee.name.text))
    return { target: callee.expression, segment: `${callee.name.text}()` };
  const [event] = call.arguments;
  const helper = event && h3HelperName(callee, H3_INPUT_CALLS);
  if (helper) return { target: event, segment: `${helper}()` };
}

/** The path a read takes from its root binding: `(await c.req.json()).k` is c, ['req', 'json()', 'k']. */
function inputPath(node: Node): InputPath | undefined {
  const segments: string[] = [];
  let current: Node = ts.skipOuterExpressions(node);
  while (!ts.isIdentifier(current)) {
    if (ts.isAwaitExpression(current)) current = current.expression;
    else if (ts.isPropertyAccessExpression(current)) {
      segments.unshift(current.name.text);
      current = current.expression;
    } else if (ts.isElementAccessExpression(current)) {
      const key = current.argumentExpression;
      segments.unshift(ts.isStringLiteralLike(key) ? key.text : ANY_KEY);
      current = current.expression;
    } else if (ts.isNewExpression(current)) {
      // `new URL(request.url)` reads the same URL.
      const href = current.arguments?.[0];
      if (!href || !isUrlConstructor(current.expression)) return undefined;
      current = href;
    } else if (ts.isCallExpression(current)) {
      const read = accessorTarget(current);
      if (!read) return undefined;
      segments.unshift(read.segment);
      current = read.target;
    } else return undefined;
    current = ts.skipOuterExpressions(current);
  }
  return { root: current, segments };
}

/** Whether a call or `new URL(...)` is an input read the trace should follow to its root. */
function isInputRead(node: Node): boolean {
  return (ts.isCallExpression(node) || ts.isNewExpression(node)) && inputPath(node) !== undefined;
}

/** The field a call reads: 'limit' for `url.searchParams.get('limit')` or `getRouterParam(event, 'limit')`. */
function inputKey(node: Node): string | undefined {
  if (!ts.isCallExpression(node)) return undefined;
  const callee = ts.skipOuterExpressions(node.expression);
  const key = h3HelperName(callee, H3_INPUT_CALLS) ? node.arguments[1] : node.arguments[0];
  return key && ts.isStringLiteralLike(key) ? key.text : undefined;
}

function inputRootsFor(handler: FunctionWithBody, parameter: ParameterDeclaration): readonly string[] | undefined {
  const index = handler.parameters.indexOf(parameter);
  if (index === 1) return isNextRouteHandler(handler) ? NEXT_CONTEXT_INPUTS : undefined;
  if (index !== 0) return undefined;
  const kind = frameworkHandlerKind(handler);
  if (kind === 'koa') return KOA_INPUTS;
  if (kind === 'sveltekit' || kind === 'remix') return WEB_EVENT_INPUTS;
  if (kind === 'h3') return H3_INPUTS;
  if (kind === 'adonis') return ADONIS_INPUTS;
  if (isHonoHandler(handler)) return HONO_INPUTS;
  return isNextRouteHandler(handler) ? WEB_REQUEST_INPUTS : undefined;
}

// The path from the parameter to `root`: empty for the parameter itself and the keys of each nested
// binding, so `loader({ params: { id } })` connects `id` to `params`.
function parameterPath(name: BindingName, root: Identifier): string[] | undefined {
  if (ts.isIdentifier(name)) return name.text === root.text ? [] : undefined;
  if (ts.isObjectBindingPattern(name)) {
    for (const element of name.elements) {
      if (element.dotDotDotToken) continue;
      const key = element.propertyName ?? element.name;
      if (!ts.isIdentifier(key)) continue;
      const inner = parameterPath(element.name, root);
      if (inner) return [key.text, ...inner];
    }
    return undefined;
  }
  if (ts.isArrayBindingPattern(name)) {
    for (const element of name.elements) {
      if (ts.isOmittedExpression(element) || element.dotDotDotToken) continue;
      const inner = parameterPath(element.name, root);
      if (inner) return inner;
    }
  }
  return undefined;
}

/** Whether reading `node` off `parameter` of `handler` reads raw client input. */
function isFrameworkRequestInput(handler: FunctionWithBody, parameter: ParameterDeclaration, node: Node): boolean {
  const roots = inputRootsFor(handler, parameter);
  const path = roots && inputPath(node);
  const prefix = path && bindingScopeOf(path.root) === handler ? parameterPath(parameter.name, path.root) : undefined;
  if (!roots || !path || !prefix) return false;
  const read = [...prefix, ...path.segments].join('.');
  return roots.some((root) => read === root || read.startsWith(`${root}.`));
}

function boundIdentifiers(name: BindingName): Identifier[] {
  if (ts.isIdentifier(name)) return [name];
  return name.elements.flatMap((element) => (ts.isOmittedExpression(element) ? [] : boundIdentifiers(element.name)));
}

/** Binding identifiers for client data in a destructured first parameter: `request` in `({ request, locals })`. */
function destructuredRequestBindings(handler: FunctionWithBody): Identifier[] {
  const pattern = handler.parameters[0]?.name;
  const kind = frameworkHandlerKind(handler);
  if (
    !pattern ||
    !ts.isObjectBindingPattern(pattern) ||
    (kind !== 'sveltekit' && kind !== 'remix' && kind !== 'adonis')
  )
    return [];
  return pattern.elements.flatMap((element) => {
    if (element.dotDotDotToken) return [];
    const key = element.propertyName ?? element.name;
    return ts.isIdentifier(key) && DESTRUCTURED_REQUEST_FIELDS.has(key.text) ? boundIdentifiers(element.name) : [];
  });
}

export { inputPath, isInputRead, inputKey, isFrameworkRequestInput, destructuredRequestBindings };
