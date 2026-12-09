// Hono apps and their `app.onError((err, c) => ...)` error handlers.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import { unwrap, methodName } from './literals.js';
import type { Expression, Node } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const honoModule = /^hono(?:\/|$)/;

// `app` in `app.onError(...)` is a `new Hono()` from the hono package.
function isHonoApp(receiver: Expression, context: SecurityRuleContext) {
  const node = unwrap(receiver);
  if (!ts.isIdentifier(node)) return false;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  const initializer = unwrap(declaration.initializer);
  if (!initializer || !ts.isNewExpression(initializer)) return false;
  const constructor = unwrap(initializer.expression);
  return honoModule.test(importedFrom(constructor, context.checker)?.module ?? '');
}

// `handler` is the callback of `app.onError(handler)` on a Hono app.
function isHonoErrorHandler(handler: Node, context: SecurityRuleContext) {
  const registration = handler.parent;
  return (
    ts.isCallExpression(registration) &&
    registration.arguments[0] === handler &&
    methodName(registration) === 'onError' &&
    ts.isPropertyAccessExpression(registration.expression) &&
    isHonoApp(registration.expression.expression, context)
  );
}

export { isHonoErrorHandler };
