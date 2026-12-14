// cors-credentials-any-origin for Hono, h3 and AdonisJS options, and for headers given to `new
// Response`.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../bindings.js';
import { unwrap, nameText, objectLiteralOf, findProperty, isTrue, isFalse, methodName } from './literals.js';
import { checkOriginOption } from './cors-origin-regex.js';
import { ruleId, message, underDevelopmentGuard, isAllowlistedOrigin } from './cors.js';
import type { CallExpression, Expression, NewExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type OriginTest = (origin: Expression) => boolean;

// The options argument of each recognized call and the origin forms that reflect every origin
// there. A literal '*' is left out for Hono and h3: both send `*` itself, which browsers refuse to
// combine with credentials.
interface CorsEntryPoint {
  optionsIndex: number;
  allowsAnyOrigin: OriginTest;
  // AdonisJS defaults `credentials` to true, so only an explicit false turns it off.
  credentialsByDefault: boolean;
  checksOriginRegex: boolean;
}

// `request.headers.get('origin')`, `req.headers.origin`, `c.req.header('origin')`, ending the
// expression.
const originHeaderRead = /(?:headers(?:\.origin|\[\s*['"]origin['"]\s*\])|\.(?:get|header)\(\s*['"]origin['"]\s*\))$/i;
// Bounds the `const origin = ...` chain followed from a header value.
const maxConstDepth = 4;
const h3CorsFunctions = new Set(['handleCors', 'appendCorsHeaders', 'appendCorsPreflightHeaders']);

// The single expression a function body returns: `(o) => o` or `(o) => { return o; }`.
function returnedExpression(origin: Expression): Expression | undefined {
  if (!ts.isArrowFunction(origin) && !ts.isFunctionExpression(origin)) return;
  if (!ts.isBlock(origin.body)) return unwrap(origin.body);
  const [onlyStatement] = origin.body.statements;
  if (origin.body.statements.length === 1 && ts.isReturnStatement(onlyStatement))
    return unwrap(onlyStatement.expression);
}

// `(origin) => origin`: the request's origin goes back as the allowed one.
function returnsItsOrigin(origin: Expression) {
  if (!ts.isArrowFunction(origin) && !ts.isFunctionExpression(origin)) return false;
  const [originParameter] = origin.parameters;
  const returned = returnedExpression(origin);
  return (
    returned !== undefined &&
    originParameter !== undefined &&
    ts.isIdentifier(originParameter.name) &&
    ts.isIdentifier(returned) &&
    returned.text === originParameter.name.text
  );
}

const isWildcard = (node: Expression | undefined) => !!node && ts.isStringLiteralLike(node) && node.text === '*';

// AdonisJS answers `true` and `'*'` with credentials by echoing the request origin.
function adonisAllowsAnyOrigin(origin: Expression) {
  if (isTrue(origin) || isWildcard(origin) || returnsItsOrigin(origin)) return true;
  const returned = returnedExpression(origin);
  return isTrue(returned) || isWildcard(returned);
}

const honoEntryPoint: CorsEntryPoint = {
  optionsIndex: 0,
  allowsAnyOrigin: returnsItsOrigin,
  credentialsByDefault: false,
  checksOriginRegex: false,
};
const h3EntryPoint: CorsEntryPoint = {
  optionsIndex: 1,
  allowsAnyOrigin: (origin) => isTrue(returnedExpression(origin)),
  credentialsByDefault: false,
  checksOriginRegex: true,
};
const adonisEntryPoint: CorsEntryPoint = {
  optionsIndex: 0,
  allowsAnyOrigin: adonisAllowsAnyOrigin,
  credentialsByDefault: true,
  checksOriginRegex: false,
};

function entryPointOf(call: CallExpression, context: SecurityRuleContext): CorsEntryPoint | undefined {
  const callee = unwrap(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const binding = importedFrom(callee, context.checker);
  if (binding?.module === 'hono/cors' && binding.exported === 'cors') return honoEntryPoint;
  if (binding?.module === 'h3' && h3CorsFunctions.has(binding.exported ?? '')) return h3EntryPoint;
  if (binding?.module === '@adonisjs/cors' && binding.exported === 'defineConfig') return adonisEntryPoint;
}

// A spread can override any option or header written before it, so those literals prove nothing.
const hasSpread = (literal: ObjectLiteralExpression) => literal.properties.some(ts.isSpreadAssignment);

function allowsCredentials(options: ObjectLiteralExpression, byDefault: boolean) {
  const credentials = findProperty(options, 'credentials');
  return credentials ? isTrue(credentials.value) : byDefault;
}

// `cors({ origin: (origin) => origin, credentials: true })` from hono/cors, `handleCors(event, {
// origin: () => true, credentials: true })` from h3 and `defineConfig({ origin: true })` from
// @adonisjs/cors.
function checkFrameworkCorsCall(call: CallExpression, context: SecurityRuleContext) {
  const entryPoint = entryPointOf(call, context);
  if (!entryPoint) return;
  const optionsExpression = call.arguments[entryPoint.optionsIndex];
  const options = objectLiteralOf(optionsExpression, context.checker);
  if (!options) return;
  if (entryPoint.checksOriginRegex) checkOriginOption(options, context);
  if (hasSpread(options)) return;
  const origin = findProperty(options, 'origin');
  if (!origin || isFalse(findProperty(options, 'enabled')?.value)) return;
  if (!allowsCredentials(options, entryPoint.credentialsByDefault) || !entryPoint.allowsAnyOrigin(origin.value)) return;
  if (underDevelopmentGuard(optionsExpression, context) || underDevelopmentGuard(origin.property, context)) return;
  context.report(origin.property, ruleId, message);
}

function headerNamed(headers: ObjectLiteralExpression, name: string) {
  for (const property of headers.properties) {
    if (ts.isPropertyAssignment(property) && nameText(property.name)?.toLowerCase() === name) return property;
  }
}

// The value is the request's Origin header itself, read directly or through a local `const`, with
// at most a `?? ''` or `|| ''` fallback. A condition that only compares the header is not an echo.
function isOriginEcho(value: Expression | undefined, context: SecurityRuleContext, depth = 0): boolean {
  const node = unwrap(value);
  if (!node) return false;
  if (ts.isIdentifier(node)) {
    const initializer = depth < maxConstDepth ? constInitializer(node, context.checker) : undefined;
    return isOriginEcho(initializer, context, depth + 1);
  }
  if (ts.isBinaryExpression(node)) {
    const operator = node.operatorToken.kind;
    const isFallback = operator === ts.SyntaxKind.QuestionQuestionToken || operator === ts.SyntaxKind.BarBarToken;
    return isFallback && ts.isStringLiteralLike(unwrap(node.right)) && isOriginEcho(node.left, context, depth);
  }
  const isRead = ts.isCallExpression(node) || ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node);
  return isRead && originHeaderRead.test(node.getText());
}

// The object literal behind `headers: {...}`, `headers: name` or the shorthand `{ headers }`, whose
// name resolves to the property rather than the variable.
function headersLiteral(options: ObjectLiteralExpression, context: SecurityRuleContext) {
  const headers = findProperty(options, 'headers');
  if (!headers || !ts.isShorthandPropertyAssignment(headers.property))
    return objectLiteralOf(headers?.value, context.checker);
  const declaration = context.checker.getShorthandAssignmentValueSymbol(headers.property)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return;
  const initializer = unwrap(declaration.initializer);
  return initializer && ts.isObjectLiteralExpression(initializer) ? initializer : undefined;
}

// Names of the local consts in the enclosing function that hold the request origin, so an
// allowlist check on `origin` also covers a header that reads the header again.
function originAliases(use: Node, context: SecurityRuleContext) {
  const scope = ts.findAncestor(use, ts.isFunctionLike);
  const names: string[] = [];
  if (!scope) return names;
  (function visit(node: Node): void {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && isOriginEcho(node.initializer, context))
      names.push(node.name.text);
    ts.forEachChild(node, visit);
  })(scope);
  return names;
}

// `{ headers: { 'Access-Control-Allow-Origin': request.headers.get('origin'),
// 'Access-Control-Allow-Credentials': 'true' } }`. Guards count both at the header and at the
// response that sends it, since the headers may be built before an allowlist check.
function checkResponseInit(init: Expression | undefined, use: Node, context: SecurityRuleContext) {
  const options = objectLiteralOf(init, context.checker);
  const headers = options && headersLiteral(options, context);
  if (!headers || hasSpread(options) || hasSpread(headers)) return;
  const allowOrigin = headerNamed(headers, 'access-control-allow-origin');
  const credentials = unwrap(headerNamed(headers, 'access-control-allow-credentials')?.initializer);
  if (!allowOrigin || !credentials) return;
  if (!isTrue(credentials) && !(ts.isStringLiteralLike(credentials) && credentials.text === 'true')) return;
  const originValue = allowOrigin.initializer;
  if (!isOriginEcho(originValue, context)) return;
  const originTexts = [unwrap(originValue).getText(), ...originAliases(use, context)];
  for (const site of [allowOrigin, use]) {
    if (underDevelopmentGuard(site, context)) return;
    if (originTexts.some((originText) => isAllowlistedOrigin(site, originText, context.checker))) return;
  }
  context.report(allowOrigin, ruleId, message);
}

function checkResponseConstruction(construction: NewExpression, context: SecurityRuleContext) {
  if (isUnshadowedGlobal(construction.expression, 'Response', context.checker))
    checkResponseInit(construction.arguments?.[1], construction, context);
}

// `Response.json(body, init)`.
function checkResponseJson(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (methodName(call) !== 'json' || !ts.isPropertyAccessExpression(callee)) return;
  if (isUnshadowedGlobal(unwrap(callee.expression), 'Response', context.checker))
    checkResponseInit(call.arguments[1], call, context);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  checkFrameworkCorsCall(call, context);
  checkResponseJson(call, context);
}

export { checkCall, checkResponseConstruction };
