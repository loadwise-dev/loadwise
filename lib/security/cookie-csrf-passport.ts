// Whether a passport route authenticates without the cookie a forged cross-site request would carry. CodeQL's
// MissingCsrfMiddleware treats `passport.authenticate(..., { session: false })` as immune; that holds only when
// the token comes from a header. passport-jwt often reads it from a cookie (`jwtFromRequest: (req) =>
// req.cookies.jwt`), and then the browser sends the credential with every cross-site POST.
import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { projectSources } from '../shared/analysis/sibling-configs.js';
import { importedFrom } from './bindings.js';
import { effectiveDataProperty, isFalse } from './exposure/literals.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../shared/types.js';

const PASSPORT_JWT_MODULE = 'passport-jwt';
const HTTP_BEARER_MODULE = 'passport-http-bearer';
// passport-http-bearer reads only the Authorization header, and registers as `bearer` by default.
const headerOnlyStrategies = new Set(['bearer']);
// Strategies that never read an ambient cookie: they take credentials from the request body or an API-key header.
const cookieFreeStrategies = new Set(['local', 'basic', 'headerapikey']);
// passport-jwt `ExtractJwt` extractors that read a request header.
const headerExtractors = new Set(['fromAuthHeaderAsBearerToken', 'fromAuthHeaderWithScheme']);

// 'none' when the project configures no passport-jwt extraction, 'header' when every `jwtFromRequest` reads only
// headers, 'other' when one may read a cookie or cannot be read.
type JwtExtraction = 'none' | 'header' | 'other';

const extractionByProgram = new WeakMap<ProgramAdapter, JwtExtraction>();
const bearerByProgram = new WeakMap<ProgramAdapter, boolean>();

function propertyName(node: Node): string | undefined {
  return ts.isPropertyAccessExpression(node) ? node.name.text : undefined;
}

// The receiver's leftmost identifier resolves to an import or require of `module`, as in `ExtractJwt` or
// `passportJwt.ExtractJwt`. A project-defined helper that shares an extractor's name does not qualify.
function isFromModule(expression: Expression, module: string, checker: CheckerAdapter): boolean {
  let root = unwrapExpression(expression);
  while (ts.isPropertyAccessExpression(root)) root = unwrapExpression(root.expression);
  return importedFrom(root, checker)?.module === module;
}

// `fromHeader('authorization')` names a header the browser does not attach on its own; `fromHeader('cookie')`
// or a header name that is not a literal reads the ambient credential or cannot be proven.
function readsNonCookieHeader(call: CallExpression): boolean {
  const header = call.arguments[0] && unwrapExpression(call.arguments[0]);
  return !!header && ts.isStringLiteralLike(header) && header.text.toLowerCase() !== 'cookie';
}

// `ExtractJwt.fromAuthHeaderAsBearerToken()` or `ExtractJwt.fromExtractors([...header extractors])`.
function readsOnlyHeaders(value: Expression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(value);
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !isFromModule(callee.expression, PASSPORT_JWT_MODULE, checker))
    return false;
  const name = callee.name.text;
  if (name === 'fromHeader') return readsNonCookieHeader(call);
  if (headerExtractors.has(name)) return true;
  const [extractors] = call.arguments;
  if (name !== 'fromExtractors' || !extractors) return false;
  const list = unwrapExpression(extractors);
  return ts.isArrayLiteralExpression(list) && list.elements.every((element) => readsOnlyHeaders(element, checker));
}

// Whether the project registers the `bearer` strategy from passport-http-bearer and from nothing else. A
// registration that is not visible leaves the name unproven.
function registersOnlyHttpBearer(program: ProgramAdapter, checker: CheckerAdapter): boolean {
  const cached = bearerByProgram.get(program);
  if (cached !== undefined) return cached;
  let fromHttpBearer = false;
  let fromElsewhere = false;
  const visit = (node: Node): void => {
    if (ts.isCallExpression(node) && propertyName(unwrapExpression(node.expression)) === 'use') {
      const first = node.arguments[0] && unwrapExpression(node.arguments[0]);
      const named = !!first && ts.isStringLiteralLike(first);
      const strategy = node.arguments[named ? 1 : 0] && unwrapExpression(node.arguments[named ? 1 : 0]);
      const name = named ? first.text : undefined;
      if (strategy && ts.isNewExpression(strategy) && (name === undefined || name === 'bearer')) {
        const official = isFromModule(strategy.expression, HTTP_BEARER_MODULE, checker);
        if (official) fromHttpBearer = true;
        else if (name === 'bearer') fromElsewhere = true;
      }
    }
    ts.forEachChild(node, visit);
  };
  for (const source of projectSources(program)) if (source.text.includes('.use(')) visit(source);
  const result = fromHttpBearer && !fromElsewhere;
  bearerByProgram.set(program, result);
  return result;
}

function extractionValues(program: ProgramAdapter): Expression[] {
  const values: Expression[] = [];
  const visit = (node: Node): void => {
    if (ts.isPropertyAssignment(node) && ts.isIdentifier(node.name) && node.name.text === 'jwtFromRequest')
      values.push(node.initializer);
    ts.forEachChild(node, visit);
  };
  for (const source of projectSources(program)) if (source.text.includes('jwtFromRequest')) visit(source);
  return values;
}

function jwtExtraction(program: ProgramAdapter, checker: CheckerAdapter): JwtExtraction {
  const cached = extractionByProgram.get(program);
  if (cached) return cached;
  const values = extractionValues(program);
  const extraction: JwtExtraction = !values.length
    ? 'none'
    : values.every((value) => readsOnlyHeaders(value, checker))
      ? 'header'
      : 'other';
  extractionByProgram.set(program, extraction);
  return extraction;
}

// `passport.authenticate('bearer')`, or `passport.authenticate(strategy, { session: false })` when the project's
// passport-jwt extraction reads only headers. A `jwt` strategy whose extraction is not visible is not immune.
function statelessPassport(argument: Expression, context: SecurityRuleContext): boolean {
  const call = unwrapExpression(argument);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  if (call.expression.name.text !== 'authenticate') return false;
  if (importedFrom(unwrapExpression(call.expression.expression), context.checker)?.module !== 'passport') return false;
  const [strategy, options] = call.arguments.map((value) => unwrapExpression(value));
  const strategyName = strategy && ts.isStringLiteralLike(strategy) ? strategy.text : undefined;
  if (
    strategyName &&
    headerOnlyStrategies.has(strategyName) &&
    registersOnlyHttpBearer(context.program, context.checker)
  )
    return true;
  const sessionless =
    !!options && ts.isObjectLiteralExpression(options) && isFalse(effectiveDataProperty(options, 'session')?.value);
  if (!sessionless) return false;
  const extraction = jwtExtraction(context.program, context.checker);
  if (!strategyName) return false;
  // Header-only extraction describes passport-jwt alone; a custom strategy may still read a cookie.
  if (extraction === 'header' && strategyName === 'jwt') return true;
  return (extraction === 'none' || extraction === 'header') && cookieFreeStrategies.has(strategyName);
}

export { statelessPassport };
