import { ts } from '../../shared/analysis/compiler.js';
import { bindingNames } from '../../shared/analysis/binding-names.js';
import { resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { enclosingLoop, valueSymbol } from './phase5-ast.js';
import type { CallExpression, Expression, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// The `const` array is only trusted when the loop is its sole reader, so no `push` or index write can change what it visits.
function isOnlyReadByLoop(declaration: VariableDeclaration, loopList: Identifier, checker: CheckerAdapter): boolean {
  const symbol = valueSymbol(loopList, checker);
  let otherReferences = 0;
  const visit = (node: Node): void => {
    if (
      ts.isIdentifier(node) &&
      node !== declaration.name &&
      node !== loopList &&
      node.text === loopList.text &&
      valueSymbol(node, checker) === symbol
    )
      otherReferences += 1;
    if (!otherReferences) ts.forEachChild(node, visit);
  };
  visit(declaration.getSourceFile());
  return otherReferences === 0;
}

// The array literal a `for...of` walks: written in place, or a `const` bound to one in the same file.
function walkedLiteral(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  const value = unwrapExpression(expression);
  if (ts.isArrayLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value)) return;
  const declaration = valueSymbol(value, checker)?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return;
  if (!isOnlyReadByLoop(declaration, value, checker)) return;
  const initializer = unwrapExpression(declaration.initializer);
  return ts.isArrayLiteralExpression(initializer) ? initializer : undefined;
}

// `child` or `['name', child]`: the emitter bindings one element names.
function emitterNames(element: Expression): string[] {
  const value = unwrapExpression(element);
  if (ts.isIdentifier(value)) return [value.text];
  if (!ts.isArrayLiteralExpression(value)) return [];
  return value.elements.flatMap((entry) => {
    const inner = unwrapExpression(entry);
    return ts.isIdentifier(inner) ? [inner.text] : [];
  });
}

// Every element names an emitter binding of its own, so each emitter is visited once.
function hasDistinctEmitters(list: Expression): boolean {
  if (!ts.isArrayLiteralExpression(list) || list.elements.length < 2) return false;
  const seen = new Set<string>();
  for (const element of list.elements) {
    if (ts.isSpreadElement(element)) return false;
    const names = emitterNames(element);
    if (!names.length || names.some((name) => seen.has(name))) return false;
    for (const name of names) seen.add(name);
  }
  return true;
}

function loopBindings(loop: Node): Set<string> | undefined {
  if (!ts.isForOfStatement(loop) || !ts.isVariableDeclarationList(loop.initializer)) return;
  // A `let` binding can be reassigned inside the body, so the emitter is no longer the one the loop yields.
  if ((loop.initializer.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return;
  const [declaration]: readonly VariableDeclaration[] = loop.initializer.declarations;
  return declaration && bindingNames(declaration.name);
}

// Only the loop binding itself: `child.bus` may be one emitter shared by several elements.
function receiverBinding(call: CallExpression): Identifier | undefined {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const receiver = unwrapExpression(call.expression.expression);
  return ts.isIdentifier(receiver) ? receiver : undefined;
}

/**
 * `for (const [name, child] of [['a', first], ['b', second]]) child.on(...)` at the top level of a
 * file: the loop runs once and each distinct emitter gets one listener, the same as writing the
 * calls out. A loop inside a function or another loop can run again, so it is not covered.
 */
function isFixedEmitterLoop(loop: Node, call: CallExpression, checker: CheckerAdapter): boolean {
  const bindings = loopBindings(loop);
  const receiver = receiverBinding(call);
  if (!bindings || !receiver || !bindings.has(receiver.text) || !ts.isForOfStatement(loop)) return false;
  if (enclosingLoop(loop) || ts.findAncestor(loop, ts.isFunctionLike)) return false;
  const list = walkedLiteral(loop.expression, checker);
  return list !== undefined && hasDistinctEmitters(list);
}

export { isFixedEmitterLoop };

// Each spawn creates a new pair of output pipes. Keep loops over a shared
// child, duplicate pipes, and registrations on a different receiver visible.
export function visitsChildPipes(loop: Node, call: CallExpression, checker: CheckerAdapter): boolean {
  if (!ts.isForOfStatement(loop) || !ts.isVariableDeclarationList(loop.initializer)) return false;
  if (!loopBindings(loop) || !ts.isArrayLiteralExpression(loop.expression)) return false;
  const [binding] = loop.initializer.declarations;
  const receiver = receiverBinding(call);
  if (!receiver || valueSymbol(receiver, checker)?.valueDeclaration !== binding) return false;
  const pipes = loop.expression.elements;
  if (pipes.length !== 2) return false;
  const [first, second] = pipes;
  if (!ts.isPropertyAccessExpression(first) || !ts.isPropertyAccessExpression(second)) return false;
  if (!ts.isIdentifier(first.expression) || !ts.isIdentifier(second.expression)) return false;
  const names = [first.name.text, second.name.text];
  if (!names.includes('stderr') || !names.includes('stdout')) return false;
  const child = valueSymbol(first.expression, checker)?.valueDeclaration;
  if (!child || valueSymbol(second.expression, checker)?.valueDeclaration !== child) return false;
  if (!ts.isVariableDeclaration(child) || child.parent.parent.parent !== loop.parent || child.end > loop.pos)
    return false;
  if (!(child.parent.flags & ts.NodeFlags.Const) || !child.initializer || !ts.isCallExpression(child.initializer))
    return false;
  const spawn = resolveImportedBinding(child.initializer.expression, checker);
  return spawn?.module === 'child_process' && spawn.exported === 'spawn';
}
