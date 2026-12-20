// open-redirect: a response redirect whose target site a link can choose.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import {
  strip,
  scopeOf,
  nameText,
  propertyValue,
  isResponseReceiver,
  hopReason,
  calleeName,
  isRelativeRedirect,
  isProjectValidated,
  isHostHeader,
  isAllowedHost,
  constantDeclaration,
  stableIdentifier,
  sameValue,
  checkedAgainstLiteral,
  urlReferenceEscapes,
} from './shared.js';
import { isUnshadowedGlobal, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { isGuardedByCondition } from '../taint/guards.js';
import { trustedBindingAt, withBindingGuidance } from '../trusted-bindings.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { fixesUrlHost } from '../taint/url-concatenation.js';
import { isThirdPartyControllable } from '../taint/sources.js';
import { queryOnlyRedirect } from './open-redirect-query.js';
import { requestDecidesTarget } from './open-redirect-host-lead.js';
import {
  isOwnRoutePath,
  isPathOnRequestOrigin,
  requestPathLabel,
  requestPathStartsOnSite,
  usesRequestPathBinding,
} from './open-redirect-request-path.js';
import { isParsedHostAllowlisted } from './parsed-host-guard.js';
import { frameworkRedirectTarget } from './open-redirect-frameworks.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ReturnStatement,
  SignatureDeclaration,
  TemplateExpression,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, SymbolAdapter, Trace } from '../../shared/types.js';
import { isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';

const ruleId = 'open-redirect';
const message = (label: string) =>
  `The redirect target comes from \`${label}\`, so a link to this endpoint can send users to any site. Require relative paths with exactly one leading \`/\` and no backslashes, tabs, carriage returns, or line feeds anywhere in the target, or allow only hosts from an allowlist.`;
const refererReason =
  "The target is the Referer header, which the user's own browser sets; confirm no page lets others choose it.";
// Project helpers that check or sanitize a URL (see lib/shared/analysis/function-summaries.ts).
const validatedKinds = ['url'];
const refererLabel = /refer+er/i;
const requestPathReason =
  "The target is built from the request's own path, which starts at this site; confirm no proxy forwards absolute-form request lines.";
const configuredOriginReason =
  'The redirect compares the parsed target origin with a configured URL and only changes query parameters. Confirm that the configured URL is the trusted site URL.';
const basedParseReason =
  "Host checked after resolving against a base; a scheme-only target like `https:evil.com` keeps that host only on a page served over the base's scheme; confirm, or redirect to the parsed `href`.";
const namedValidationReason =
  'The target went through a validation helper (named like valid/allow/safe/trusted/site-url/resolve-redirect) before the redirect; confirm it rejects other hosts.';
// CodeQL's third-party-controllable input: a link or a cross-site form chooses it for the visitor.
const confirmedDetails = {
  confidence: 'confirmed' as const,
  confidenceReason:
    "The target comes from the request's URL, query, route parameters or body, which a link or form on another site chooses, and no check Loadwise recognises clears it before the redirect.",
};
// A helper whose name says it validates or allowlists, such as `isValidReturnTo` or
// `resolveLoginRedirect`.
const validationName = /valid|allow|safe|trusted|siteurl|sameorigin|resolve\w*redirect/i;
const substringChecks = new Set(['includes', 'indexOf']);

// Modules whose `redirect(url)` export sends a redirect response.
const redirectModules = new Set([
  '@remix-run/node',
  '@remix-run/server-runtime',
  '@remix-run/cloudflare',
  'react-router',
  'react-router-dom',
  'next/navigation',
]);
const headerSetters = new Set(['setHeader', 'header', 'set', 'append']);

function isNumeric(node: Expression, checker: CheckerAdapter) {
  const value = strip(node);
  if (ts.isNumericLiteral(value)) return true;
  return Boolean(checker.getTypeAtLocation(value).flags & ts.TypeFlags.NumberLike);
}

// `res.redirect(url)`, `res.redirect(301, url)` and Fastify 5's `reply.redirect(url, 301)`.
function redirectTarget(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const [first, second] = call.arguments;
  if (!first) return;
  return second && isNumeric(first, checker) ? second : first;
}

function isLocationName(node: Expression | undefined) {
  const value = strip(node);
  return Boolean(value && ts.isStringLiteralLike(value) && value.text.toLowerCase() === 'location');
}

function locationHeader(headers: Expression | undefined): Expression | undefined {
  const literal = strip(headers);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    if (nameText(property.name)?.toLowerCase() !== 'location') continue;
    if (ts.isPropertyAssignment(property)) return property.initializer;
    if (ts.isShorthandPropertyAssignment(property)) return property.name;
  }
}

// The redirect target of a call, or undefined when the call is not a redirect.
function targetOf(call: CallExpression, context: SecurityRuleContext): Expression | undefined {
  const callee = strip(call.expression);
  if (ts.isIdentifier(callee)) {
    const binding = importedFrom(callee, context.checker);
    return binding && redirectModules.has(binding.module) && binding.exported === 'redirect'
      ? call.arguments[0]
      : undefined;
  }
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  const receiver = strip(callee.expression);
  if (method === 'redirect' && ts.isIdentifier(receiver)) {
    if (receiver.text === 'Response' && isGlobalIdentifier(receiver, context.checker)) return call.arguments[0];
    const binding = importedFrom(receiver, context.checker);
    if (binding?.module === 'next/server' && binding.exported === 'NextResponse') return call.arguments[0];
  }
  if (!isResponseReceiver(receiver)) return;
  if (method === 'redirect') return redirectTarget(call, context.checker);
  if (method === 'location') return call.arguments[0];
  if (headerSetters.has(method) && isLocationName(call.arguments[0])) return call.arguments[1];
  if (method === 'writeHead') return locationHeader(call.arguments.at(-1));
}

// A NestJS handler decorated with `@Redirect()` redirects to the `url` it returns.
function nestRedirectTarget(statement: ReturnStatement, context: SecurityRuleContext): Expression | undefined {
  const value = statement.expression && strip(statement.expression);
  if (!value || !ts.isObjectLiteralExpression(value)) return;
  const method = ts.findAncestor(statement, ts.isFunctionLike);
  if (!method || !ts.isMethodDeclaration(method)) return;
  const decorated = (ts.getDecorators(method) ?? []).some((decorator) => {
    const call = decorator.expression;
    if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return false;
    const binding = importedFrom(call.expression, context.checker);
    return binding?.module === '@nestjs/common' && binding.exported === 'Redirect';
  });
  return decorated ? propertyValue(value, 'url') : undefined;
}

// URL parsing discards tabs and line breaks before interpreting leading slashes.
function stripsPathPrefix(pattern: string) {
  const match = /^\/\^\[((?:\\[\\/trns]|\/)+)\]\+\/[dgimsuy]*$/.exec(pattern);
  if (!match) return false;
  const members = new Set(match[1].match(/\\.|[^\\]/g));
  if (!members.has('\\\\') || !(members.has('/') || members.has('\\/'))) return false;
  return members.has('\\s') || ['\\t', '\\r', '\\n'].every((member) => members.has(member));
}
const dependencyPath = /[\\/]node_modules[\\/]/;
const maxPathHelperDepth = 4;

function stripsLeadingSlashes(node: Expression) {
  const call = strip(node);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  if (call.expression.name.text !== 'replace' && call.expression.name.text !== 'replaceAll') return false;
  const pattern = call.arguments[0] && strip(call.arguments[0]);
  const replacement = call.arguments[1] && strip(call.arguments[1]);
  if (!replacement || !ts.isStringLiteralLike(replacement) || replacement.text !== '') return false;
  return pattern !== undefined && ts.isRegularExpressionLiteral(pattern) && stripsPathPrefix(pattern.text);
}

// A fixed path segment or a slash followed by a path with all leading separators removed. A value that
// begins with a call to a fixed-path helper (`${environmentPath(env)}/runs`) starts with that helper's path.
function startsWithFixedPath(node: Expression, context: SecurityRuleContext, depth = 0): boolean {
  const value = strip(node);
  if (ts.isStringLiteralLike(value)) return fixesUrlHost(value.text);
  if (ts.isTemplateExpression(value)) {
    return (
      fixesUrlHost(value.head.text) ||
      startsWithFixedConstant(value, context) ||
      (value.head.text === '' && isFixedPathHelperCall(value.templateSpans[0].expression, context, depth + 1))
    );
  }
  if (ts.isCallExpression(value)) return isFixedPathHelperCall(value, context, depth + 1);
  if (!ts.isBinaryExpression(value) || value.operatorToken.kind !== ts.SyntaxKind.PlusToken) return false;
  const left = strip(value.left);
  const isBareSlash = ts.isStringLiteralLike(left) && left.text === '/';
  return startsWithFixedPath(left, context, depth) || (isBareSlash && stripsLeadingSlashes(value.right));
}

// A literal base and the fixed text before the next substitution must reach a path, query or
// fragment before the destination is fixed.
function startsWithFixedConstant(template: TemplateExpression, context: SecurityRuleContext) {
  if (template.head.text !== '') return false;
  const first = strip(template.templateSpans[0].expression);
  if (!ts.isIdentifier(first)) return false;
  const { checker } = context;
  const symbol = checker.getSymbolAtLocation(first);
  const declaration =
    symbol && (symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol).valueDeclaration;
  const initializer =
    declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const
      ? declaration.initializer
      : undefined;
  const literal = initializer && strip(initializer);
  if (!literal || !ts.isStringLiteralLike(literal)) return false;
  const prefix = literal.text + template.templateSpans[0].literal.text;
  if (fixesUrlHost(prefix)) return true;
  if (/^[a-z][a-z\d+.-]*:\/[^/\\\s]/i.test(prefix) && URL.canParse(prefix) && new URL(prefix).host === '') return true;
  const authority = /^[a-z][a-z\d+.-]*:\/\/(.*)$/is.exec(prefix);
  if (!authority || !URL.canParse(prefix)) return false;
  // In a custom deep link the first slash past an empty authority already starts its path.
  if (authority[1].startsWith('/') && new URL(prefix).host === '') return true;
  return /[/?#]/.test(authority[1].replace(/^\/+/, ''));
}

function returnedExpressions(declaration: SignatureDeclaration): (Expression | undefined)[] {
  const body = 'body' in declaration ? declaration.body : undefined;
  if (!body) return [];
  if (!ts.isBlock(body)) return [body];
  const found: (Expression | undefined)[] = [];
  (function visit(node: Node): void {
    if (ts.isReturnStatement(node)) found.push(node.expression);
    if (!ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  })(body);
  return found;
}

// `res.redirect(formatPath(next))`: a same-project helper whose every return is a fixed-prefix path,
// followed through at most `maxPathHelperDepth` nested helpers.
function isFixedPathHelperCall(target: Expression, context: SecurityRuleContext, depth = 0) {
  const call = strip(target);
  if (!ts.isCallExpression(call) || depth > maxPathHelperDepth) return false;
  const declaration = context.checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration)) return false;
  const file = declaration.getSourceFile();
  if (file.isDeclarationFile || dependencyPath.test(file.fileName)) return false;
  const returned = returnedExpressions(declaration);
  return (
    returned.length > 0 && returned.every((expression) => expression && startsWithFixedPath(expression, context, depth))
  );
}

function identifierSymbols(expression: Expression, checker: CheckerAdapter): Set<SymbolAdapter> {
  const symbols = new Set<SymbolAdapter>();
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && !(ts.isPropertyAccessExpression(node.parent) && node.parent.name === node)) {
      const symbol = checker.getSymbolAtLocation(node);
      if (symbol) symbols.add(symbol);
    }
    ts.forEachChild(node, visit);
  })(expression);
  return symbols;
}

function isParameterOf(node: Node, declaration: SignatureDeclaration, checker: CheckerAdapter) {
  if (!ts.isIdentifier(node)) return false;
  const symbolDeclaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  return Boolean(symbolDeclaration && declaration.parameters.some((parameter) => parameter === symbolDeclaration));
}

// `.includes(allowed)` on the URL parameter itself also accepts
// `https://evil.com/?https://allowed.com`.
function usesSubstringCheck(call: CallExpression, checker: CheckerAdapter) {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration)) return false;
  const body = 'body' in declaration ? declaration.body : undefined;
  if (!body) return false;
  return Boolean(
    (function visit(node: Node): boolean | undefined {
      if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
        const receiver = strip(node.expression.expression);
        if (substringChecks.has(node.expression.name.text) && isParameterOf(receiver, declaration, checker))
          return true;
      }
      return ts.forEachChild(node, visit);
    })(body),
  );
}

function assignedSymbol(call: CallExpression, checker: CheckerAdapter): SymbolAdapter | undefined {
  const parent = call.parent;
  if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)) return checker.getSymbolAtLocation(parent.name);
  const isAssignment = ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
  if (isAssignment && ts.isIdentifier(parent.left)) return checker.getSymbolAtLocation(parent.left);
}

// Whether, before the redirect, a helper named like a validator received the target's value or
// produced it.
function isPassedToNamedValidator(sink: Node, target: Expression, checker: CheckerAdapter) {
  const targetSymbols = identifierSymbols(target, checker);
  const scope = scopeOf(sink);
  const sinkStart = sink.getStart();
  return Boolean(
    (function visit(node: Node): boolean | undefined {
      if (node.getStart() >= sinkStart) return false;
      if (
        ts.isCallExpression(node) &&
        validationName.test(calleeName(node) ?? '') &&
        !usesSubstringCheck(node, checker)
      ) {
        const assigned = assignedSymbol(node, checker);
        const producesTarget = assigned !== undefined && targetSymbols.has(assigned);
        const receivesTarget = node.arguments.some((argument: Expression) =>
          [...identifierSymbols(argument, checker)].some((symbol) => targetSymbols.has(symbol)),
        );
        if (producesTarget || receivesTarget) return true;
      }
      return ts.forEachChild(node, visit);
    })(scope),
  );
}

function contextualReasonFor(node: Node, target: Expression, trace: Trace, context: SecurityRuleContext) {
  if (isPassedToNamedValidator(node, target, context.checker)) return namedValidationReason;
  if (requestPathLabel.test(trace.label) && requestPathStartsOnSite(node, target, trace, context))
    return requestPathReason;
}

const originFields = new Set(['origin', 'hostname', 'host']);

// Only a parse without a base describes the raw target: `https:evil.com` keeps an `https:` base's
// host but leaves the site from an `http:` page.
type TargetParse = 'raw' | 'based';

// `new URL(target)`, `new URL(target, undefined)` and `new URL(target, void 0)` have no base.
function hasNoBase(base: Expression | undefined, checker: CheckerAdapter): boolean {
  const value = strip(base);
  return !value || ts.isVoidExpression(value) || isUnshadowedGlobal(value, 'undefined', checker);
}

function parsesTarget(
  node: Expression | undefined,
  target: Identifier,
  checker: CheckerAdapter,
  accepted: readonly TargetParse[],
): boolean {
  const parsed = strip(node);
  return Boolean(
    parsed &&
    ts.isNewExpression(parsed) &&
    isUrlConstructor(strip(parsed.expression), checker) &&
    sameValue(parsed.arguments?.[0], target, checker) &&
    accepted.includes(hasNoBase(parsed.arguments?.[1], checker) ? 'raw' : 'based'),
  );
}

function originPropertyMatchesTarget(
  side: Expression,
  target: Identifier,
  sink: Node,
  checker: CheckerAdapter,
  accepted: readonly TargetParse[],
): boolean {
  if (ts.isIdentifier(side)) {
    const declaration = checker.getSymbolAtLocation(side)?.valueDeclaration;
    if (!declaration || !ts.isBindingElement(declaration) || !ts.isObjectBindingPattern(declaration.parent))
      return false;
    const field = declaration.propertyName ? staticPropertyName(declaration.propertyName) : side.text;
    const variable = declaration.parent.parent;
    return (
      field !== undefined &&
      originFields.has(field) &&
      ts.isVariableDeclaration(variable) &&
      Boolean(variable.parent.flags & ts.NodeFlags.Const) &&
      parsesTarget(variable.initializer, target, checker, accepted)
    );
  }
  if (!ts.isPropertyAccessExpression(side) || !originFields.has(side.name.text)) return false;
  const receiver = strip(side.expression);
  if (!ts.isIdentifier(receiver)) return parsesTarget(receiver, target, checker, accepted);
  const parsed = stableIdentifier(receiver, sink, checker, true);
  return Boolean(
    parsed &&
    !urlReferenceEscapes(sink, parsed, checker) &&
    parsesTarget(constantDeclaration(parsed, checker)?.initializer, target, checker, accepted),
  );
}

// `url`, `url.href` and `url.toString()`: the parsed URL whose host a guard may have checked.
function parsedUrlTarget(target: Expression): Expression {
  const value = strip(target);
  if (ts.isPropertyAccessExpression(value) && value.name.text === 'href') return value.expression;
  if (
    ts.isCallExpression(value) &&
    value.arguments.length === 0 &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'toString'
  )
    return value.expression.expression;
  return value;
}

function usesInlineHostCollection(condition: CallExpression, checker: CheckerAdapter): boolean {
  const callee = strip(condition.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const receiver = strip(callee.expression);
  if (callee.name.text === 'includes') return ts.isArrayLiteralExpression(receiver);
  if (callee.name.text !== 'has' || !ts.isNewExpression(receiver)) return false;
  const constructor = strip(receiver.expression);
  return ts.isIdentifier(constructor) && constructor.text === 'Set' && isGlobalIdentifier(constructor, checker);
}

function hasParsedOriginGuard(
  sink: Node,
  target: Expression,
  checker: CheckerAdapter,
  accepted: readonly TargetParse[],
): boolean {
  const value = stableIdentifier(target, sink, checker);
  if (!value) return false;
  return isGuardedByCondition(sink, (condition, truth) => {
    if (ts.isCallExpression(condition) && !usesInlineHostCollection(condition, checker)) return false;
    return checkedAgainstLiteral(
      condition,
      truth,
      (side) => originPropertyMatchesTarget(strip(side), value, sink, checker, accepted),
      checker,
    );
  });
}

function configuredPredicate(sink: Node, target: Expression, context: SecurityRuleContext) {
  const bindings = context.policy?.security?.trustedBindings;
  if (!bindings?.length) return;
  const value = stableIdentifier(target, sink, context.checker);
  if (!value) return;
  return bindings.find(
    (binding) =>
      binding.use === 'redirect-target-predicate' &&
      isGuardedByCondition(sink, (condition, truth) => {
        if (
          !truth ||
          !ts.isCallExpression(condition) ||
          ts.isOptionalChain(condition) ||
          condition.arguments.length !== 1 ||
          !sameValue(condition.arguments[0], value, context.checker)
        )
          return false;
        return trustedBindingAt(condition.expression, 'redirect-target-predicate', context) === binding;
      }),
  );
}

// The branches of `ok ? next : '/'`, written in the redirect call or in the const it reads. A const
// already followed on this path is not followed again, so declarations that read each other end.
function conditionalBranches(
  target: Expression,
  checker: CheckerAdapter,
  visited: Set<Node>,
): Expression[] | undefined {
  let value = strip(target);
  if (ts.isIdentifier(value)) {
    const declaration = constantDeclaration(value, checker);
    if (declaration && visited.has(declaration)) return;
    if (declaration) visited.add(declaration);
    if (declaration?.initializer) value = strip(declaration.initializer);
  }
  return ts.isConditionalExpression(value) ? [value.whenTrue, value.whenFalse] : undefined;
}

function wholeTargetTrace(site: Node, target: Expression, context: SecurityRuleContext): Trace | undefined {
  if (startsWithFixedPath(target, context) || isFixedPathHelperCall(target, context)) return;
  const control = context.taint.urlControl(target);
  if (!control || (control.part === 'path' && !control.rawPathname)) return;
  const { trace } = control;
  // The victim's browser sends its own Host header, so a host taken from it cannot point elsewhere.
  if (isHostHeader(trace)) return;
  if (isOwnRoutePath(site, target, trace, context) || isPathOnRequestOrigin(target, context)) return;
  if (
    isRelativeRedirect(site, target, context) ||
    isProjectValidated(site, target, validatedKinds, context) ||
    hasParsedOriginGuard(site, target, context.checker, ['raw']) ||
    isParsedHostAllowlisted(site, target, context.checker) ||
    isAllowedHost(site, parsedUrlTarget(target), context, false, usesInlineHostCollection) ||
    queryOnlyRedirect(site, target, context) === 'fixed'
  )
    return;
  return trace;
}

// The taint trace of a target a link can still point off-site, judged at `site`. A target that a
// check before `site` does not clear is split into its conditional branches, each judged at its own
// position, so the condition guarding a branch counts as a check.
function unguardedTrace(
  site: Node,
  target: Expression,
  context: SecurityRuleContext,
  visited = new Set<Node>(),
): Trace | undefined {
  const trace = wholeTargetTrace(site, target, context);
  if (!trace) return;
  const branches = conditionalBranches(target, context.checker, visited);
  if (!branches) return trace;
  for (const branch of branches) {
    const branchTrace = unguardedTrace(branch, branch, context, new Set(visited));
    if (branchTrace) return branchTrace;
  }
  return;
}

function reportTarget(node: Node, target: Expression, context: SecurityRuleContext) {
  const trace = unguardedTrace(node, target, context);
  if (!trace) return;
  const queryProof = queryOnlyRedirect(node, target, context);
  const reason =
    queryProof === 'configured'
      ? configuredOriginReason
      : hasParsedOriginGuard(node, target, context.checker, ['based'])
        ? basedParseReason
        : (hopReason(trace) ??
          (refererLabel.test(trace.label) ? refererReason : undefined) ??
          contextualReasonFor(node, target, trace, context));
  const predicate = configuredPredicate(node, target, context);
  const guidance = withBindingGuidance(
    message(trace.label),
    predicate,
    'is checked before this redirect. Verify that it rejects destinations outside the allowed origins.',
  );
  const advice =
    !reason && usesRequestPathBinding(trace)
      ? `${guidance} Removing the query string does not constrain the redirect origin.`
      : guidance;
  // Decided from the source and the configured predicate alone: the settings withdraw it while a
  // contextual reason remains, so a reason a later stage clears does not lose it. A configured
  // predicate checks the target, so the site is not proven open. Request data that only selects a stored record, or
  // that follows a stored value in the target, does not choose the site.
  const confirmed = !predicate && isThirdPartyControllable(trace) && requestDecidesTarget(target, context);
  context.report(node, ruleId, advice, reason, confirmed ? { taint: trace, ...confirmedDetails } : { taint: trace });
}

function checkRedirectCall(call: CallExpression, context: SecurityRuleContext) {
  const target = targetOf(call, context) ?? frameworkRedirectTarget(call, context.checker);
  if (target) reportTarget(call, target, context);
}

function checkNestRedirect(statement: ReturnStatement, context: SecurityRuleContext) {
  const target = nestRedirectTarget(statement, context);
  if (target) reportTarget(statement, target, context);
}

export { checkRedirectCall, checkNestRedirect };
