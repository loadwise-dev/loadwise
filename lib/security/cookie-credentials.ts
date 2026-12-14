import { ts } from '../shared/analysis/compiler.js';
import { memberKeyText } from './constant-text.js';
import { hasBitMask, isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import { isUnshadowedGlobal, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  Node,
  ParameterDeclaration,
} from 'typescript';

const maximumCallbackAliases = 4;

function inlineHandler(expression: Expression) {
  const value = unwrapExpression(expression);
  return ts.isArrowFunction(value) || (ts.isFunctionExpression(value) && !value.asteriskToken) ? value : undefined;
}

function runtimeParameters(handler: ArrowFunction | FunctionExpression): readonly ParameterDeclaration[] {
  const [first] = handler.parameters;
  return first && ts.isIdentifier(first.name) && first.name.text === 'this'
    ? handler.parameters.slice(1)
    : handler.parameters;
}
function returnedInlineHandler(declaration: Node | undefined) {
  if (
    !declaration ||
    !(ts.isFunctionDeclaration(declaration) || ts.isArrowFunction(declaration) || ts.isFunctionExpression(declaration))
  )
    return;
  if (!declaration.body) return;
  if (!ts.isBlock(declaration.body)) return inlineHandler(declaration.body);
  const last = declaration.body.statements.at(-1);
  if (last && ts.isReturnStatement(last) && last.expression) return inlineHandler(last.expression);
}

function resolveCallback(expression: Expression, checker: CheckerAdapter) {
  const direct = inlineHandler(expression);
  if (direct) return direct;
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call) || call.arguments.length !== 0) return;
  return returnedInlineHandler(checker.getResolvedSignature(call)?.declaration);
}

// A namespace member is stable only when it names a declaration in the imported module itself.
function namespaceFunctionBinding(value: Expression, checker: CheckerAdapter) {
  if (!ts.isPropertyAccessExpression(value) || ts.isOptionalChain(value)) return;
  const receiver = unwrapExpression(value.expression);
  if (!ts.isIdentifier(receiver)) return;
  const namespace = checker.getSymbolAtLocation(receiver);
  const importBinding = namespace?.declarations?.[0];
  if (!namespace || !importBinding || !ts.isNamespaceImport(importBinding) || importBinding.parent.isTypeOnly) return;
  const binding = checker.getSymbolAtLocation(value.name);
  const source = binding?.valueDeclaration?.getSourceFile();
  const module = checker.getAliasedSymbol(namespace);
  return source && module?.declarations?.includes(source) ? binding : undefined;
}

function immutableFunctionValue(expression: Expression, checker: CheckerAdapter) {
  let value = unwrapExpression(expression);
  for (let depth = 0; depth < maximumCallbackAliases; depth++) {
    if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) break;
    const binding = ts.isIdentifier(value)
      ? checker.getSymbolAtLocation(value)
      : namespaceFunctionBinding(value, checker);
    if (!binding) return;
    const target = hasBitMask(binding.flags, ts.SymbolFlags.Alias, ts.SymbolFlags.Alias)
      ? checker.getAliasedSymbol(binding)
      : binding;
    const declaration = target.valueDeclaration;
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !isConstDeclaration(declaration) ||
      !declaration.initializer ||
      declaration.getSourceFile().isDeclarationFile
    )
      return;
    value = unwrapExpression(declaration.initializer);
  }
  return inlineHandler(value);
}

function forwardedWrapperBody(factory: Node) {
  if (!(ts.isArrowFunction(factory) || ts.isFunctionExpression(factory))) return;
  if (!ts.isBlock(factory.body)) return factory.body;
  if (factory.body.statements.length !== 1) return;
  const [statement] = factory.body.statements;
  if (ts.isReturnStatement(statement)) return statement.expression;
  if (ts.isExpressionStatement(statement)) return statement.expression;
}

// Inline handlers, zero-arg handler factories, and transparent local wrappers whose returned
// middleware directly forwards its request to the callback, including
// Promise.resolve(callback(req, res, next)).catch(next).
function forwardedHandler(argument: Expression, checker: CheckerAdapter) {
  const direct = resolveCallback(argument, checker);
  if (direct) return direct;
  if (!ts.isCallExpression(argument) || argument.arguments.length !== 1) return;
  const wrapped = unwrapExpression(argument.arguments[0]);
  const callback = resolveCallback(wrapped, checker);
  if (!callback && !ts.isIdentifier(wrapped)) return;
  const factory = immutableFunctionValue(argument.expression, checker);
  if (!factory) return;
  const [factoryParameter] = runtimeParameters(factory);
  if (!factoryParameter) return;
  const body = forwardedWrapperBody(factory);
  const middleware = body && inlineHandler(body);
  if (!middleware) return;
  const parameters = runtimeParameters(middleware);
  const [request] = parameters;
  // Express uses a separate dispatch path for four-argument error middleware.
  if (
    !request ||
    (parameters.length >= 4 &&
      parameters.slice(0, 4).every((parameter) => !parameter.initializer && !parameter.dotDotDotToken))
  )
    return;
  const inner = forwardedWrapperBody(middleware);
  if (!inner) return;
  let value = unwrapExpression(inner);
  if (ts.isVoidExpression(value)) value = unwrapExpression(value.expression);
  if (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'catch'
  ) {
    value = unwrapExpression(value.expression.expression);
  }
  if (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'resolve' &&
    isUnshadowedGlobal(value.expression.expression, 'Promise', checker) &&
    value.arguments.length === 1
  ) {
    value = unwrapExpression(value.arguments[0]);
  }
  if (!ts.isCallExpression(value) || !ts.isIdentifier(value.expression) || !value.arguments.length) return;
  if (
    checker.getSymbolAtLocation(value.expression)?.valueDeclaration !== factoryParameter ||
    checker.getSymbolAtLocation(value.arguments[0])?.valueDeclaration !== request
  )
    return;
  return callback ?? (ts.isIdentifier(wrapped) ? immutableFunctionValue(wrapped, checker) : undefined);
}

function requestCookie(value: Expression, request: ParameterDeclaration, checker: CheckerAdapter) {
  const access = unwrapExpression(value);
  if (!(ts.isElementAccessExpression(access) || ts.isPropertyAccessExpression(access))) return false;
  const store = unwrapExpression(access.expression);
  return (
    ts.isPropertyAccessExpression(store) &&
    ['cookies', 'signedCookies'].includes(store.name.text) &&
    ts.isIdentifier(store.expression) &&
    checker.getSymbolAtLocation(store.expression)?.valueDeclaration === request
  );
}

// Follow a directly returned request cookie through one local helper and an optional immutable
// token binding. A helper that only reads a cookie while returning a body credential is unrelated.
function credentialSource(expression: Expression, request: ParameterDeclaration, checker: CheckerAdapter) {
  let value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const initial = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (
      !initial ||
      !ts.isVariableDeclaration(initial) ||
      !(initial.parent.flags & ts.NodeFlags.Const) ||
      !initial.initializer
    )
      return false;
    value = unwrapExpression(initial.initializer);
  }
  if (requestCookie(value, request, checker)) return true;
  if (
    !ts.isCallExpression(value) ||
    !value.arguments[0] ||
    checker.getSymbolAtLocation(value.arguments[0])?.valueDeclaration !== request
  )
    return false;
  const helper = checker.getResolvedSignature(value)?.declaration;
  if (!helper || !ts.isFunctionDeclaration(helper) || !helper.body || !helper.parameters[0]) return false;
  const parameter = helper.parameters[0];
  function returnsCookie(node: Node): boolean | undefined {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node))
      return node.expression && requestCookie(node.expression, parameter, checker) ? true : undefined;
    return ts.forEachChild(node, returnsCookie);
  }
  return !!returnsCookie(helper.body);
}

function consumesCookieCredential(argument: Expression, checker: CheckerAdapter) {
  const handler = forwardedHandler(argument, checker);
  const request = handler && runtimeParameters(handler)[0];
  if (!handler || !request) return false;
  function consumes(call: CallExpression, request: ParameterDeclaration) {
    const callee = call.expression;
    if (
      !ts.isPropertyAccessExpression(callee) ||
      !['logout', 'refresh', 'authenticate'].includes(callee.name.text) ||
      !ts.isIdentifier(callee.expression) ||
      !call.arguments[0] ||
      !credentialSource(call.arguments[0], request, checker)
    )
      return false;
    const receiver = checker.getSymbolAtLocation(callee.expression)?.valueDeclaration;
    if (!receiver || !ts.isVariableDeclaration(receiver) || !(receiver.parent.flags & ts.NodeFlags.Const)) return false;
    const service = receiver.initializer;
    return (
      !!service &&
      ts.isNewExpression(service) &&
      ts.isIdentifier(service.expression) &&
      /^(?:Auth|Authentication|Session)Service$/.test(service.expression.text)
    );
  }
  function visit(node: Node): boolean | undefined {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node) && request && consumes(node, request)) return true;
    return ts.forEachChild(node, visit);
  }
  return !!visit(handler.body);
}

const sessionIdentityPattern = /^(?:user|userId|account|accountId|passport)$/i;
// `__Host-` and `__Secure-` are browser-enforced prefixes that keep the name's meaning.
const credentialCookiePattern =
  /^(?:__(?:Host|Secure)-)?(?:session(?:id)?|sid|auth(?:token)?|(?:access|refresh)[_-]?token|jwt|token)$/i;

function isExitsStatement(node: Node | undefined): boolean {
  if (!node) return false;
  if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) return true;
  return (
    ts.isBlock(node) &&
    node.statements.some((statement) => ts.isReturnStatement(statement) || ts.isThrowStatement(statement))
  );
}

function cookieCredentialReadName(expression: Expression, request: ParameterDeclaration, checker: CheckerAdapter) {
  const access = unwrapExpression(expression);
  if (!requestCookie(access, request, checker)) return;
  if (!(ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access))) return;
  return memberKeyText(access, checker);
}

// The value is the credential cookie itself or the direct result of a call that receives it, such
// as `sessions.get(req.cookies.token)`; a cookie nested in an unrelated write does not count.
function derivesFromCredentialCookie(
  expression: Expression,
  request: ParameterDeclaration,
  checker: CheckerAdapter,
): boolean {
  let value = unwrapExpression(expression);
  if (ts.isAwaitExpression(value)) value = unwrapExpression(value.expression);
  const candidates = ts.isCallExpression(value) ? value.arguments : [value];
  return candidates.some((candidate) => {
    const name = cookieCredentialReadName(candidate, request, checker);
    return name !== undefined && credentialCookiePattern.test(name);
  });
}

// A leading rejection based on the handler's request parameter distinguishes a credential read
// from merely issuing a response cookie. Other handler shapes keep contextual guidance.
function guardsOnCookieIdentity(handlerArg: Expression | undefined, checker: CheckerAdapter) {
  const handler = handlerArg && forwardedHandler(handlerArg, checker);
  if (!handler || !ts.isBlock(handler.body)) return false;
  const request = runtimeParameters(handler)[0];
  if (!request || !ts.isIdentifier(request.name)) return false;
  const [first, second] = handler.body.statements;
  if (
    first &&
    ts.isVariableStatement(first) &&
    first.declarationList.declarations.length === 1 &&
    second &&
    ts.isIfStatement(second) &&
    isExitsStatement(second.thenStatement)
  ) {
    const [decl] = first.declarationList.declarations;
    const condition = unwrapExpression(second.expression);
    if (
      ts.isIdentifier(decl.name) &&
      decl.initializer &&
      derivesFromCredentialCookie(decl.initializer, request, checker) &&
      ts.isPrefixUnaryExpression(condition) &&
      condition.operator === ts.SyntaxKind.ExclamationToken &&
      ts.isIdentifier(unwrapExpression(condition.operand)) &&
      checker.getSymbolAtLocation(unwrapExpression(condition.operand))?.valueDeclaration === decl
    ) {
      return true;
    }
  }
  const guard = first;
  if (!guard || !ts.isIfStatement(guard) || !isExitsStatement(guard.thenStatement)) return false;
  const condition = unwrapExpression(guard.expression);
  if (!ts.isPrefixUnaryExpression(condition) || condition.operator !== ts.SyntaxKind.ExclamationToken) return false;
  const field = unwrapExpression(condition.operand);
  if (!(ts.isPropertyAccessExpression(field) || ts.isElementAccessExpression(field))) return false;
  const store = unwrapExpression(field.expression);
  if (!ts.isPropertyAccessExpression(store) || !ts.isIdentifier(store.expression)) return false;
  if (checker.getSymbolAtLocation(store.expression)?.valueDeclaration !== request) return false;
  const name = memberKeyText(field, checker) ?? '';
  if (store.name.text === 'session') return sessionIdentityPattern.test(name);
  return ['cookies', 'signedCookies'].includes(store.name.text) && credentialCookiePattern.test(name);
}

export {
  consumesCookieCredential,
  credentialCookiePattern,
  forwardedHandler,
  guardsOnCookieIdentity,
  sessionIdentityPattern,
};
