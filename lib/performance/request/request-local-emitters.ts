// node-event-listener-leak: an emitter that a request handler creates for itself and never lets escape,
// such as `const child = spawn(...)` or `const job = new EventEmitter()`, is collected with its listeners
// once the request is done, so nothing accumulates across requests.
import { ts } from '../../shared/analysis/compiler.js';
import { importedMember, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';
import { identifiersByName, valueSymbol } from './phase5-ast.js';
import type { Expression, Identifier, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';

const childProcessModule = 'child_process';
const childProcessFactories = new Set(['spawn', 'fork', 'exec', 'execFile']);

// `new EventEmitter()` or a child process: an object no other request can hold yet.
function isFreshEmitter(initializer: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(initializer);
  if (ts.isNewExpression(value)) return true;
  if (!ts.isCallExpression(value)) return false;
  const binding = importedMember(value.expression, checker);
  return binding?.module === childProcessModule && childProcessFactories.has(binding.exported ?? '');
}

// `child.on(...)` or `child.stdout.pipe(res)` whose result is dropped: the use reaches the emitter's own
// members and hands neither the emitter nor a chained `this` to anything else.
function isOwnMemberUse(reference: Identifier): boolean {
  let use: Node = reference;
  for (;;) {
    const parent: Node = use.parent;
    if (ts.isPropertyAccessExpression(parent) && parent.expression === use) use = parent;
    else if (ts.isCallExpression(parent) && parent.expression === use && use !== reference) use = parent;
    else break;
  }
  if (!ts.isCallExpression(use)) return false;
  const holder = use.parent;
  return ts.isExpressionStatement(holder) || (ts.isArrowFunction(holder) && holder.body === use);
}

function isRequestLocalEmitter(
  callee: PropertyAccessExpression,
  handler: RequestHandlerFunction,
  checker: CheckerAdapter,
): boolean {
  // `child.stdout` belongs to the child process that owns it.
  let receiver = unwrapExpression(callee.expression);
  while (ts.isPropertyAccessExpression(receiver)) receiver = unwrapExpression(receiver.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const symbol = valueSymbol(receiver, checker);
  const declaration = symbol?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    !declaration.initializer ||
    !hasBitMask(declaration.parent.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const) ||
    ts.findAncestor(declaration, ts.isFunctionLike) !== handler ||
    !isFreshEmitter(declaration.initializer, checker)
  )
    return false;
  const references = (identifiersByName(handler).get(receiver.text) ?? []).filter(
    (reference) => reference !== declaration.name && valueSymbol(reference, checker) === symbol,
  );
  return references.every(isOwnMemberUse);
}

export { isRequestLocalEmitter };
