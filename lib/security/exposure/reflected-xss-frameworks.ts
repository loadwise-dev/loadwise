// reflected-xss-response for Hono, the Web `Response`, h3 and NestJS: request data placed into markup
// that these frameworks send back as HTML.
import { ts } from '../../performance/engine/compiler.js';
import { isHonoHandler } from '../../performance/request/request-handlers.js';
import { constInitializer, isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { declaredTypeImport, importedFrom } from '../bindings.js';
import { returnedExpressions } from '../taint/summaries.js';
import { unwrap } from './literals.js';
import { checkBody } from './reflected-xss.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Decorator,
  Expression,
  MethodDeclaration,
  NewExpression,
  Node,
  ReturnStatement,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, Trace } from '../../shared/types.js';

type MediaType = 'html' | 'other';

// h3 1.x sends a returned string as `text/html`; 2.x sends it as `text/plain`, so a plain `h3` import
// stays contextual. Nitro 2 (and Nuxt) bundle h3 1.x.
const h3Modules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const h3HandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
// A header write in the handler may replace h3's default content type.
const headerWrite = /^(?:set|append)\w*headers?$|^defaultcontenttype$/i;
const nestRouteDecorators = new Set(['Get', 'Post', 'Put', 'Patch', 'Delete', 'All', 'Head', 'Options', 'Search']);
// These send something other than the returned value, or hand the response to the method.
const nestOtherResponses = new Set(['Render', 'Redirect', 'Sse']);
const nestResponseParameters = new Set(['Res', 'Response', 'Next']);

function mediaTypeOf(value: Expression | undefined): MediaType | undefined {
  const literal = value && unwrap(value);
  if (!literal || !ts.isStringLiteralLike(literal)) return;
  return literal.text.split(';', 1)[0].trim().toLowerCase() === 'text/html' ? 'html' : 'other';
}

// The value is the traced request read itself, a field of it, or an immutable alias, with no call in
// between that could escape it.
function isDirectSource(value: Expression, traced: Trace, checker: CheckerAdapter): boolean {
  if (traced.hops !== 0 || traced.whole) return false;
  let current = unwrap(value);
  const seen = new Set<Node>();
  while (!seen.has(current)) {
    seen.add(current);
    if (current === traced.sourceNode) return true;
    if (ts.isPropertyAccessExpression(current)) current = unwrap(current.expression);
    else if (ts.isElementAccessExpression(current) && ts.isStringLiteralLike(current.argumentExpression))
      current = unwrap(current.expression);
    else if (ts.isIdentifier(current)) {
      if (checker.getSymbolAtLocation(current)?.valueDeclaration === traced.sourceNode) return true;
      const initializer = constInitializer(current, checker);
      if (!initializer) return false;
      current = unwrap(initializer);
    } else return false;
  }
  return false;
}

// Hono's `html` tagged template and JSX escape what they interpolate.
function isEscapingMarkup(node: Expression): boolean {
  return (
    ts.isTaggedTemplateExpression(node) ||
    ts.isJsxElement(node) ||
    ts.isJsxSelfClosingElement(node) ||
    ts.isJsxFragment(node)
  );
}

// A sink that always sends HTML: request data in it needs no literal markup around it.
function checkHtmlBody(body: Expression | undefined, context: SecurityRuleContext) {
  if (!body || isEscapingMarkup(unwrap(body))) return;
  checkBody(body, context, {
    isDirect: (value, traced) => isDirectSource(value, traced, context.checker),
    markupOptional: true,
  });
}

// `c` in `app.get('/', (c) => …)` or a parameter typed as Hono's `Context`.
function isHonoContext(receiver: Expression, checker: CheckerAdapter): boolean {
  const node = unwrap(receiver);
  if (!ts.isIdentifier(node)) return false;
  const typed = declaredTypeImport(node, checker);
  if (typed?.module === 'hono' && typed.exported === 'Context') return true;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  return (
    declaration !== undefined &&
    ts.isParameter(declaration) &&
    declaration.parent.parameters[0] === declaration &&
    isHonoHandler(declaration.parent)
  );
}

function h3Export(callee: Expression, checker: CheckerAdapter): string | undefined {
  const node = unwrap(callee);
  if (!ts.isIdentifier(node)) return;
  const binding = importedFrom(node, checker);
  return binding && h3Modules.has(binding.module) ? (binding.exported ?? node.text) : undefined;
}

// Header writes in the handler body; nested functions are skipped, as they may never run.
function writesHeader(handler: Node): boolean {
  return Boolean(
    (function visit(node: Node): boolean | undefined {
      if (node !== handler && ts.isFunctionLike(node)) return;
      if (ts.isCallExpression(node)) {
        const callee = unwrap(node.expression);
        const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) && callee.text;
        if (name && headerWrite.test(name)) return true;
      }
      return ts.forEachChild(node, visit);
    })(handler),
  );
}

// `defineEventHandler((event) => \`<p>${getQuery(event).name}</p>\`)`: the returned string is HTML
// only on h3 1.x, so it is contextual.
function h3HandlerFunction(argument: Expression | undefined, checker: CheckerAdapter): Node | undefined {
  let handler = argument && unwrap(argument);
  if (handler && ts.isIdentifier(handler)) {
    const declaration = checker.getSymbolAtLocation(handler)?.valueDeclaration;
    if (declaration && ts.isFunctionDeclaration(declaration)) return declaration;
    const initializer = constInitializer(handler, checker);
    handler = initializer && unwrap(initializer);
  }
  return handler && (ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) ? handler : undefined;
}

function checkH3Handler(call: CallExpression, context: SecurityRuleContext) {
  const handler = h3HandlerFunction(call.arguments[0], context.checker);
  if (!handler || !ts.isFunctionLike(handler) || writesHeader(handler)) return;
  for (const returned of returnedExpressions(handler) ?? []) checkBody(returned, context);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    if (callee.name.text === 'html' && isHonoContext(callee.expression, context.checker))
      checkHtmlBody(call.arguments[0], context);
    return;
  }
  const exported = h3Export(callee, context.checker);
  if (exported === 'send' && mediaTypeOf(call.arguments[2]) === 'html') checkHtmlBody(call.arguments[1], context);
  else if (exported && h3HandlerFactories.has(exported)) checkH3Handler(call, context);
}

function headerValue(headers: Expression | undefined, name: string): Expression | undefined {
  const literal = headers && unwrap(headers);
  if (literal && ts.isArrayLiteralExpression(literal)) return tupleHeaderValue(literal, name);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    const key =
      property.name && (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) && property.name.text;
    if (key && key.toLowerCase() === name && ts.isPropertyAssignment(property)) return property.initializer;
  }
}

// `[['Content-Type', 'text/html']]`
function tupleHeaderValue(headers: ArrayLiteralExpression, name: string): Expression | undefined {
  for (const element of headers.elements) {
    const pair = unwrap(element);
    if (!ts.isArrayLiteralExpression(pair) || pair.elements.length !== 2) continue;
    const key = unwrap(pair.elements[0]);
    if (ts.isStringLiteralLike(key) && key.text.toLowerCase() === name) return pair.elements[1];
  }
}

// `new Response(html, { headers: { 'Content-Type': 'text/html' } })` in Next, Remix and SvelteKit.
function checkNew(node: NewExpression, context: SecurityRuleContext) {
  if (!isUnshadowedGlobal(unwrap(node.expression), 'Response', context.checker)) return;
  const [body, init] = node.arguments ?? [];
  const contentType = headerValue(headerValue(init, 'headers'), 'content-type');
  if (mediaTypeOf(contentType) === 'html') checkHtmlBody(body, context);
}

function nestDecorator(decorator: Decorator, checker: CheckerAdapter) {
  const expression = decorator.expression;
  if (!ts.isCallExpression(expression) || !ts.isIdentifier(expression.expression)) return;
  const binding = importedFrom(expression.expression, checker);
  if (binding?.module !== '@nestjs/common') return;
  return { name: binding.exported ?? expression.expression.text, arguments: expression.arguments };
}

// `@Res({ passthrough: true })` still lets NestJS send the returned value.
function isPassthrough(options: Expression | undefined): boolean {
  const literal = options && unwrap(options);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return false;
  return literal.properties.some(
    (property) =>
      ts.isPropertyAssignment(property) &&
      ts.isIdentifier(property.name) &&
      property.name.text === 'passthrough' &&
      unwrap(property.initializer).kind === ts.SyntaxKind.TrueKeyword,
  );
}

// The content type a NestJS route method declares: `html` or `other` from a literal `@Header`,
// `undefined` with no `@Header` or a computed value, and `false` when the method is not a route that sends its return value.
function nestContentType(method: MethodDeclaration, checker: CheckerAdapter): MediaType | undefined | false {
  const decorators = (ts.getDecorators(method) ?? []).map((decorator) => nestDecorator(decorator, checker));
  if (!decorators.some((decorator) => decorator && nestRouteDecorators.has(decorator.name))) return false;
  if (decorators.some((decorator) => decorator && nestOtherResponses.has(decorator.name))) return false;
  const takesResponse = method.parameters.some((parameter) =>
    (ts.getDecorators(parameter) ?? []).some((decorator) => {
      const nest = nestDecorator(decorator, checker);
      return nest !== undefined && nestResponseParameters.has(nest.name) && !isPassthrough(nest.arguments[0]);
    }),
  );
  if (takesResponse) return false;
  let contentType: MediaType | undefined;
  for (const decorator of decorators) {
    const name = decorator?.name === 'Header' && decorator.arguments[0] && unwrap(decorator.arguments[0]);
    if (name && ts.isStringLiteralLike(name) && name.text.toLowerCase() === 'content-type')
      contentType = mediaTypeOf(decorator.arguments[1]);
  }
  return contentType;
}

// A NestJS route that returns a string: Express sends it as HTML unless `@Header` says otherwise, and
// the Fastify adapter sends it as plain text, so only an explicit HTML header is reported by default.
function checkReturn(statement: ReturnStatement, context: SecurityRuleContext) {
  const returned = statement.expression;
  const method = returned && ts.findAncestor(statement.parent, ts.isFunctionLike);
  if (!method || !ts.isMethodDeclaration(method)) return;
  const contentType = nestContentType(method, context.checker);
  if (contentType === 'html') checkHtmlBody(returned, context);
  else if (contentType === undefined) checkBody(returned, context);
}

export { checkCall, checkNew, checkReturn };
