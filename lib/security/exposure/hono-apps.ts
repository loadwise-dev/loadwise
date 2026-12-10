// Hono apps and their inline or locally declared error handlers.
import { ts } from '../../performance/engine/compiler.js';
import { outermostExpression, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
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

function isHonoRegistration(candidate: Node, context: SecurityRuleContext) {
  const handler = outermostExpression(candidate);
  const registration = handler.parent;
  return (
    ts.isCallExpression(registration) &&
    registration.arguments[0] === handler &&
    methodName(registration) === 'onError' &&
    ts.isPropertyAccessExpression(registration.expression) &&
    isHonoApp(registration.expression.expression, context)
  );
}

function localHandlerName(handler: Node) {
  if (ts.isFunctionDeclaration(handler)) return handler.name;
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return;
  const value = outermostExpression(handler);
  const parent = value.parent;
  if (
    ts.isVariableDeclaration(parent) &&
    parent.initializer === value &&
    hasBitFlag(parent.parent.flags, ts.NodeFlags.Const) &&
    ts.isIdentifier(parent.name)
  )
    return parent.name;
}

// A direct registration can pass the callback itself or a local immutable binding.
function isHonoErrorHandler(handler: Node, context: SecurityRuleContext): boolean {
  if (isHonoRegistration(handler, context)) return true;
  const file = handler.getSourceFile();
  if (!file.text.includes('onError')) return false;
  const name = localHandlerName(handler);
  return (
    name !== undefined &&
    referencesOf(name, file, context.checker).some((reference) => isHonoRegistration(reference, context))
  );
}

export { isHonoErrorHandler };
