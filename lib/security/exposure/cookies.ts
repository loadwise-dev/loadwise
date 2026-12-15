// cookie-missing-security-flags: a session, token or auth cookie set without httpOnly, secure or
// sameSite.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { cookieStoreDefaults, frameworkCookieWrite } from './cookie-frameworks.js';
import {
  unwrap,
  objectLiteralOf,
  findProperty,
  isFullyLiteral,
  isFalse,
  chainRootName,
  methodName,
} from './literals.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression, PropertyName } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import type { CookieDefaults, CookieWrite } from './cookie-frameworks.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const ruleId = 'cookie-missing-security-flags';
// Matched against each word of a name, so `sid` in residence or `access` in accessibility_mode do
// not count. Joined forms such as PHPSESSID, sessionid and jwttoken are whole words here; no ordinary
// word ends in "token".
const sensitiveNameWord =
  /^(?:[a-z]*sess(?:ions?)?(?:id)?|sid|[a-z]*tokens?|auth(?:entication|orization)?|jwt|refresh|access)\d*$/;
const acronymBoundary = /([A-Z])([A-Z][a-z])/g;
const camelCaseBoundary = /([a-z\d])([A-Z])/g;
const wordSeparator = /[^a-z\d]+/;
// Anti-forgery cookies are read by scripts on purpose.
const scriptReadableNamePattern = /csrf|xsrf/i;
const credentialNamePattern =
  /token|auth|jwt|refresh|access|secret|password|credential|(?:^|[_-])sid$|session(?:[_-]?id)?$/i;
const credentialValuePattern =
  /token|secret|password|passwd|pwd|credential|jwt|bearer|api[-_]?key|private[-_]?key|auth/i;
const responseNames = new Set(['res', 'response', 'reply']);
const sessionModules = new Set([
  'express-session',
  'cookie-session',
  '@fastify/session',
  '@fastify/secure-session',
  'koa-session',
]);
// cookie-session and koa-session read their flags from the options themselves; the other session
// libraries from `cookie`.
const flagsAtTopLevel = new Set(['cookie-session', 'koa-session']);
// These restore their default when an option is explicitly `undefined`.
const undefinedKeepsDefaultModules = new Set(['cookie-session', 'koa-session']);
const deploymentReason = 'Only secure or sameSite is missing; confirm how the deployment sets them.';

interface CookieFlagContext extends CookieDefaults {
  scriptReadable: boolean;
}

interface CookieAssessment {
  missing: string[];
  definite: boolean;
}

function nameOf(expression: Expression) {
  const node = unwrap(expression);
  if (!node) return '';
  if (ts.isStringLiteralLike(node) || ts.isIdentifier(node)) return node.text;
  if (ts.isTemplateExpression(node)) return node.head.text;
  if (ts.isPropertyAccessExpression(node)) return node.name.text;
  return '';
}

function isSensitiveName(name: string) {
  return name
    .replaceAll(acronymBoundary, '$1 $2')
    .replaceAll(camelCaseBoundary, '$1 $2')
    .toLowerCase()
    .split(wordSeparator)
    .some((word) => sensitiveNameWord.test(word));
}

function isSensitiveCookie(nameArgument: Expression, valueArgument: Expression | undefined) {
  return isSensitiveName(nameOf(nameArgument)) || Boolean(valueArgument && isSensitiveName(nameOf(valueArgument)));
}

function isNonPositiveLiteral(expression: Expression | undefined): boolean {
  const node = unwrap(expression);
  if (!node) return false;
  if (ts.isNumericLiteral(node)) return Number(node.text) <= 0;
  return (
    ts.isPrefixUnaryExpression(node) &&
    node.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(unwrap(node.operand))
  );
}

function isEpochDate(expression: Expression | undefined): boolean {
  const node = unwrap(expression);
  if (!node || !ts.isNewExpression(node) || !ts.isIdentifier(node.expression) || node.expression.text !== 'Date') {
    return false;
  }
  const first = node.arguments?.[0] && unwrap(node.arguments[0]);
  return Boolean(first && ts.isNumericLiteral(first) && Number(first.text) === 0);
}

// Clearing a cookie on logout (`res.cookie('sid', '', { maxAge: 0 })` or `expires: new Date(0)`)
// deletes the cookie rather than setting a session.
function isClearingCookie(valueArgument: Expression, options: ObjectLiteralExpression | undefined): boolean {
  const value = unwrap(valueArgument);
  if (
    (ts.isStringLiteralLike(value) && value.text === '') ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    (ts.isIdentifier(value) && value.text === 'undefined')
  ) {
    return true;
  }
  if (!options) return false;
  const maxAge = findProperty(options, 'maxAge');
  if (maxAge && isNonPositiveLiteral(maxAge.value)) return true;
  const expires = findProperty(options, 'expires');
  return Boolean(expires && isEpochDate(expires.value));
}

function isUndefinedLiteral(node: Node | undefined) {
  return Boolean(node && ts.isIdentifier(node) && node.text === 'undefined');
}

// `false`, or an explicit `undefined`, which overrides the library default and drops the attribute.
function isUnset(node: Node | undefined) {
  return isFalse(node) || isUndefinedLiteral(node);
}

// What a cookie options literal leaves out. A `...Default` is true where the library already sets
// that flag.
function assess(
  options: ObjectLiteralExpression | undefined,
  {
    httpOnlyDefault,
    secureDefault,
    secureForced,
    sameSiteDefault,
    undefinedKeepsDefault,
    scriptReadable,
  }: CookieFlagContext,
): CookieAssessment {
  const missing: string[] = [];
  let definite = false;
  // An `undefined` option the library replaces with its default counts as not given.
  const option = (name: string) => {
    const found = options && findProperty(options, name);
    return found && undefinedKeepsDefault && isUndefinedLiteral(found.value) ? undefined : found;
  };
  const httpOnly = option('httpOnly');
  if (!scriptReadable && (isUnset(httpOnly?.value) || (!httpOnly && !httpOnlyDefault))) {
    missing.push('httpOnly');
    definite = true;
  }
  const secure = option('secure');
  if (!secureForced && (isUnset(secure?.value) || (!secure && !secureDefault))) missing.push('secure');
  if (!secureForced && isFalse(secure?.value)) definite = true;
  const sameSite = option('sameSite');
  if (isUnset(sameSite?.value) || (!sameSite && !sameSiteDefault)) missing.push('sameSite');
  return { missing, definite };
}

const flagGuidance: Record<string, string> = {
  httpOnly: '`httpOnly: true` so scripts cannot read it',
  secure: '`secure: true` in production',
  sameSite: "`sameSite: 'lax'` or stricter",
};

function joinList(items: string[]) {
  if (items.length <= 1) return items[0] ?? '';
  return `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`;
}

export function isScriptReadableCookieName(expression: Expression): boolean {
  return scriptReadableNamePattern.test(nameOf(expression));
}

function isNullishLiteral(expression: Expression): boolean {
  const node = unwrap(expression);
  return node.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(node) && node.text === 'undefined');
}

function propertyNameOf(name: PropertyName): string {
  if (ts.isIdentifier(name) || ts.isStringLiteralLike(name) || ts.isNumericLiteral(name)) return name.text;
  if (ts.isComputedPropertyName(name)) return nameOf(name.expression);
  return '';
}

function isNonCredentialMetadataValue(expression: Expression): boolean {
  const node = unwrap(expression);
  if (credentialValuePattern.test(nameOf(node))) return false;
  if (!ts.isObjectLiteralExpression(node)) return true;
  for (const property of node.properties) {
    if (ts.isPropertyAssignment(property)) {
      const propName = propertyNameOf(property.name);
      if (credentialValuePattern.test(propName) || !isNonCredentialMetadataValue(property.initializer)) {
        return false;
      }
    } else if (ts.isShorthandPropertyAssignment(property) && credentialValuePattern.test(property.name.text)) {
      return false;
    } else if (ts.isSpreadAssignment(property) && !isNonCredentialMetadataValue(property.expression)) {
      return false;
    }
  }
  return true;
}

function isSerializedMetadata(expression: Expression | undefined, checker: CheckerAdapter, depth = 0): boolean {
  if (!expression || depth > 4) return false;
  const node = unwrap(expression);
  if (ts.isIdentifier(node)) {
    const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
    ) {
      return false;
    }
    return isSerializedMetadata(declaration.initializer, checker, depth + 1);
  }
  if (ts.isConditionalExpression(node)) {
    const whenTrueNullish = isNullishLiteral(node.whenTrue);
    const whenFalseNullish = isNullishLiteral(node.whenFalse);
    if (whenTrueNullish && whenFalseNullish) return false;
    return (
      (whenTrueNullish || isSerializedMetadata(node.whenTrue, checker, depth + 1)) &&
      (whenFalseNullish || isSerializedMetadata(node.whenFalse, checker, depth + 1))
    );
  }
  if (!ts.isCallExpression(node)) return false;
  const callee = unwrap(node.expression);
  if (ts.isIdentifier(callee) && callee.text === 'encodeURIComponent' && node.arguments.length >= 1) {
    return isSerializedMetadata(node.arguments[0], checker, depth + 1);
  }
  if (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'JSON' &&
    callee.name.text === 'stringify' &&
    node.arguments.length >= 1
  ) {
    return isNonCredentialMetadataValue(node.arguments[0]);
  }
  return false;
}

function isScriptReadableMetadataCookie(
  nameArgument: Expression,
  valueArgument: Expression,
  options: ObjectLiteralExpression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!options || !isFalse(findProperty(options, 'httpOnly')?.value)) return false;
  if (credentialNamePattern.test(nameOf(nameArgument))) return false;
  return isSerializedMetadata(valueArgument, checker);
}

function report(node: Node, context: SecurityRuleContext, assessment: CookieAssessment) {
  if (!assessment.missing.length) return;
  const flags = assessment.missing.join(', ');
  const guidance = joinList(assessment.missing.map((flag) => flagGuidance[flag] ?? flag));
  const message = `This session cookie is set without ${flags}. Add ${guidance}.`;
  context.report(node, ruleId, message, assessment.definite ? undefined : deploymentReason);
}

// `res.cookie(name, value, options)`, `reply.setCookie(...)`, `ctx.cookies.set(...)`, Next's
// `cookies().set(...)`, `cookie.serialize(...)`.
function cookieCallForm(call: CallExpression, context: SecurityRuleContext): CookieDefaults | undefined {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || call.arguments.length < 2) {
    return serializeForm(call, context);
  }
  const method = callee.name.text;
  const receiver = unwrap(callee.expression);
  if (method === 'cookie' && responseNames.has(chainRootName(receiver) ?? '')) return { httpOnlyDefault: false };
  if (method === 'setCookie') return { httpOnlyDefault: false };
  if (method === 'set') return cookieStoreDefaults(receiver, context);
  return serializeForm(call, context);
}

function serializeForm(call: CallExpression, context: SecurityRuleContext): CookieDefaults | undefined {
  if (call.arguments.length < 2) return;
  const callee = unwrap(call.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text !== 'serialize') return;
  const info = context.libraryCall(call);
  const isSerialize = info?.module === 'cookie' && (info.method === 'serialize' || info.exported === 'serialize');
  return isSerialize ? { httpOnlyDefault: false } : undefined;
}

function checkCookieWrite(write: CookieWrite, context: SecurityRuleContext) {
  const { name: nameArgument, value: valueArgument, options: optionsArgument } = write;
  if (!write.alwaysSensitive && (!nameArgument || !isSensitiveCookie(nameArgument, valueArgument))) return;
  let options: ObjectLiteralExpression | undefined;
  if (optionsArgument) {
    options = objectLiteralOf(optionsArgument, context.checker);
    if (!options || !isFullyLiteral(options)) return;
  }
  if (valueArgument && isClearingCookie(valueArgument, options)) return;
  const scriptReadable = Boolean(
    nameArgument &&
    (scriptReadableNamePattern.test(nameOf(nameArgument)) ||
      (valueArgument && isScriptReadableMetadataCookie(nameArgument, valueArgument, options, context.checker))),
  );
  report(write.node, context, assess(options, { ...write.defaults, scriptReadable }));
}

function checkCookieCall(call: CallExpression, context: SecurityRuleContext) {
  const framework = frameworkCookieWrite(call, context);
  if (framework) return checkCookieWrite(framework, context);
  const defaults = cookieCallForm(call, context);
  if (!defaults) return;
  const [name, value, options] = call.arguments;
  const callee = unwrap(call.expression);
  const node = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  checkCookieWrite({ node, name, value, options, defaults }, context);
}

function sessionOptions(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  let factory = ts.isIdentifier(callee) ? callee : undefined;
  let optionsArgument = call.arguments[0];
  const plugin = unwrap(call.arguments[0]);
  if (methodName(call) === 'register' && plugin && ts.isIdentifier(plugin)) {
    factory = plugin;
    optionsArgument = call.arguments[1];
  }
  const module = factory && importedFrom(factory, context.checker)?.module;
  if (!module || !sessionModules.has(module)) return;
  // koa-session takes `session(options, app)` and, in older code, `session(app, options)`.
  const options =
    objectLiteralOf(optionsArgument, context.checker) ??
    (module === 'koa-session' ? objectLiteralOf(call.arguments[1], context.checker) : undefined);
  return { options, module };
}

// Session middleware options: `session({ cookie: { secure: false } })`.
function checkSessionCall(call: CallExpression, context: SecurityRuleContext) {
  const session = sessionOptions(call, context);
  if (!session?.options || !isFullyLiteral(session.options)) return;
  const flagged = flagsAtTopLevel.has(session.module)
    ? { node: call, options: session.options }
    : (() => {
        const cookie = findProperty(session.options, 'cookie');
        if (!cookie && (session.module === 'express-session' || session.module === '@fastify/session'))
          return { node: call, options: undefined };
        const options = cookie && objectLiteralOf(cookie.value, context.checker);
        return options && { node: cookie.property, options };
      })();
  if (!flagged || (flagged.options && !isFullyLiteral(flagged.options))) return;
  const undefinedKeepsDefault = undefinedKeepsDefaultModules.has(session.module);
  report(
    flagged.node,
    context,
    assess(flagged.options, { httpOnlyDefault: true, undefinedKeepsDefault, scriptReadable: false }),
  );
}

// `cookie.stringifySetCookie({ name, value, ...flags })` (cookie v1) states the flags in one object.
function checkStringifySetCookie(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const called = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) ? callee.text : '';
  if (called !== 'stringifySetCookie') return;
  const info = context.libraryCall(call);
  if (info?.module !== 'cookie' || (info.method ?? info.exported) !== 'stringifySetCookie') return;
  const options = objectLiteralOf(call.arguments[0], context.checker);
  if (!options || !isFullyLiteral(options)) return;
  const name = findProperty(options, 'name')?.value;
  const value = findProperty(options, 'value')?.value;
  if (!name || !value || !isSensitiveCookie(name, value) || isClearingCookie(value, options)) return;
  const scriptReadable =
    scriptReadableNamePattern.test(nameOf(name)) ||
    isScriptReadableMetadataCookie(name, value, options, context.checker);
  report(callee, context, assess(options, { httpOnlyDefault: false, scriptReadable }));
}

const setCookieWriters = new Set(['setHeader', 'set', 'header', 'append', 'appendHeader']);
const koaContextNames = new Set(['ctx', 'context']);
const clearingAttributePattern = /;\s*(?:max-age\s*=\s*(?:0|-\d+)\s*(?:;|$)|expires\s*=\s*thu,\s*0?1 jan 1970)/i;

// The pieces of `'sid=' + id + '; HttpOnly'` or a template: literal text, or undefined for a value.
function stringPieces(expression: Expression): (string | undefined)[] {
  const node = unwrap(expression);
  if (ts.isStringLiteralLike(node)) return [node.text];
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return [...stringPieces(node.left), ...stringPieces(node.right)];
  if (ts.isTemplateExpression(node))
    return [node.head.text, ...node.templateSpans.flatMap((span) => [undefined, span.literal.text])];
  return [undefined];
}

interface HeaderCookie {
  name: string;
  attributes: string;
  empty: boolean;
}

// A hand-built cookie whose name and attributes are all literal text; undefined when any attribute
// could come from a variable. A second value carries attributes whatever literal text precedes it
// (`'sid=' + id + flags`, `'sid=' + id + '-' + flags` with `flags = '; HttpOnly'`).
function headerCookie(expression: Expression): HeaderCookie | undefined {
  const [first, ...rest] = stringPieces(expression);
  const nameEnd = first?.indexOf('=') ?? -1;
  if (first === undefined || nameEnd <= 0) return;
  let text = first;
  let attributesStarted = first.includes(';');
  let afterValue = false;
  for (const piece of rest) {
    if (piece === undefined) {
      if (attributesStarted || afterValue) return;
      text += '\u0000';
      afterValue = true;
      continue;
    }
    text += piece;
    attributesStarted ||= piece.includes(';');
  }
  const valueEnd = text.indexOf(';');
  const value = text.slice(nameEnd + 1, valueEnd < 0 ? undefined : valueEnd);
  return {
    name: first.slice(0, nameEnd).trim(),
    attributes: valueEnd < 0 ? '' : text.slice(valueEnd),
    empty: value.trim() === '' || value.trim() === '""',
  };
}

function assessHeader(attributes: string, scriptReadable: boolean): CookieAssessment {
  const has = (pattern: RegExp) => pattern.test(attributes);
  const missing: string[] = [];
  const httpOnly = has(/;\s*httponly\s*(?:;|$)/i);
  if (!scriptReadable && !httpOnly) missing.push('httpOnly');
  if (!has(/;\s*secure\s*(?:;|$)/i)) missing.push('secure');
  if (!has(/;\s*samesite\s*=/i)) missing.push('sameSite');
  return { missing, definite: !scriptReadable && !httpOnly };
}

function checkHeaderCookie(node: Node, value: Expression, context: SecurityRuleContext) {
  const cookie = headerCookie(value);
  if (!cookie || cookie.empty || clearingAttributePattern.test(cookie.attributes)) return;
  if (!isSensitiveName(cookie.name)) return;
  report(node, context, assessHeader(cookie.attributes, scriptReadableNamePattern.test(cookie.name)));
}

function checkHeaderValue(node: Node, value: Expression, context: SecurityRuleContext) {
  const values = unwrap(value);
  if (!ts.isArrayLiteralExpression(values)) return checkHeaderCookie(node, value, context);
  for (const element of values.elements) checkHeaderCookie(node, element, context);
}

function isSetCookieName(expression: Expression | undefined) {
  const node = unwrap(expression);
  return Boolean(node && ts.isStringLiteralLike(node) && node.text.toLowerCase() === 'set-cookie');
}

// `res.setHeader('Set-Cookie', 'sid=' + id + '; HttpOnly')`, `ctx.set(...)`, `reply.header(...)` and
// `res.writeHead(200, { 'Set-Cookie': ... })`.
function checkSetCookieHeader(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const root = chainRootName(callee.expression) ?? '';
  if (!responseNames.has(root) && !koaContextNames.has(root)) return;
  const method = callee.name.text;
  if (setCookieWriters.has(method) && isSetCookieName(call.arguments[0]) && call.arguments[1]) {
    checkHeaderValue(callee.name, call.arguments[1], context);
    return;
  }
  if (method !== 'writeHead') return;
  const headers = objectLiteralOf(call.arguments[call.arguments.length - 1], context.checker);
  // A spread or computed key could replace the Set-Cookie header; the last literal one wins otherwise.
  const overridable = headers?.properties.some(
    (property) => ts.isSpreadAssignment(property) || (property.name && ts.isComputedPropertyName(property.name)),
  );
  if (overridable) return;
  const header = headers?.properties.findLast(
    (property) => ts.isPropertyAssignment(property) && propertyNameOf(property.name).toLowerCase() === 'set-cookie',
  );
  if (header && ts.isPropertyAssignment(header)) checkHeaderValue(callee.name, header.initializer, context);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  checkCookieCall(call, context);
  checkSessionCall(call, context);
  checkStringifySetCookie(call, context);
  checkSetCookieHeader(call, context);
}

export { checkCall };
