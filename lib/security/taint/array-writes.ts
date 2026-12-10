// `const parts = []; for (...) parts.push(value)`: the elements a local array literal receives
// through `push` and `unshift` calls in its own function, so `parts.join(',')` carries their taint.
import { stripExpression as strip } from '../bindings.js';
import { ts } from '../../performance/engine/compiler.js';
import { declarationOf } from './trace-nodes.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const appendingMethods = new Set(['push', 'unshift']);
// Methods that remove elements, which may be the appended ones.
const removingMethods = new Set(['splice', 'pop', 'shift']);
// Array methods that call their callback before returning, so an append inside it runs in place.
const iteratingMethods = new Set(['forEach', 'map', 'flatMap', 'filter', 'find', 'findIndex', 'some', 'every']);

interface ArrayWrites {
  appends: readonly CallExpression[];
  /** `parts.length = 0`, `parts.splice(...)`, `parts.pop()` or `parts = ...`: writes that can drop earlier appends. */
  resets: readonly Node[];
}

const writesByDeclaration = new WeakMap<VariableDeclaration, ArrayWrites>();

// A nested function runs where it is written only as the callback (first argument) of an iterating
// method on an array. An async or generator callback may run its body after the call returns.
function runsInPlace(fn: Node, checker: CheckerAdapter): boolean {
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return false;
  if (fn.asteriskToken || fn.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)) return false;
  const call = fn.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== fn) return false;
  const callee = strip(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !iteratingMethods.has(callee.name.text)) return false;
  const receiver = checker.getTypeAtLocation(callee.expression);
  if (!checker.isArrayType(receiver) && !checker.isTupleType?.(receiver)) return false;
  return !provablyEmpty(callee.expression, checker);
}

// `[]` itself, or a `const` initialised to `[]` whose every other use is an iterating-method call
// (`source.forEach(...)`): nothing can push, write, alias or leak it, so its callbacks never run.
function provablyEmpty(receiver: Expression, checker: CheckerAdapter): boolean {
  const node = strip(receiver);
  if (ts.isArrayLiteralExpression(node)) return node.elements.length === 0;
  if (!ts.isIdentifier(node)) return false;
  const declaration = declarationOf(node, checker);
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const initializer = strip(declaration.initializer);
  if (!initializer || !ts.isArrayLiteralExpression(initializer) || initializer.elements.length > 0) return false;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return false;
  let onlyIterated = true;
  (function visit(child: Node): void {
    if (!onlyIterated) return;
    if (ts.isIdentifier(child) && child.text === node.text && child !== declaration.name) {
      if (declarationOf(child, checker) === declaration) {
        const access = child.parent;
        onlyIterated =
          ts.isPropertyAccessExpression(access) &&
          access.expression === child &&
          iteratingMethods.has(access.name.text) &&
          ts.isCallExpression(access.parent) &&
          access.parent.expression === access;
      }
    }
    ts.forEachChild(child, visit);
  })(declaration.getSourceFile());
  return onlyIterated;
}

function collectWrites(declaration: VariableDeclaration, checker: CheckerAdapter): ArrayWrites {
  const cached = writesByDeclaration.get(declaration);
  if (cached) return cached;
  const appends: CallExpression[] = [];
  const resets: Node[] = [];
  const name = declaration.name;
  const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  const isArray = (node: Expression): boolean =>
    ts.isIdentifier(name) &&
    ts.isIdentifier(node) &&
    node.text === name.text &&
    declarationOf(node, checker) === declaration;
  if (scope) {
    (function visit(node: Node): void {
      if (node !== scope && ts.isFunctionLike(node) && !runsInPlace(node, checker)) return;
      if (ts.isCallExpression(node)) {
        const callee = strip(node.expression);
        if (ts.isPropertyAccessExpression(callee) && isArray(callee.expression)) {
          if (appendingMethods.has(callee.name.text)) appends.push(node);
          else if (removingMethods.has(callee.name.text)) resets.push(node);
        }
      }
      if (ts.isBinaryExpression(node) && ts.isAssignmentOperator(node.operatorToken.kind)) {
        const target = strip(node.left);
        if (
          isArray(target) ||
          (ts.isPropertyAccessExpression(target) && target.name.text === 'length' && isArray(target.expression))
        )
          resets.push(node);
      }
      ts.forEachChild(node, visit);
    })(scope);
  }
  const writes = { appends, resets };
  writesByDeclaration.set(declaration, writes);
  return writes;
}

// The append calls on an array-literal variable that come before `use` in source order and after
// any reset before it. A later append cannot reach the read except through a loop, which the
// join-after-loop shape does not need; a reset, even a conditional one, may have dropped the
// appends before it, so they are left untraced.
export function appendsBefore(
  declaration: VariableDeclaration,
  use: Identifier,
  checker: CheckerAdapter,
): readonly CallExpression[] {
  const initializer = strip(declaration.initializer);
  if (!initializer || !ts.isArrayLiteralExpression(initializer)) return [];
  const { appends, resets } = collectWrites(declaration, checker);
  const resetEnd = Math.max(0, ...resets.filter((reset) => reset.end <= use.pos).map((reset) => reset.end));
  const reaching = appends.filter((call) => call.pos >= resetEnd && call.end <= use.pos);
  return readsLiteralElement(use, initializer, reaching) ? [] : reaching;
}

// `parts[0]` after `const parts = ['ls']; parts.push(value)`: a `push` adds past the literal's own
// elements, so a read of one of them cannot see it. An `unshift` moves them, so it can.
function readsLiteralElement(
  use: Identifier,
  initializer: ArrayLiteralExpression,
  appends: readonly CallExpression[],
): boolean {
  const access = use.parent;
  if (!ts.isElementAccessExpression(access) || access.expression !== use) return false;
  const index = literalIndex(strip(access.argumentExpression));
  if (index === undefined || initializer.elements.some(ts.isSpreadElement)) return false;
  const onlyPushes = appends.every((call) => {
    const callee = strip(call.expression);
    return ts.isPropertyAccessExpression(callee) && callee.name.text === 'push';
  });
  return onlyPushes && index < initializer.elements.length;
}

// `parts[0]` or `parts['0']`: a quoted index names the same element only in canonical form.
function literalIndex(index: Expression | undefined): number | undefined {
  if (!index || !(ts.isNumericLiteral(index) || ts.isStringLiteral(index))) return;
  const value = Number(index.text);
  if (!Number.isInteger(value) || value < 0) return;
  return ts.isNumericLiteral(index) || String(value) === index.text ? value : undefined;
}
