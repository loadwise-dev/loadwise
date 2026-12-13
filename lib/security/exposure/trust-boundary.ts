// `trust-boundary-violation`: request data written into application-wide state that every request
// and every rendered view trusts: Express `app.locals` (also through `req.app` / `res.app`) and Koa
// `app.context`. Per-user stores such as the session are left alone: storing the caller's own input
// there is routine.
import { ts } from '../../shared/analysis/compiler.js';
import { declaredTypeImport, declaringModule, importedFrom } from '../bindings.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  PropertyName,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'trust-boundary-violation';
const sharedStores = new Set(['locals', 'context']);
const appModules = new Set(['express', 'koa']);
// `@types/express` and `@types/koa` normalize to these names.
const appTypeModules = new Set(['express', 'express-serve-static-core', 'koa']);
// Express names its app `Application` (and `Express`, what `express()` returns); Koa's class is `Application`.
const appTypeNames = new Set(['Application', 'Express']);

function declarationOf(identifier: Identifier, context: SecurityRuleContext) {
  return context.checker.getSymbolAtLocation(identifier)?.declarations?.[0];
}

// `express()`, `new Koa()` or `new (require('koa'))()`.
function isAppFactory(initializer: Expression | undefined, context: SecurityRuleContext) {
  const created = initializer && ts.skipOuterExpressions(initializer);
  if (!created || (!ts.isCallExpression(created) && !ts.isNewExpression(created))) return false;
  return appModules.has(importedFrom(ts.skipOuterExpressions(created.expression), context.checker)?.module ?? '');
}

// The annotated type is the application type that Express or Koa declares. When the checker cannot
// resolve it (package not installed), the annotation's name must be imported from one of them; a local
// or unrelated type named `Application` is not an app, and neither is Express's per-request `Response`.
function hasAppType(app: Identifier, context: SecurityRuleContext) {
  const type = context.checker.getTypeAtLocation(app);
  const typeSymbol = type.getSymbol() ?? type.aliasSymbol;
  const typeDeclaration = typeSymbol?.declarations?.[0];
  if (typeSymbol && typeDeclaration)
    return (
      appTypeNames.has(typeSymbol.name) && appTypeModules.has(declaringModule(typeDeclaration, context.checker) ?? '')
    );
  const imported = declaredTypeImport(app, context.checker);
  if (!imported || !appTypeModules.has(imported.module)) return false;
  // Koa's default export is its `Application` class.
  return appTypeNames.has(imported.exported ?? '') || (imported.module === 'koa' && imported.exported === 'default');
}

// An `app` binding created by Express or Koa, or declared with an Express or Koa application type.
// A fresh `{ locals: {} }` object named `app` lives only as long as the request.
function isAppBinding(app: Identifier, context: SecurityRuleContext) {
  const declaration = declarationOf(app, context);
  if (!declaration || (!ts.isVariableDeclaration(declaration) && !ts.isParameter(declaration))) return false;
  if (declaration.type) return hasAppType(app, context);
  return ts.isVariableDeclaration(declaration) && isAppFactory(declaration.initializer, context);
}

// `req.app`, `res.app` or `ctx.app` on a handler parameter; `req.body.app` is request data.
function isRequestApp(owner: PropertyAccessExpression, context: SecurityRuleContext) {
  const holder = ts.skipOuterExpressions(owner.expression);
  if (owner.name.text !== 'app' || !ts.isIdentifier(holder)) return false;
  const declaration = declarationOf(holder, context);
  return !!declaration && ts.isParameter(declaration);
}

// `req.app.locals`, `app.locals`, `ctx.app.context`: the store a write lands in.
function isSharedStore(node: Expression, context: SecurityRuleContext) {
  const store = ts.skipOuterExpressions(node);
  if (!ts.isPropertyAccessExpression(store) || !sharedStores.has(store.name.text)) return false;
  const owner = ts.skipOuterExpressions(store.expression);
  if (ts.isIdentifier(owner)) return owner.text === 'app' && isAppBinding(owner, context);
  return ts.isPropertyAccessExpression(owner) && isRequestApp(owner, context);
}

function report(node: Node, value: Expression, context: SecurityRuleContext) {
  // Any anchored allowlist validates a stored value, including a single character class with spaces
  // and dots as schema validators write them; escaping for another sink's syntax does not.
  const trace = context.taint.trace(value, 'trust-boundary');
  if (!trace) return;
  context.report(
    node,
    ruleId,
    `Request data (\`${trace.label}\`) is stored in application-wide state that every later request and view trusts. Validate it against an allowlist first, or keep it in per-request or per-user state.`,
    undefined,
    { taint: trace },
  );
}

// `req.app.locals.banner = req.query.text` and `req.app.locals['banner'] = ...`.
function checkAssignment(expression: BinaryExpression, context: SecurityRuleContext) {
  if (expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = ts.skipOuterExpressions(expression.left);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return;
  if (!isSharedStore(target.expression, context)) return;
  report(target, expression.right, context);
}

// One value copied into the store. `keys` lists the property names it may write; undefined when they
// are unknown (a variable source, a spread of one, or a computed key), so it may replace any earlier key.
interface CopiedValue {
  node: Node;
  value: Expression;
  keys: readonly string[] | undefined;
}

function staticKey(name: PropertyName) {
  if (ts.isIdentifier(name) || ts.isStringLiteralLike(name) || ts.isNumericLiteral(name)) return name.text;
}

// The keys an expression writes when spread or assigned, if it is an object literal of static keys.
function literalKeys(expression: Expression): string[] | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(value)) return;
  const keys: string[] = [];
  for (const property of value.properties) {
    const key = ts.isSpreadAssignment(property) ? undefined : property.name && staticKey(property.name);
    if (key === undefined) return;
    keys.push(key);
  }
  return keys;
}

function copiedValues(source: Expression): CopiedValue[] {
  const value = ts.skipOuterExpressions(source);
  if (!ts.isObjectLiteralExpression(value)) return [{ node: source, value: source, keys: literalKeys(source) }];
  return value.properties.flatMap((property): CopiedValue[] => {
    if (ts.isSpreadAssignment(property))
      return [{ node: property, value: property.expression, keys: literalKeys(property.expression) }];
    const key = property.name && staticKey(property.name);
    const keys = key === undefined ? undefined : [key];
    if (ts.isPropertyAssignment(property)) return [{ node: property, value: property.initializer, keys }];
    if (ts.isShorthandPropertyAssignment(property)) return [{ node: property, value: property.name, keys }];
    return [];
  });
}

// A later value that writes every key this one writes, or may write any key, discards it.
function isReplaced(copied: CopiedValue, later: readonly CopiedValue[]) {
  if (!copied.keys) return false;
  return copied.keys.every((key) => later.some((next) => !next.keys || next.keys.includes(key)));
}

// `Object.assign(req.app.locals, { banner: req.query.text })`.
function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'assign') return;
  if (callee.expression.getText() !== 'Object') return;
  const [target, ...sources] = call.arguments;
  if (!target || !isSharedStore(target, context)) return;
  const copied = sources.flatMap(copiedValues);
  copied.forEach((entry, index) => {
    if (!isReplaced(entry, copied.slice(index + 1))) report(entry.node, entry.value, context);
  });
}

export { checkAssignment, checkCall };
