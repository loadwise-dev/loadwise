import { ts } from '../../performance/engine/compiler.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { stripExpression } from '../bindings.js';
import { constantText, memberKeyText } from '../constant-text.js';
import { expressRouterFactory } from '../express-registration.js';
import { calledExport, createdBy, reportTraced } from '../injection/shared.js';
import { signatureProvider } from './webhook-providers.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { SecurityRuleContext, Trace } from '../../shared/types.js';

const parserMethods = new Set(['json', 'raw', 'text', 'urlencoded']);
const storeWrites = new Set(['create', 'createMany', 'delete', 'deleteMany', 'update', 'updateMany', 'upsert']);
const stripeConstructors = new Set(['*', 'default', 'Stripe']);
const stripeVerifiers = new Set(['constructEvent', 'constructEventAsync']);
const otherAppMethods = new Set([
  'delete',
  'disable',
  'enable',
  'get',
  'head',
  'listen',
  'options',
  'patch',
  'put',
  'set',
]);
const dynamicPath = /[:*?()+{}[\]\\]/;

function requestReference(node: Expression, request: ParameterDeclaration, context: SecurityRuleContext): boolean {
  const value = stripExpression(node);
  return ts.isIdentifier(value) && context.checker.getSymbolAtLocation(value)?.valueDeclaration === request;
}

// `req.headers`, or a `const` holding it: `const headers = req.headers` or `const { headers } = req`.
function requestHeaders(node: Expression, request: ParameterDeclaration, context: SecurityRuleContext): boolean {
  const value = stripExpression(node);
  if (ts.isPropertyAccessExpression(value))
    return value.name.text === 'headers' && requestReference(value.expression, request, context);
  if (!ts.isIdentifier(value)) return false;
  const binding = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (binding && ts.isBindingElement(binding)) {
    const declaration = binding.parent.parent;
    const key = binding.propertyName ?? (ts.isIdentifier(binding.name) ? binding.name : undefined);
    return (
      !binding.dotDotDotToken &&
      ts.isObjectBindingPattern(binding.parent) &&
      ts.isVariableDeclaration(declaration) &&
      !!(declaration.parent.flags & ts.NodeFlags.Const) &&
      !!key &&
      staticPropertyName(key) === 'headers' &&
      !!declaration.initializer &&
      requestReference(declaration.initializer, request, context)
    );
  }
  if (!binding || !ts.isVariableDeclaration(binding) || !(binding.parent.flags & ts.NodeFlags.Const)) return false;
  const initializer = binding.initializer && stripExpression(binding.initializer);
  return (
    !!initializer &&
    ts.isPropertyAccessExpression(initializer) &&
    initializer.name.text === 'headers' &&
    requestReference(initializer.expression, request, context)
  );
}

// The provider whose signature header this node reads from the request, if any.
function signatureProviderRead(
  node: Node,
  request: ParameterDeclaration,
  context: SecurityRuleContext,
): string | undefined {
  if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
    const [name] = node.arguments;
    if (
      !['get', 'header'].includes(node.expression.name.text) ||
      !requestReference(node.expression.expression, request, context) ||
      !name
    )
      return;
    const text = constantText(name, context.checker);
    return text === undefined ? undefined : signatureProvider(text);
  }
  if (!(ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node))) return;
  const name = memberKeyText(node, context.checker);
  if (name === undefined || !requestHeaders(node.expression, request, context)) return;
  return signatureProvider(name);
}

function signatureRead(node: Node, request: ParameterDeclaration, context: SecurityRuleContext): boolean {
  return signatureProviderRead(node, request, context) !== undefined;
}

function firstMatch<T>(node: Node, pick: (current: Node) => T | undefined): T | undefined {
  if (ts.isFunctionLike(node)) return;
  return pick(node) ?? ts.forEachChild(node, (child) => firstMatch(child, pick));
}

function contains(node: Node, accepts: (current: Node) => boolean): boolean {
  return firstMatch(node, (current) => accepts(current) || undefined) !== undefined;
}

function parsingMiddleware(node: Expression, context: SecurityRuleContext): boolean {
  const value = stripExpression(node);
  if (ts.isArrayLiteralExpression(value)) return value.elements.every((item) => parsingMiddleware(item, context));
  return createdBy(
    value,
    (factory) => {
      if (!ts.isCallExpression(factory)) return false;
      const binding = context.libraryCall(factory);
      if (
        (binding?.module !== 'express' && binding?.module !== 'body-parser') ||
        !parserMethods.has(calledExport(binding) ?? '')
      )
        return false;
      const options = stripExpression(factory.arguments[0]);
      return (
        !options ||
        (ts.isObjectLiteralExpression(options) &&
          options.properties.every((property) => {
            if (ts.isSpreadAssignment(property)) return false;
            const name = staticPropertyName(property.name);
            return name !== undefined && name !== 'verify' && name !== '__proto__';
          }))
      );
    },
    context.checker,
  );
}

function normalizedPath(path: string): string {
  return path.replace(/\/$/, '').toLowerCase();
}

function earlierRegistrationKnown(
  call: CallExpression,
  method: string,
  path: string,
  context: SecurityRuleContext,
): boolean {
  if (otherAppMethods.has(method)) return true;
  if (method !== 'use' && method !== 'all' && method !== 'post') return false;
  const [first] = call.arguments;
  const mount = first && ts.isStringLiteralLike(first) ? normalizedPath(first.text) : undefined;
  // Only disjoint literal registrations can be ignored.
  if (
    mount &&
    !dynamicPath.test(mount) &&
    !dynamicPath.test(path) &&
    path !== mount &&
    (method !== 'use' || !path.startsWith(mount + '/'))
  )
    return true;
  return call.arguments.slice(mount === undefined ? 0 : 1).every((candidate) => parsingMiddleware(candidate, context));
}

function localAppBinding(node: Node, scope: Node): node is VariableDeclaration & { name: Identifier } {
  return (
    ts.isVariableDeclaration(node) &&
    ts.isIdentifier(node.name) &&
    !!(node.parent.flags & ts.NodeFlags.Const) &&
    ts.isVariableStatement(node.parent.parent) &&
    node.parent.parent.parent === scope &&
    !(ts.getCombinedModifierFlags(node) & ts.ModifierFlags.Export)
  );
}

function mountedMiddlewareKnown(route: CallExpression, path: string, context: SecurityRuleContext): boolean {
  if (!ts.isPropertyAccessExpression(route.expression) || !ts.isExpressionStatement(route.parent)) return false;
  const scope = route.parent.parent;
  if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) return false;
  const factory = expressRouterFactory(route.expression.expression, context);
  // A Router can have parent middleware even when its local registrations all use plain parsers.
  if (!factory || calledExport(context.libraryCall(factory)) === 'Router' || !localAppBinding(factory.parent, scope))
    return false;

  const declarations = new Set<Node>();
  const appNames = new Set<string>();
  // A closure can use an alias before its declaration in source order.
  for (const statement of scope.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!localAppBinding(declaration, scope) || expressRouterFactory(declaration.name, context) !== factory) continue;
      declarations.add(declaration);
      appNames.add(declaration.name.text);
    }
  }
  const routePath = normalizedPath(path);
  function unknownUse(node: Node): true | undefined {
    if (ts.isIdentifier(node) && appNames.has(node.text)) {
      const parent = node.parent;
      const symbol = ts.isShorthandPropertyAssignment(parent)
        ? context.checker.getShorthandAssignmentValueSymbol(parent)
        : context.checker.getSymbolAtLocation(node);
      const target = symbol && symbol.flags & ts.SymbolFlags.Alias ? context.checker.getAliasedSymbol(symbol) : symbol;
      const declaration = target?.valueDeclaration;
      if (declaration && ts.isVariableDeclaration(declaration) && declarations.has(declaration)) {
        if (node === declaration.name) return;
        if (ts.isVariableDeclaration(parent) && declarations.has(parent) && parent.initializer === node) return;
        if (!ts.isPropertyAccessExpression(parent) || parent.expression !== node) return true;
        const call = parent.parent;
        if (
          !ts.isCallExpression(call) ||
          call.expression !== parent ||
          !ts.isExpressionStatement(call.parent) ||
          call.parent.parent !== scope
        )
          return true;
        if (call.pos < route.pos && !earlierRegistrationKnown(call, parent.name.text, routePath, context)) return true;
      }
    }
    return ts.forEachChild(node, unknownUse);
  }
  return !ts.forEachChild(scope, unknownUse);
}

function prismaWrite(call: CallExpression, context: SecurityRuleContext): boolean {
  const callee = stripExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !storeWrites.has(callee.name.text)) return false;
  const model = stripExpression(callee.expression);
  return (
    ts.isPropertyAccessExpression(model) &&
    createdBy(
      model.expression,
      (factory) => {
        const binding = context.libraryCall(factory);
        return (
          ts.isNewExpression(factory) &&
          binding?.module === '@prisma/client' &&
          calledExport(binding) === 'PrismaClient'
        );
      },
      context.checker,
    )
  );
}

function bodyTrace(
  expression: Expression,
  request: ParameterDeclaration,
  context: SecurityRuleContext,
): Trace | undefined {
  const trace = context.taint.trace(expression, 'mass-assignment');
  const prefix = `${request.name.getText()}.body`;
  if (trace && (trace.label === prefix || trace.label.startsWith(prefix + '.') || trace.label.startsWith(prefix + '[')))
    return trace;
}

function stripeVerificationCall(call: CallExpression, context: SecurityRuleContext): boolean {
  const callee = stripExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !stripeVerifiers.has(callee.name.text)) return false;
  const receiver = stripExpression(callee.expression);
  return (
    ts.isPropertyAccessExpression(receiver) &&
    receiver.name.text === 'webhooks' &&
    createdBy(
      receiver.expression,
      (factory) => {
        const binding = context.libraryCall(factory);
        return (
          ts.isNewExpression(factory) &&
          binding?.module === 'stripe' &&
          stripeConstructors.has(calledExport(binding) ?? '')
        );
      },
      context.checker,
    )
  );
}

function verifiesOrUsesRequest(
  call: CallExpression,
  request: ParameterDeclaration,
  context: SecurityRuleContext,
): boolean {
  if (signatureRead(call, request, context)) return false;
  // A genuine SDK call on a separate static sample cannot verify this request.
  const payload = stripExpression(call.arguments[0]);
  if (payload && ts.isStringLiteralLike(payload) && stripeVerificationCall(call, context)) return false;
  return call.arguments.some((argument) => forwardsRequest(argument, request, context));
}

// Whether an argument passes on the request, its headers, body data or a signature read from it,
// also when nested in an object such as a PayPal verify-webhook-signature payload or held in a
// local variable whose initializer does so.
function forwardsRequest(
  argument: Expression,
  request: ParameterDeclaration,
  context: SecurityRuleContext,
  visited = new Set<Node>(),
): boolean {
  if (bodyTrace(argument, request, context)) return true;
  return contains(argument, (node) => {
    if (!ts.isExpression(node)) return false;
    if (requestReference(node, request, context) || signatureRead(node, request, context)) return true;
    if (!ts.isIdentifier(node)) return false;
    const binding = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
    // `const { headers } = req` forwards whatever its declaration's initializer holds.
    const declaration =
      binding && ts.isBindingElement(binding)
        ? ts.findAncestor(binding, (parent) => ts.isVariableDeclaration(parent))
        : binding;
    if (!declaration || !ts.isVariableDeclaration(declaration) || visited.has(declaration)) return false;
    visited.add(declaration);
    const initializer = declaration.initializer;
    return (
      (!!initializer && forwardsRequest(initializer, request, context, visited)) || !!bodyTrace(node, request, context)
    );
  });
}

function check(route: CallExpression, context: SecurityRuleContext) {
  const callee = stripExpression(route.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'post') return;
  const [path, ...handlers] = route.arguments;
  const last = stripExpression(handlers.at(-1));
  if (!path || !ts.isStringLiteralLike(path) || !last || !(ts.isArrowFunction(last) || ts.isFunctionExpression(last)))
    return;
  const [request] = last.parameters;
  if (!request || !ts.isIdentifier(request.name) || !ts.isBlock(last.body)) return;
  const provider = firstMatch(last.body, (node) => signatureProviderRead(node, request, context));
  if (!provider) return;
  if (
    !handlers.slice(0, -1).every((candidate) => parsingMiddleware(candidate, context)) ||
    !mountedMiddlewareKnown(route, path.text, context)
  )
    return;

  for (const statement of last.body.statements) {
    const expression = ts.isExpressionStatement(statement) ? stripExpression(statement.expression) : undefined;
    if (expression && ts.isCallExpression(expression) && prismaWrite(expression, context)) {
      const trace = expression.arguments.map((argument) => bodyTrace(argument, request, context)).find(Boolean);
      if (trace) {
        reportTraced(
          context,
          expression,
          'webhook-body-without-verification',
          `This ${provider} webhook writes request-body data to a database before a visible signature check. Verify the event before applying writes.`,
          trace,
          'Confirm whether a parent router or upstream gateway verifies the signature before this handler.',
        );
        return;
      }
    }
    // A verifier may be a provider SDK or project code. A prior call receiving the
    // request, body, or signature leaves verification unclassified.
    if (contains(statement, (node) => ts.isCallExpression(node) && verifiesOrUsesRequest(node, request, context)))
      return;
  }
}

export { check };
