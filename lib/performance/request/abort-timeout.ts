// A request bounded by an AbortController that a timer aborts in the same function. The controller
// only bounds requests that receive it, so an unrelated controller and timer in the function do not
// hide another request.
import { ts } from '../engine/compiler.js';
import type { CallExpression, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function isAbortSignalTimeout(node: CallExpression): boolean {
  return (
    ts.isPropertyAccessExpression(node.expression) &&
    ts.isIdentifier(node.expression.expression) &&
    node.expression.expression.text === 'AbortSignal' &&
    node.expression.name.text === 'timeout'
  );
}

// Whether `node` mentions a controller, directly or through the initializer of a `const` it names,
// such as `const signal = controller.signal`.
function mentionsController(
  node: Node,
  controllers: Set<VariableDeclaration>,
  checker: CheckerAdapter,
  followed = new Set<Node>(),
): boolean {
  if (ts.isIdentifier(node)) return identifierMentionsController(node, controllers, checker, followed);
  return !!ts.forEachChild(node, (child) => mentionsController(child, controllers, checker, followed) || undefined);
}

function identifierMentionsController(
  identifier: Identifier,
  controllers: Set<VariableDeclaration>,
  checker: CheckerAdapter,
  followed: Set<Node>,
): boolean {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  if (controllers.has(declaration)) return true;
  const initializer = declaration.parent.flags & ts.NodeFlags.Const ? declaration.initializer : undefined;
  if (!initializer || followed.has(declaration)) return false;
  followed.add(declaration);
  return mentionsController(initializer, controllers, checker, followed);
}

function hasEnclosingAbortTimeout(call: CallExpression, checker: CheckerAdapter): boolean {
  const owner = ts.findAncestor(call, ts.isFunctionLike);
  if (!owner || !('body' in owner) || !owner.body) return false;
  const controllers = new Set<VariableDeclaration>();
  const timers: CallExpression[] = [];
  let signalTimeout = false;
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node) && node !== owner) return;
    if (
      ts.isNewExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === 'AbortController' &&
      ts.isVariableDeclaration(node.parent) &&
      node.parent.initializer === node
    )
      controllers.add(node.parent);
    if (ts.isCallExpression(node)) {
      if (ts.isIdentifier(node.expression) && node.expression.text === 'setTimeout') timers.push(node);
      if (isAbortSignalTimeout(node)) signalTimeout = true;
    }
    ts.forEachChild(node, visit);
  })(owner.body);
  if (controllers.size === 0) return false;
  const timed =
    signalTimeout ||
    timers.some((timer) => timer.arguments.some((argument) => mentionsController(argument, controllers, checker)));
  return timed && call.arguments.some((argument) => mentionsController(argument, controllers, checker));
}

export { hasEnclosingAbortTimeout };
