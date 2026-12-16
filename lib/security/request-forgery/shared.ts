// Helpers shared by the request-forgery rules: argument and option lookup, response receivers, hop
// tiering, and the validation evidence that keeps a traced value quiet.
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { importedFrom, stripExpression as strip } from '../bindings.js';
import { isLiteralList } from '../pg-identifier-guards.js';
import { isGuardedByCondition, isReassigned } from '../taint/guards.js';
import { argumentValidations } from '../taint/summaries.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { memberChain, passesChainOwner, samePath } from './member-chain.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, Trace } from '../../shared/types.js';

const secondHopReason = 'Reached through two calls; confirm the intermediate functions do not validate the value.';
// Parameter names that hold an HTTP response (Express, Fastify, Koa, Hono) in practice.
const responseNames = new Set(['res', 'response', 'reply', 'ctx', 'context', 'c']);
// Response methods that return the response, so a chain through them still ends on it.
const chainedResponseMethods = new Set(['status', 'code', 'type', 'set', 'header', 'cookie', 'clearCookie']);
// Trace labels for the Host header: `req.headers.host`, `req.hostname`, `req.get('host')`,
// `@Headers('host') host`.
const hostHeaderLabel =
  /(?:headers?\W+(?:x-forwarded-)?host\b|\b(?:req|request|ctx)\.host(?:name)?\b|\.(?:get|header)\(['"`](?:x-forwarded-)?host['"`]|@HostParam)/i;

function nameText(name: Node | undefined): string | undefined {
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

// The value of property `name` in an object literal argument, for `{ url }` and `{ url: target }`.
function propertyValue(argument: Expression, name: string): Expression | undefined {
  const literal = strip(argument);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    if (ts.isPropertyAssignment(property) && nameText(property.name) === name) return property.initializer;
    if (ts.isShorthandPropertyAssignment(property) && property.name.text === name) return property.name;
  }
}

function calleeName(call: CallExpression): string | undefined {
  const callee = strip(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

// `res.redirect(...)`: the receiver is an identifier named like a response, or `this.res`, possibly
// through chained setters such as `res.status(302).redirect(...)`.
function isResponseReceiver(expression: Expression): boolean {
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

function isHostHeader(trace: Trace): boolean {
  return hostHeaderLabel.test(trace.label);
}

function hopReason(trace: Trace): string | undefined {
  return trace.hops >= 2 ? secondHopReason : undefined;
}

function constantDeclaration(identifier: Identifier, checker: CheckerAdapter): VariableDeclaration | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  return declaration.parent.flags & ts.NodeFlags.Const ? declaration : undefined;
}

// The body of the function around `sink`, or its source file.
function scopeOf(sink: Node): Node {
  const fn = ts.findAncestor(sink, ts.isFunctionLike);
  return (fn && 'body' in fn ? fn.body : undefined) ?? sink.getSourceFile();
}

function stableIdentifier(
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

function sameValue(node: Expression | undefined, reference: Expression | undefined, checker: CheckerAdapter): boolean {
  const value = strip(node);
  const expected = strip(reference);
  if (!value || !expected) return false;
  if (ts.isStringLiteralLike(expected)) return ts.isStringLiteralLike(value) && value.text === expected.text;
  if (!ts.isIdentifier(value) || !ts.isIdentifier(expected)) return false;
  const symbol = checker.getSymbolAtLocation(expected);
  return !!symbol && checker.getSymbolAtLocation(value) === symbol;
}

/** `receiver.method(argument)` with exactly one argument. */
interface MethodCall {
  call: CallExpression;
  receiver: Expression;
}

function methodCall(node: Expression | undefined, method: string): MethodCall | undefined {
  if (!node || !ts.isCallExpression(node) || node.arguments.length !== 1) return;
  const callee = strip(node.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === method)
    return { call: node, receiver: callee.expression };
}

function pathCall(node: Expression | undefined, method: string, context: SecurityRuleContext): node is CallExpression {
  if (!node || !ts.isCallExpression(node)) return false;
  const library = context.libraryCall(node);
  return library?.module === 'path' && (library.method ?? library.exported) === method;
}

function isPathSeparator(node: Expression, checker: CheckerAdapter): boolean {
  const value = strip(node);
  if (ts.isIdentifier(value)) {
    const binding = importedFrom(value, checker);
    return binding?.module === 'path' && binding.exported === 'sep';
  }
  return (
    ts.isPropertyAccessExpression(value) &&
    value.name.text === 'sep' &&
    importedFrom(strip(value.expression), checker)?.module === 'path'
  );
}

// A forward slash literal establishes a boundary on POSIX and cannot match native Windows output.
// A root written only with backslashes, checked against itself plus a backslash, is the Windows
// boundary; on POSIX the resolved path starts with '/' and never passes it, so the check fails
// closed. A backslash can be part of a POSIX filename, so a root that mixes both separators is
// not a boundary. Use the separate path.sep proof for native separators.
function isRootWithSeparator(prefixText: string, root: Expression): boolean {
  if (!ts.isStringLiteralLike(root)) return false;
  const windowsRoot = root.text.includes('\\');
  if (windowsRoot && root.text.includes('/')) return false;
  const separator = windowsRoot ? '\\' : '/';
  const directory = windowsRoot
    ? root.text.replaceAll(/\\+/g, '\\').replace(/\\$/, '')
    : root.text.replaceAll(/\/+/g, '/').replace(/\/$/, '');
  return directory !== '' && prefixText === `${directory}${separator}`;
}

// `left + right` or the template `${left}${right}`.
function prefixOperands(prefix: Expression): [Expression, Expression] | undefined {
  if (ts.isBinaryExpression(prefix)) {
    return prefix.operatorToken.kind === ts.SyntaxKind.PlusToken ? [prefix.left, prefix.right] : undefined;
  }
  if (!ts.isTemplateExpression(prefix) || prefix.head.text !== '' || prefix.templateSpans.length !== 2) return;
  const [first, second] = prefix.templateSpans;
  return first.literal.text === '' && second.literal.text === '' ? [first.expression, second.expression] : undefined;
}

// A path starts inside the resolved root only after the directory boundary, or when its relative
// path is neither an upward traversal nor an absolute path (which can happen across Windows
// drives).
function isContainedPath(sink: Node, expression: Expression, context: SecurityRuleContext): boolean {
  const { checker, taint } = context;
  const target = stableIdentifier(expression, sink, checker);
  const resolved = target && strip(constantDeclaration(target, checker)?.initializer);
  if (
    (!pathCall(resolved, 'resolve', context) && !pathCall(resolved, 'join', context)) ||
    resolved.arguments.length < 2
  ) {
    return false;
  }
  const root = strip(resolved.arguments[0]);
  if (
    !((ts.isStringLiteralLike(root) && root.text) || stableIdentifier(root, sink, checker)) ||
    taint.trace(root, 'path') ||
    taint.trace(root, 'archive-path')
  ) {
    return false;
  }

  function relativeToRoot(node: Expression | undefined): boolean {
    const value = strip(node);
    const alias = value && ts.isIdentifier(value) && stableIdentifier(value, sink, checker);
    const relative = alias ? strip(constantDeclaration(alias, checker)?.initializer) : value;
    return (
      pathCall(relative, 'relative', context) &&
      sameValue(relative.arguments[0], root, checker) &&
      sameValue(relative.arguments[1], target, checker)
    );
  }

  const boundedPrefix = (condition: Expression, truth: boolean) => {
    const found = methodCall(condition, 'startsWith');
    if (!truth || !found || !sameValue(found.receiver, target, checker)) return false;
    const prefix = prefixValue(found.call.arguments[0]);
    if (prefix && ts.isStringLiteralLike(prefix)) return isRootWithSeparator(prefix.text, root);
    const operands = prefix && prefixOperands(prefix);
    if (!operands) return false;
    const [left, right] = operands;
    const resolvedLeft = strip(left);
    return (
      (sameValue(left, root, checker) ||
        (pathCall(resolvedLeft, 'resolve', context) &&
          resolvedLeft.arguments.length === 1 &&
          sameValue(resolvedLeft.arguments[0], root, checker))) &&
      isPathSeparator(right, checker)
    );
  };

  // The prefix expression, followed through a const name and through
  // `root.endsWith(sep) ? root : <root + sep>`, whose true branch already ends in the separator.
  function prefixValue(node: Expression | undefined): Expression | undefined {
    let value = strip(node);
    const alias = value && ts.isIdentifier(value) && constantDeclaration(value, checker);
    if (alias) value = strip(alias.initializer);
    if (!value || !ts.isConditionalExpression(value)) return value;
    const endsWithSeparator = methodCall(strip(value.condition), 'endsWith');
    const separatorChecked =
      endsWithSeparator !== undefined &&
      sameValue(endsWithSeparator.receiver, root, checker) &&
      isPathSeparator(endsWithSeparator.call.arguments[0], checker);
    return separatorChecked && sameValue(value.whenTrue, root, checker) ? strip(value.whenFalse) : undefined;
  }
  return isGuardedByCondition(sink, boundedPrefix) || hasRelativeBoundary(sink, relativeToRoot, context);
}

function hasRelativeBoundary(sink: Node, relativeToRoot: (value: Expression) => boolean, context: SecurityRuleContext) {
  const { checker } = context;
  const rejectsParent = (condition: Expression, truth: boolean) => {
    const found = methodCall(condition, 'startsWith');
    if (truth || !found) return false;
    const prefix = strip(found.call.arguments[0]);
    return ts.isStringLiteralLike(prefix) && prefix.text === '..' && relativeToRoot(found.receiver);
  };
  const rejectsAbsolute = (condition: Expression, truth: boolean) =>
    !truth && pathCall(condition, 'isAbsolute', context) && relativeToRoot(condition.arguments[0]);
  const rejectsParentDirectory = (condition: Expression, truth: boolean) => {
    const found = methodCall(condition, 'startsWith');
    if (truth || !found) return false;
    const prefix = strip(found.call.arguments[0]);
    if (!ts.isBinaryExpression(prefix) || prefix.operatorToken.kind !== ts.SyntaxKind.PlusToken) return false;
    const left = strip(prefix.left);
    return (
      ts.isStringLiteralLike(left) &&
      left.text === '..' &&
      isPathSeparator(prefix.right, checker) &&
      relativeToRoot(found.receiver)
    );
  };
  const rejectsParentValue = (condition: Expression, truth: boolean) => {
    if (!ts.isBinaryExpression(condition)) return false;
    const equality = truth ? ts.SyntaxKind.ExclamationEqualsEqualsToken : ts.SyntaxKind.EqualsEqualsEqualsToken;
    if (condition.operatorToken.kind !== equality) return false;
    const left = strip(condition.left);
    const right = strip(condition.right);
    return (
      (ts.isStringLiteralLike(left) && left.text === '..' && relativeToRoot(right)) ||
      (ts.isStringLiteralLike(right) && right.text === '..' && relativeToRoot(left))
    );
  };
  return (
    isGuardedByCondition(sink, rejectsAbsolute) &&
    (isGuardedByCondition(sink, rejectsParent) ||
      (isGuardedByCondition(sink, rejectsParentValue) && isGuardedByCondition(sink, rejectsParentDirectory)))
  );
}

function checkedAgainstLiteral(
  condition: Expression,
  truth: boolean,
  matches: (node: Expression) => boolean,
  checker: CheckerAdapter,
): boolean {
  if (ts.isCallExpression(condition) && condition.arguments.length === 1 && truth) {
    const list = methodCall(condition, 'has') ?? methodCall(condition, 'includes');
    return list !== undefined && matches(condition.arguments[0]) && isLiteralList(list.receiver, checker);
  }
  if (!ts.isBinaryExpression(condition)) return false;
  const sides = [strip(condition.left), strip(condition.right)];
  const equality = truth ? ts.SyntaxKind.EqualsEqualsEqualsToken : ts.SyntaxKind.ExclamationEqualsEqualsToken;
  return (
    condition.operatorToken.kind === equality &&
    ((matches(sides[0]) && ts.isStringLiteralLike(sides[1])) || (matches(sides[1]) && ts.isStringLiteralLike(sides[0])))
  );
}

// The same value: identifiers of one symbol, or property chains such as `req.query.next` with the
// same names.
function sameReference(node: Expression, reference: Expression, checker: CheckerAdapter): boolean {
  const value = strip(node);
  const expected = strip(reference);
  if (!value || !expected) return false;
  if (ts.isPropertyAccessExpression(expected))
    return (
      ts.isPropertyAccessExpression(value) &&
      value.name.text === expected.name.text &&
      sameReference(value.expression, expected.expression, checker)
    );
  return sameValue(value, expected, checker);
}

// The values a sink argument is built from: identifiers and request property chains, without callee
// names.
function referencedValues(expression: Expression): (Identifier | PropertyAccessExpression)[] {
  const values: (Identifier | PropertyAccessExpression)[] = [];
  (function visit(node: Node): void {
    const value = strip(node);
    if (ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)) values.push(value);
    else ts.forEachChild(value, visit);
  })(expression);
  return values;
}

function validatesValue(
  call: Expression,
  value: Expression,
  kinds: readonly string[],
  modes: readonly string[],
  context: SecurityRuleContext,
): boolean {
  if (!call || !ts.isCallExpression(call)) return false;
  return argumentValidations(call, context.program).some(
    ({ argument, kind, mode }) =>
      kinds.includes(kind) && modes.includes(mode) && sameReference(argument, value, context.checker),
  );
}

// `assertSafe(value);` as an earlier statement of a block around the sink.
function precededByAssertion(
  sink: Node,
  value: Expression,
  kinds: readonly string[],
  context: SecurityRuleContext,
): boolean {
  for (
    let child: Node = sink, parent: Node = sink.parent;
    parent && !ts.isFunctionLike(child);
    child = parent, parent = parent.parent
  ) {
    if (!ts.isBlock(parent)) continue;
    const earlier = parent.statements.slice(
      0,
      parent.statements.findIndex((statement) => statement === child),
    );
    const asserted = earlier.some(
      (statement) =>
        ts.isExpressionStatement(statement) &&
        validatesValue(strip(statement.expression), value, kinds, ['throws'], context),
    );
    if (asserted) return true;
  }
  return false;
}

// A project helper accepted the value (see lib/shared/analysis/function-summaries.ts) before the sink, by
// condition or by throwing. Helpers that return a sanitized copy are handled by the taint engine,
// which then traces nothing.
function isProjectValidated(
  sink: Node,
  expression: Expression,
  kinds: readonly string[],
  context: SecurityRuleContext,
): boolean {
  const sinkKind = kinds.includes('path') ? 'path' : 'redirect';
  const inputs = referencedValues(expression).filter((value) => context.taint.trace(value, sinkKind));
  return (
    inputs.length > 0 &&
    inputs.every(
      (value) =>
        isGuardedByCondition(
          sink,
          (condition, truth) => truth && validatesValue(strip(condition), value, kinds, ['boolean', 'throws'], context),
        ) || precededByAssertion(sink, value, kinds, context),
    )
  );
}

const hostFields = new Set(['hostname', 'host', 'origin']);
const urlValueProperties = new Set([...hostFields, 'href', 'protocol', 'port', 'pathname', 'search', 'hash']);

function isNonEscapingUrlRead(node: Identifier, checker: CheckerAdapter): boolean {
  const parent = node.parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === node) {
    if (urlValueProperties.has(parent.name.text)) return true;
    const call = parent.parent;
    return (
      parent.name.text === 'toString' &&
      ts.isCallExpression(call) &&
      call.expression === parent &&
      call.arguments.length === 0
    );
  }
  if (
    ts.isCallExpression(parent) &&
    parent.arguments.length === 1 &&
    parent.arguments[0] === node &&
    isUnshadowedGlobal(strip(parent.expression), 'String', checker)
  )
    return true;
  if (ts.isTemplateSpan(parent) && parent.expression === node) return true;
  return false;
}

function urlReferenceEscapes(sink: Node, target: Identifier, checker: CheckerAdapter): boolean {
  const scope = scopeOf(sink);
  const declaration = checker.getSymbolAtLocation(target)?.valueDeclaration;
  if (
    !declaration ||
    declaration.getSourceFile() !== scope.getSourceFile() ||
    declaration.getStart() < scope.getStart() ||
    declaration.end > scope.end
  )
    return true;
  const declaredName = 'name' in declaration ? declaration.name : undefined;
  const sinkStart = sink.getStart();
  return Boolean(
    (function visit(node: Node): boolean | undefined {
      if (node.getStart() >= sinkStart) return false;
      if (node !== declaredName && ts.isIdentifier(node) && sameValue(node, target, checker)) {
        return !isNonEscapingUrlRead(node, checker);
      }
      return ts.forEachChild(node, visit);
    })(scope),
  );
}

function unwrapUrlString(expression: Expression, checker: CheckerAdapter): Expression {
  const value = strip(expression);
  if (ts.isPropertyAccessExpression(value) && value.name.text === 'href') return value.expression;
  if (ts.isCallExpression(value)) {
    const callee = strip(value.expression);
    if (value.arguments.length === 0 && ts.isPropertyAccessExpression(callee) && callee.name.text === 'toString')
      return callee.expression;
    if (value.arguments.length === 1 && isUnshadowedGlobal(callee, 'String', checker)) return value.arguments[0];
  }
  if (
    ts.isTemplateExpression(value) &&
    value.head.text === '' &&
    value.templateSpans.length === 1 &&
    value.templateSpans[0].literal.text === ''
  )
    return value.templateSpans[0].expression;
  return expression;
}

function isAllowedHost(
  sink: Node,
  expression: Expression,
  context: SecurityRuleContext,
  hostOnly: boolean,
  acceptsCollection?: (condition: CallExpression, checker: CheckerAdapter) => boolean,
): boolean {
  const { checker } = context;
  const target = stableIdentifier(
    hostOnly ? expression : unwrapUrlString(expression, checker),
    sink,
    checker,
    !hostOnly,
  );
  if (!target) return false;
  if (!hostOnly) {
    const parsed = strip(constantDeclaration(target, checker)?.initializer);
    if (
      !parsed ||
      !ts.isNewExpression(parsed) ||
      !isUrlConstructor(strip(parsed.expression), checker) ||
      urlReferenceEscapes(sink, target, checker)
    ) {
      return false;
    }
  }
  function matches(node: Expression) {
    if (hostOnly) return sameValue(node, target, checker);
    const property = strip(node);
    return (
      ts.isPropertyAccessExpression(property) &&
      hostFields.has(property.name.text) &&
      sameValue(property.expression, target, checker)
    );
  }
  return isGuardedByCondition(sink, (condition, truth) => {
    if (ts.isCallExpression(condition) && acceptsCollection && !acceptsCollection(condition, checker)) return false;
    return checkedAgainstLiteral(condition, truth, matches, checker);
  });
}

function isHttpsOriginList(expression: Expression): boolean {
  const list = strip(expression);
  if (!ts.isArrayLiteralExpression(list) || !list.elements.length) return false;
  return list.elements.every((entry) => {
    if (!ts.isStringLiteralLike(entry)) return false;
    const url = URL.parse(entry.text);
    return url?.protocol === 'https:' && url.origin === entry.text;
  });
}

function localOriginPredicate(condition: CallExpression, target: Identifier, checker: CheckerAdapter): boolean {
  const callee = strip(condition.expression);
  if (!ts.isIdentifier(callee) || !sameValue(condition.arguments[0], target, checker)) return false;
  const symbol = checker.getSymbolAtLocation(callee);
  const helper = symbol?.valueDeclaration;
  if (!symbol || !helper || !ts.isFunctionDeclaration(helper) || helper.parameters.length !== 1 || !helper.body)
    return false;
  if (helper.asteriskToken || ts.getCombinedModifierFlags(helper) & ts.ModifierFlags.Async) return false;
  if (isReassigned(condition.getSourceFile(), symbol, checker)) return false;
  const parameter = helper.parameters[0].name;
  if (!ts.isIdentifier(parameter)) return false;
  const statements = helper.body.statements;
  const returned = statements.at(-1);
  if (!returned || !ts.isReturnStatement(returned)) return false;
  const membership = methodCall(strip(returned.expression), 'includes');
  if (!membership || !sameValue(membership.call.arguments[0], parameter, checker)) return false;
  if (statements.length === 1) return isHttpsOriginList(membership.receiver);
  const first = statements[0];
  if (statements.length !== 2 || !ts.isVariableStatement(first)) return false;
  const receiver = strip(membership.receiver);
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = constantDeclaration(receiver, checker);
  return (
    !!declaration?.initializer &&
    first.declarationList.declarations.length === 1 &&
    first.declarationList.declarations[0] === declaration &&
    isHttpsOriginList(declaration.initializer)
  );
}

function isAllowedOriginPrefix(sink: Node, expression: Expression, checker: CheckerAdapter): boolean {
  const resolved = strip(expression);
  const target = ts.isIdentifier(resolved) ? strip(constantDeclaration(resolved, checker)?.initializer) : resolved;
  if (!target || !ts.isTemplateExpression(target) || target.head.text !== '' || target.templateSpans.length !== 1)
    return false;
  const [span] = target.templateSpans;
  if (!span.literal.text.startsWith('/')) return false;
  const originValue = strip(span.expression);
  if (!ts.isIdentifier(originValue)) return false;
  const originSymbol = checker.getSymbolAtLocation(originValue);
  const originDeclaration = originSymbol?.valueDeclaration;
  const binding =
    originDeclaration && ts.isBindingElement(originDeclaration)
      ? ts.findAncestor(originDeclaration, ts.isVariableDeclaration)
      : undefined;
  const originScope = originDeclaration ? scopeOf(originDeclaration) : undefined;
  const sinkScope = scopeOf(sink);
  const origin =
    stableIdentifier(originValue, sink, checker) ??
    (originSymbol &&
    binding &&
    binding.parent.flags & ts.NodeFlags.Const &&
    !isReassigned(sinkScope, originSymbol, checker) &&
    (!originScope || originScope === sinkScope || !isReassigned(originScope, originSymbol, checker))
      ? originValue
      : undefined);
  return (
    !!origin &&
    isGuardedByCondition(sink, (condition, truth) => {
      if (!truth || !ts.isCallExpression(condition) || condition.arguments.length !== 1) return false;
      const list = methodCall(condition, 'includes');
      return (
        (!!list && sameValue(condition.arguments[0], origin, checker) && isHttpsOriginList(list.receiver)) ||
        localOriginPredicate(condition, origin, checker)
      );
    })
  );
}

// Reject characters the URL parser treats as alternate separators or removes before interpreting
// the path.
function rejectsRedirectSeparators(pattern: string): boolean {
  if (!pattern.startsWith('/[') || !pattern.endsWith(']/')) return false;
  const body = pattern.slice(2, -2);
  if (!/^(?:\\[\\trn])+$/.test(body)) return false;
  const escapes = new Set(body.match(/\\[\\trn]/g));
  return escapes.size === 4;
}

// A guard reads the redirect target when it names the same const or parameter, or the same property
// chain on a root that nothing reassigns, writes a property of or hands to a call before the redirect.
function targetMatcher(sink: Node, expression: Expression, checker: CheckerAdapter) {
  const target = stableIdentifier(expression, sink, checker);
  if (target) return (node: Expression) => sameValue(node, target, checker);
  const chain = memberChain(expression);
  const root = chain && stableIdentifier(chain.root, sink, checker, true);
  if (!chain || !root || passesChainOwner(scopeOf(sink), chain, (node) => sameValue(node, root, checker))) return;
  return (node: Expression) => {
    const candidate = memberChain(node);
    return !!candidate && samePath(candidate.path, chain.path) && sameValue(candidate.root, root, checker);
  };
}

function isRelativeRedirect(sink: Node, expression: Expression, context: SecurityRuleContext): boolean {
  const { checker } = context;
  const matches = targetMatcher(sink, expression, checker);
  if (!matches) return false;
  if (isGuardedByCondition(sink, (condition, truth) => checkedAgainstLiteral(condition, truth, matches, checker))) {
    return true;
  }
  const prefix = (condition: Expression, expected: string) => {
    const found = methodCall(condition, 'startsWith');
    if (!found) return false;
    const value = strip(found.call.arguments[0]);
    return ts.isStringLiteralLike(value) && value.text === expected && matches(found.receiver);
  };
  const unsafeSeparator = (condition: Expression) => {
    const found = methodCall(condition, 'test');
    if (!found) return false;
    const pattern = strip(found.receiver);
    return (
      ts.isRegularExpressionLiteral(pattern) &&
      rejectsRedirectSeparators(pattern.text) &&
      matches(found.call.arguments[0])
    );
  };
  return (
    isGuardedByCondition(sink, (condition, truth) => truth && prefix(condition, '/')) &&
    isGuardedByCondition(sink, (condition, truth) => !truth && prefix(condition, '//')) &&
    isGuardedByCondition(sink, (condition, truth) => !truth && unsafeSeparator(condition))
  );
}

export {
  strip,
  scopeOf,
  nameText,
  propertyValue,
  calleeName,
  isResponseReceiver,
  hopReason,
  isHostHeader,
  constantDeclaration,
  stableIdentifier,
  sameValue,
  checkedAgainstLiteral,
  urlReferenceEscapes,
  isContainedPath,
  hasRelativeBoundary,
  pathCall,
  isAllowedHost,
  isAllowedOriginPrefix,
  isRelativeRedirect,
  isProjectValidated,
};
