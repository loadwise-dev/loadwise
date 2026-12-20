import { ts } from '../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticPropertyName,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { referencesOf } from './auth-crypto/shared.js';
import { importedFrom } from './bindings.js';
import { agentRedirectClient, otherRedirectClient } from './redirect-clients.js';
import { configuredHostReason, followsConfiguredHost } from './request-forgery/configured-host.js';
import { guardedDispatcherReason, usesGuardedDispatcher } from './request-forgery/guarded-dispatcher.js';
import type { CallExpression, Expression, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';

const methods = new Set(['get', 'head', 'options', 'delete', 'post', 'put', 'patch', 'request']);
const axiosBodyMethods = new Set(['post', 'put', 'patch', 'postForm', 'putForm', 'patchForm']);
const navigationParameter =
  /^(?:to|link|url|uri|host|hostname|origin|endpoint|(?:next|destination|target|redirect|return|callback|continue|forward).*)$/i;
const queryDataReason =
  'The request has a fixed HTTP destination and only known encoded query fields vary. Confirm the endpoint does not use those fields to select a redirect.';
const pathDataReason =
  'The request has a fixed HTTP destination and only whole path segments and known encoded query fields vary. Confirm the endpoint does not use those values to select a redirect.';
const navigationQuery =
  /[?&](?:to|link|url|uri|host|origin|next|destination|target|redirect|return|callback|continue|forward)\w*=/i;
const fixedHostReason =
  'The code or its configuration fixes the request host; only path or query values come from input. Confirm the host does not redirect based on those values.';
const pathSegmentField = 'path segment';
const originPrefix = /^https?:\/\/[^/?#\\@\s]+/i;

// Fetch options that change neither the destination nor whether redirects are followed.
// `next` is Next.js's caching option.
const destinationNeutralFetchOptions = new Set([
  'headers',
  'body',
  'signal',
  'cache',
  'credentials',
  'keepalive',
  'next',
]);
const maxFixedValueDepth = 8;

interface QueryField {
  name: string;
  value: Expression;
}

function option(object: ObjectLiteralExpression, name: string) {
  const property = effectiveProperty(object, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  if (ts.isPropertyAssignment(property)) return unwrapExpression(property.initializer);
}

// Only a literal (possibly behind an immutable scalar binding) proves that redirects are disabled.
function scalar(expression: Expression | undefined, context: SecurityRuleContext) {
  let value = expression && unwrapExpression(expression);
  const seen = new Set<Expression>();
  while (value && ts.isIdentifier(value)) {
    if (seen.has(value)) return;
    seen.add(value);
    const declaration = symbolOf(value, context.checker)?.valueDeclaration;
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
    )
      return;
    value = declaration.initializer && unwrapExpression(declaration.initializer);
  }
  return value;
}

// A value the code fixes without request input: literals, templates of fixed parts, const chains to them and imported
// constants such as a configured app origin (`${WEBAPP_URL}/callback`).
function isFixedValue(expression: Expression, context: SecurityRuleContext, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (depth >= maxFixedValueDepth) return false;
  if (ts.isStringLiteralLike(value)) return true;
  if (ts.isTemplateExpression(value))
    return value.templateSpans.every((span) => isFixedValue(span.expression, context, depth + 1));
  if (!ts.isIdentifier(value)) return false;
  if (importedFrom(value, context.checker)?.module) return true;
  const initializer = constInitializer(value, context.checker);
  return initializer !== undefined && isFixedValue(initializer, context, depth + 1);
}

// Got skips an undefined override and keeps the earlier configuration's value.
function isKnownUndefined(expression: Expression, context: SecurityRuleContext) {
  const value = unwrapExpression(expression);
  return ts.isVoidExpression(value) || isUnshadowedGlobal(value, 'undefined', context.checker);
}

function clientCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrapExpression(call.expression);
  if (isUnshadowedGlobal(callee, 'fetch', context.checker)) return { client: 'fetch', method: 'fetch' };
  // ky and superagent also accept static bracket calls such as `ky['get'](url)`.
  const bracket = ts.isElementAccessExpression(callee);
  const receiver = ts.isPropertyAccessExpression(callee) || bracket ? callee.expression : callee;
  const binding = importedFrom(receiver, context.checker);
  if (!binding?.module) return agentRedirectClient(call, context);
  if (binding.module === 'ky' || binding.module === 'superagent') return otherRedirectClient(call, context);
  if (bracket) return;
  const member = ts.isPropertyAccessExpression(callee);
  const namespace =
    binding.exported === '*' ||
    binding.exported === 'default' ||
    (binding.module === 'got' && binding.exported === 'got');
  if (member && !namespace) return;
  const method = member ? callee.name.text : binding.exported;
  if (!method) return;
  if ((binding.module === 'undici' && method === 'fetch') || (binding.module === 'node-fetch' && method === 'default'))
    return { client: 'fetch', method: 'fetch' };
  if (binding.module !== 'axios' && binding.module !== 'got') return;
  if (
    method !== 'default' &&
    method !== '*' &&
    !(binding.module === 'got' && method === 'got') &&
    !methods.has(method) &&
    !(binding.module === 'axios' && axiosBodyMethods.has(method))
  )
    return;
  return { client: binding.module, method };
}

// An options object written inline or held in a `const` object literal. A named object only counts
// when every other use passes it straight to an HTTP client, so no write or helper can change it.
function configObject(expression: Expression | undefined, context: SecurityRuleContext) {
  const value = expression && unwrapExpression(expression);
  if (!value || ts.isObjectLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value)) return value;
  const initializer = constInitializer(value, context.checker);
  if (!initializer || !ts.isObjectLiteralExpression(initializer)) return value;
  const declaration = ts.findAncestor(initializer, ts.isVariableDeclaration);
  if (!declaration || !ts.isIdentifier(declaration.name)) return value;
  const passedToClient = (reference: Expression) => {
    const call = reference.parent;
    return ts.isCallExpression(call) && call.arguments.includes(reference) && clientCall(call, context) !== undefined;
  };
  const uses = referencesOf(declaration.name, value.getSourceFile(), context.checker);
  return uses.every(passedToClient) ? initializer : value;
}

// The fields of an object literal passed to URLSearchParams. A spread of `condition && { name: value }`
// or `condition ? { name: value } : {}` adds fields with fixed names too.
function plainQueryFields(fields: ObjectLiteralExpression): QueryField[] | undefined {
  const result: QueryField[] = [];
  for (const property of fields.properties) {
    if (ts.isSpreadAssignment(property)) {
      const conditional = conditionalFields(property.expression);
      if (!conditional) return;
      result.push(...conditional);
      continue;
    }
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    const name = staticPropertyName(property.name);
    if (name === undefined) return;
    result.push({ name, value: ts.isPropertyAssignment(property) ? property.initializer : property.name });
  }
  return result;
}

function conditionalFields(expression: Expression): QueryField[] | undefined {
  const value = unwrapExpression(expression);
  const branches =
    ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken
      ? [value.right]
      : ts.isConditionalExpression(value)
        ? [value.whenTrue, value.whenFalse]
        : undefined;
  if (!branches) return;
  const result: QueryField[] = [];
  for (const branch of branches) {
    const object = unwrapExpression(branch);
    if (!ts.isObjectLiteralExpression(object)) return;
    const found = plainQueryFields(object);
    if (!found) return;
    result.push(...found);
  }
  return result;
}

// `new URLSearchParams({...})` or its `.toString()`: values are percent-encoded and the names are fixed.
function encodedQueryObject(expression: Expression, context: SecurityRuleContext): QueryField[] | undefined {
  const value = unwrapExpression(expression);
  const { checker } = context;
  let receiver = value;
  if (ts.isCallExpression(value)) {
    if (value.arguments.length !== 0) return;
    const method = unwrapExpression(value.expression);
    if (!ts.isPropertyAccessExpression(method) || method.name.text !== 'toString') return;
    receiver = unwrapExpression(method.expression);
  }
  const constructor = ts.isIdentifier(receiver) ? constInitializer(receiver, checker) : receiver;
  if (!constructor || !ts.isNewExpression(constructor) || constructor.arguments?.length !== 1) return;
  if (!isUnshadowedGlobal(unwrapExpression(constructor.expression), 'URLSearchParams', checker)) return;
  if (ts.isIdentifier(receiver)) {
    const declaration = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
    const creation = declaration && ts.findAncestor(declaration, ts.isVariableStatement);
    const use = ts.findAncestor(receiver, ts.isStatement);
    // A fresh builder consumed in the following statement cannot have been mutated by an earlier use.
    if (
      !creation ||
      creation.declarationList.declarations.length !== 1 ||
      !use ||
      creation.parent !== use.parent ||
      creation.end !== use.pos ||
      referencesOf(receiver, use, checker).length
    )
      return;
  }
  const fields = unwrapExpression(constructor.arguments[0]);
  return ts.isObjectLiteralExpression(fields) ? plainQueryFields(fields) : undefined;
}

// A slash before and a slash or query start after make the span a whole path segment that is not the
// path's tail. Only percent-encoding stops the value itself from adding a `?`, `#` or `/`.
function isWholePathSegment(before: string, after: string) {
  return before.endsWith('/') && (after.startsWith('/') || after.startsWith('?'));
}

// The argument of `encodeURIComponent(value)`, the one call that escapes every URL delimiter.
function encodedValue(expression: Expression, context: SecurityRuleContext): Expression | undefined {
  const encoded = unwrapExpression(expression);
  if (!ts.isCallExpression(encoded) || encoded.arguments.length !== 1) return;
  if (!isUnshadowedGlobal(unwrapExpression(encoded.expression), 'encodeURIComponent', context.checker)) return;
  return encoded.arguments[0];
}

interface TemplateFields {
  fields: QueryField[];
  hasPathSegment: boolean;
}

// The values of a template with a fixed http(s) origin: whole path segments, then a query made of
// `name=${encodeURIComponent(value)}` pairs or one URLSearchParams object.
function templateFields(expression: Expression, context: SecurityRuleContext): TemplateFields | undefined {
  const template = scalar(expression, context);
  if (!template || !ts.isTemplateExpression(template)) return;
  const origin = originPrefix.exec(template.head.text);
  if (!origin) return;
  const fields: QueryField[] = [];
  let text = template.head.text.slice(origin[0].length);
  let inQuery = false;
  const spans = template.templateSpans;
  for (const [index, span] of spans.entries()) {
    if (text.includes('#')) return;
    const queryStart = inQuery ? -1 : text.indexOf('?');
    if (queryStart >= 0) {
      inQuery = true;
      text = text.slice(queryStart);
    }
    const isLast = index === spans.length - 1;
    const encoded = encodedValue(span.expression, context);
    if (!inQuery) {
      if (!encoded || !isWholePathSegment(text, span.literal.text)) return;
      fields.push({ name: pathSegmentField, value: encoded });
    } else if (text === '?' && isLast && span.literal.text === '') {
      const object = encodedQueryObject(span.expression, context);
      if (!object) return;
      fields.push(...object);
    } else {
      const name = /^[?&]([A-Za-z_][\w.-]*)=$/.exec(text)?.[1];
      if (!name || !encoded) return;
      fields.push({ name, value: encoded });
    }
    text = span.literal.text;
  }
  if (text.includes('#') || (inQuery && text !== '')) return;
  return { fields, hasPathSegment: fields.some(({ name }) => name === pathSegmentField) };
}

function redirectPolicyKey(client: string) {
  if (client === 'axios') return 'maxRedirects';
  return client === 'got' ? 'followRedirect' : 'redirect';
}

function disablesRedirects(client: string, value: Expression | undefined) {
  if (!value) return false;
  if (client === 'axios') return ts.isNumericLiteral(value) && Number(value.text) === 0;
  if (client === 'got') return value.kind === ts.SyntaxKind.FalseKeyword;
  return client === 'fetch' && ts.isStringLiteralLike(value) && ['manual', 'error'].includes(value.text);
}

function hasDestinationNeutralOptions(call: CallExpression, client: string) {
  const options = call.arguments[1];
  if (!options) return true;
  return (
    client === 'fetch' &&
    ts.isObjectLiteralExpression(options) &&
    options.properties.every(
      (property) =>
        ts.isPropertyAssignment(property) &&
        (staticPropertyName(property.name) === 'method'
          ? ts.isStringLiteralLike(property.initializer)
          : destinationNeutralFetchOptions.has(staticPropertyName(property.name) ?? '')),
    )
  );
}

export function checkSsrfRedirectCall(call: CallExpression, context: SecurityRuleContext) {
  const target = clientCall(call, context);
  if (!target || !call.arguments[0]) return;
  const first = configObject(call.arguments[0], context);
  const configFirst =
    first && (target.client === 'axios' || target.client === 'got') && ts.isObjectLiteralExpression(first);
  const url = configFirst ? option(first, 'url') : first;
  if (!url || ts.isStringLiteralLike(url)) return;
  const index = target.client === 'axios' && axiosBodyMethods.has(target.method) ? 2 : 1;
  const secondArgument = target.client === 'superagent' ? undefined : call.arguments[index];
  // Got merges the second options object after the first, so it takes precedence.
  const configs = [configObject(secondArgument, context), configFirst ? first : undefined];
  const setting = (key: string) => {
    for (const config of configs) {
      const value = config && ts.isObjectLiteralExpression(config) ? option(config, key) : undefined;
      if (!value || isKnownUndefined(value, context)) continue;
      return scalar(value, context);
    }
  };
  const gotBudget = target.client === 'got' ? setting('maxRedirects') : undefined;
  if (
    disablesRedirects(target.client, setting(redirectPolicyKey(target.client))) ||
    (gotBudget && ts.isNumericLiteral(gotBudget) && Number(gotBudget.text) === 0)
  )
    return;
  const template = templateFields(url, context);
  const fields = template?.fields;
  const traces = fields?.map(({ name, value }) => ({ name, trace: context.taint.trace(value, 'url') }));
  const navigation = traces?.find(({ name, trace }) => trace && navigationParameter.test(name));
  const unresolvedNavigation = fields?.some(
    ({ name, value }) => navigationParameter.test(name) && !isFixedValue(value, context),
  );
  // Options on clients such as Axios and Got can contribute independent query fields.
  const simpleOptions = hasDestinationNeutralOptions(call, target.client);
  const trace = navigation?.trace ?? context.taint.trace(url, 'url') ?? traces?.find(({ trace }) => trace)?.trace;
  if (!trace) return;
  const dataReason =
    fields && !navigation && !unresolvedNavigation && simpleOptions && !configFirst
      ? template.hasPathSegment
        ? pathDataReason
        : queryDataReason
      : undefined;
  // A raw `pathname` can start with `//` and name another host; a navigation field, or a spread of input
  // into the query, can carry a whole URL for the host to redirect to.
  const control = context.taint.urlControl(url);
  const urlText = url.getText();
  const followsExplicitly = setting(redirectPolicyKey(target.client)) !== undefined;
  const hostFixed =
    !followsExplicitly &&
    control?.part === 'path' &&
    !control.rawPathname &&
    !navigation &&
    !unresolvedNavigation &&
    !navigationQuery.test(urlText) &&
    !urlText.includes('...');
  const redirectReason =
    (usesGuardedDispatcher(call, context) ? guardedDispatcherReason : undefined) ??
    dataReason ??
    (followsConfiguredHost(url, context) ? configuredHostReason : undefined) ??
    (hostFixed ? fixedHostReason : undefined);
  context.report(
    call,
    'ssrf-redirect-bypass',
    'This request uses a request-derived URL without a visible policy disabling automatic redirects. Check each redirect destination or disable automatic redirects for this client.',
    redirectReason,
    { taint: trace },
  );
}
