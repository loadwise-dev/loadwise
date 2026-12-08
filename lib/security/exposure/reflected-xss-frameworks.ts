// reflected-xss-response for Hono, the Web `Response`, h3 and NestJS: request data placed into markup
// that these frameworks send back as HTML.
import { ts } from '../../performance/engine/compiler.js';
import { isHonoHandler } from '../../performance/request/request-handlers.js';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../auth-crypto/shared.js';
import { declaredTypeImport, importedFrom } from '../bindings.js';
import { returnedExpressions } from '../taint/summaries.js';
import { unwrap } from './literals.js';
import { namedHonoParameterModel } from './reflected-hono-route.js';
import { checkBody } from './reflected-xss.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Decorator,
  Expression,
  FunctionLikeDeclaration,
  MethodDeclaration,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  ReturnStatement,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, TaintParameterModel, Trace } from '../../shared/types.js';

type MediaType = 'html' | 'other';

// h3 1.x sends a returned string as `text/html`; 2.x sends it as `text/plain`, so a plain `h3` import
// stays contextual. Nitro 2 (and Nuxt) bundle h3 1.x.
const h3Modules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const h3HandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
const h3SingleHeaderSetters = new Set(['setHeader', 'setResponseHeader']);
const h3HeaderChanges = new Set([
  ...h3SingleHeaderSetters,
  'setHeaders',
  'setResponseHeaders',
  'appendHeader',
  'appendHeaders',
  'appendResponseHeader',
  'appendResponseHeaders',
  'defaultContentType',
  'clearResponseHeaders',
  'removeResponseHeader',
]);
const nestRouteDecorators = new Set(['Get', 'Post', 'Put', 'Patch', 'Delete', 'All', 'Head', 'Options', 'Search']);
// These send something other than the returned value, or hand the response to the method.
const nestOtherResponses = new Set(['Render', 'Redirect', 'Sse']);
const nestResponseParameters = new Set(['Res', 'Response']);

function mediaTypeOf(value: Expression | undefined): MediaType | undefined {
  const literal = value && unwrap(value);
  if (!literal || !ts.isStringLiteralLike(literal)) return;
  const media = literal.text.split(';', 1)[0].trim().toLowerCase();
  // HTTP media types use the RFC 9110 token grammar for both names.
  if (!/^[a-z0-9!#$%&'*+.^_`|~-]+\/[a-z0-9!#$%&'*+.^_`|~-]+$/.test(media)) return;
  return media === 'text/html' ? 'html' : 'other';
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
function isEscapingMarkup(node: Expression, checker: CheckerAdapter): boolean {
  if (ts.isTaggedTemplateExpression(node)) {
    const tag = importedMember(node.tag, checker);
    return tag?.module === 'hono/html' && tag.exported === 'html';
  }
  return ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node) || ts.isJsxFragment(node);
}

// A sink that always sends HTML: request data in it needs no literal markup around it.
function checkHtmlBody(
  body: Expression | undefined,
  context: SecurityRuleContext,
  parameterModel?: TaintParameterModel,
) {
  if (!body) return;
  const value = unwrap(body);
  if (isEscapingMarkup(value, context.checker)) return;
  if (ts.isTaggedTemplateExpression(value)) {
    checkBody(value.template, context, { markupOptional: true, parameterModel });
    return;
  }
  checkBody(value, context, {
    isDirect: (value, traced) => isDirectSource(value, traced, context.checker),
    markupOptional: true,
    parameterModel,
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
  if (ts.isIdentifier(node)) {
    const binding = importedFrom(node, checker);
    return binding && h3Modules.has(binding.module) ? binding.exported : undefined;
  }
  const member = staticMemberName(node);
  if (!member || (member !== 'send' && !h3HandlerFactories.has(member) && !h3HeaderChanges.has(member))) return;
  const binding = importedMember(node, checker);
  return binding && h3Modules.has(binding.module) ? binding.exported : undefined;
}

function h3ContentTypeChanges(handler: FunctionLikeDeclaration, checker: CheckerAdapter): CallExpression[] {
  const changes: CallExpression[] = [];
  function visit(node: Node): void {
    if (node !== handler && ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node)) {
      const exported = h3Export(node.expression, checker);
      if (exported && h3HeaderChanges.has(exported)) {
        const name = node.arguments[1] && unwrap(node.arguments[1]);
        const unrelatedHeader =
          (h3SingleHeaderSetters.has(exported) || exported === 'appendHeader' || exported === 'appendResponseHeader') &&
          name &&
          ts.isStringLiteralLike(name) &&
          name.text.toLowerCase() !== 'content-type';
        if (!unrelatedHeader) changes.push(node);
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(handler);
  return changes;
}

function h3ReturnMediaType(
  handler: FunctionLikeDeclaration,
  returned: Expression,
  changes: readonly CallExpression[],
  checker: CheckerAdapter,
): MediaType | undefined {
  if (changes.length !== 1 || !handler.body || !ts.isBlock(handler.body)) return;
  const [change] = changes;
  const statement = change.parent;
  const returnStatement = returned.parent;
  if (
    !ts.isExpressionStatement(statement) ||
    statement.parent !== handler.body ||
    returnStatement.parent !== handler.body ||
    !ts.isReturnStatement(returnStatement) ||
    statement.getStart() >= returnStatement.getStart()
  )
    return;
  const header = h3Export(change.expression, checker);
  const [event, name, value] = change.arguments;
  const parameter = handler.parameters[0];
  if (
    !header ||
    !h3SingleHeaderSetters.has(header) ||
    !event ||
    !parameter ||
    checker.getSymbolAtLocation(unwrap(event))?.valueDeclaration !== parameter ||
    !name ||
    !ts.isStringLiteralLike(name) ||
    name.text.toLowerCase() !== 'content-type'
  )
    return;
  return mediaTypeOf(value);
}

function checkContextualReturn(returned: Expression, context: SecurityRuleContext): void {
  const type = context.checker.getTypeAtLocation(unwrap(returned));
  const knownText = Boolean(type.flags & ts.TypeFlags.StringLike);
  checkBody(returned, context, { markupOptional: knownText });
}

function h3HandlerFunction(
  argument: Expression | undefined,
  checker: CheckerAdapter,
): FunctionLikeDeclaration | undefined {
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
  if (!handler) return;
  const changes = h3ContentTypeChanges(handler, context.checker);
  for (const returned of returnedExpressions(handler) ?? []) {
    const media = h3ReturnMediaType(handler, returned, changes, context.checker);
    if (media === 'html') checkHtmlBody(returned, context);
    else if (media !== 'other') checkContextualReturn(returned, context);
  }
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'html') {
    if (isHonoContext(callee.expression, context.checker)) checkHtmlBody(call.arguments[0], context);
    else {
      const model = namedHonoParameterModel(callee.expression, context.checker);
      if (model) checkHtmlBody(call.arguments[0], context, model);
    }
    return;
  }
  const exported = h3Export(callee, context.checker);
  if (exported === 'send' && mediaTypeOf(call.arguments[2]) === 'html') checkHtmlBody(call.arguments[1], context);
  else if (exported && h3HandlerFactories.has(exported)) checkH3Handler(call, context);
}

function combineContentTypes(values: readonly (MediaType | undefined)[]): MediaType | 'ambiguous' | undefined {
  return values.length > 1 && values.some((value) => value !== 'other') ? 'ambiguous' : values[0];
}

function objectContentTypeKeys(headers: ObjectLiteralExpression): Set<string> {
  const keys = new Set<string>();
  const pending = [headers];
  for (const literal of pending) {
    for (const property of literal.properties) {
      const key = staticPropertyName(property.name);
      if (key?.toLowerCase() === 'content-type') keys.add(key);
      if (!ts.isSpreadAssignment(property)) continue;
      const spread = unwrap(property.expression);
      if (ts.isObjectLiteralExpression(spread)) pending.push(spread);
    }
  }
  return keys;
}

function headerMediaType(headers: Expression | undefined): MediaType | 'ambiguous' | undefined {
  const literal = headers && unwrap(headers);
  if (!literal) return;
  if (ts.isArrayLiteralExpression(literal)) return tupleHeaderMediaType(literal);
  if (!ts.isObjectLiteralExpression(literal)) return;
  const values = [...objectContentTypeKeys(literal)].map((key) => {
    const property = effectiveProperty(literal, key, { guardSpreadGetters: true });
    return property && property !== 'unknown' && ts.isPropertyAssignment(property)
      ? mediaTypeOf(property.initializer)
      : undefined;
  });
  return combineContentTypes(values);
}

function tupleContentTypeValue(entry: Expression): Expression | undefined {
  const pair = unwrap(entry);
  if (!ts.isArrayLiteralExpression(pair) || pair.elements.length !== 2) return;
  const key = unwrap(pair.elements[0]);
  if (ts.isStringLiteralLike(key) && key.text.toLowerCase() === 'content-type') return pair.elements[1];
}

function tupleHeaderMediaType(headers: ArrayLiteralExpression): MediaType | 'ambiguous' | undefined {
  const matches: (MediaType | undefined)[] = [];
  const pending = [headers];
  for (const literal of pending) {
    for (const entry of literal.elements) {
      const spread = ts.isSpreadElement(entry) ? unwrap(entry.expression) : undefined;
      if (spread && ts.isArrayLiteralExpression(spread)) {
        pending.push(spread);
        continue;
      }
      const value = tupleContentTypeValue(entry);
      if (value) matches.push(mediaTypeOf(value));
    }
  }
  return combineContentTypes(matches);
}

function checkNew(node: NewExpression, context: SecurityRuleContext) {
  if (!isUnshadowedGlobal(unwrap(node.expression), 'Response', context.checker)) return;
  const [body, init] = node.arguments ?? [];
  const options = init && unwrap(init);
  if (!body || !options || !ts.isObjectLiteralExpression(options)) return;
  const headers = effectiveProperty(options, 'headers', { guardSpreadGetters: true });
  if (!headers || headers === 'unknown' || !ts.isPropertyAssignment(headers)) return;
  const media = headerMediaType(headers.initializer);
  if (media === 'html') checkHtmlBody(body, context);
  else if (media === 'ambiguous') checkContextualReturn(body, context);
}

function nestDecorator(decorator: Decorator, checker: CheckerAdapter) {
  const expression = decorator.expression;
  if (!ts.isCallExpression(expression) || !ts.isIdentifier(expression.expression)) return;
  const binding = importedFrom(expression.expression, checker);
  if (binding?.module !== '@nestjs/common') return;
  return { name: binding.exported ?? expression.expression.text, arguments: expression.arguments };
}

// `@Res({ passthrough: true })` still lets NestJS send the returned value.
function isPassthrough(options: Expression | undefined, checker: CheckerAdapter): boolean | undefined {
  if (!options) return false;
  const value = unwrap(options);
  if (ts.isIdentifier(value)) {
    const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
    const references = referencesOf(declaration.name, declaration.getSourceFile(), checker);
    if (references.some((reference) => reference !== value)) return;
  }
  const literal = ts.isIdentifier(value) ? constInitializer(value, checker) : value;
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  const property = effectiveProperty(literal, 'passthrough', { guardSpreadGetters: true });
  if (!property) return false;
  if (property === 'unknown' || !ts.isPropertyAssignment(property)) return;
  const enabled = unwrap(property.initializer);
  if (enabled.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (enabled.kind === ts.SyntaxKind.FalseKeyword) return false;
}

// The content type a NestJS route method declares: `html` or `other` from a literal `@Header`,
// `undefined` with no `@Header` or a computed value, and `false` when the method is not a route that sends its return value.
function nestContentType(method: MethodDeclaration, checker: CheckerAdapter): MediaType | undefined | false {
  const decorators = (ts.getDecorators(method) ?? []).map((decorator) => nestDecorator(decorator, checker));
  if (!decorators.some((decorator) => decorator && nestRouteDecorators.has(decorator.name))) return false;
  if (decorators.some((decorator) => decorator && nestOtherResponses.has(decorator.name))) return false;
  let unknownPassthrough = false;
  for (const parameter of method.parameters) {
    for (const decorator of ts.getDecorators(parameter) ?? []) {
      const nest = nestDecorator(decorator, checker);
      if (!nest) continue;
      if (
        nest.name === 'Next' &&
        method.body &&
        ts.isIdentifier(parameter.name) &&
        referencesOf(parameter.name, method.body, checker).length > 0
      )
        return false;
      if (!nestResponseParameters.has(nest.name)) continue;
      const passthrough = isPassthrough(nest.arguments[0], checker);
      if (passthrough === false) return false;
      if (passthrough === undefined) unknownPassthrough = true;
    }
  }
  let contentType: MediaType | undefined;
  for (const decorator of decorators) {
    const name = decorator?.name === 'Header' && decorator.arguments[0] && unwrap(decorator.arguments[0]);
    if (name && ts.isStringLiteralLike(name) && name.text.toLowerCase() === 'content-type')
      contentType = mediaTypeOf(decorator.arguments[1]);
  }
  return contentType === 'html' && unknownPassthrough ? undefined : contentType;
}

// A NestJS route that returns a string: Express sends it as HTML unless `@Header` says otherwise, and
// the Fastify adapter sends it as plain text, so only an explicit HTML header is reported by default.
function checkReturn(statement: ReturnStatement, context: SecurityRuleContext) {
  const returned = statement.expression;
  const method = returned && ts.findAncestor(statement.parent, ts.isFunctionLike);
  if (!method || !ts.isMethodDeclaration(method)) return;
  const contentType = nestContentType(method, context.checker);
  if (contentType === 'html') checkHtmlBody(returned, context);
  else if (contentType === undefined) checkContextualReturn(returned, context);
}

export { checkCall, checkNew, checkReturn };
