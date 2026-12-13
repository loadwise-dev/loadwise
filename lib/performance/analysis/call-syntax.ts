import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { CallExpression, Node } from 'typescript';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

// TypeScript's own helper for stepping over parentheses, assertions and non-null operators; it is
// not in the public typings.
declare module 'typescript' {
  function skipOuterExpressions(node: Expression, kinds?: number): Expression;
}

function skipParentheses(node: Node): Node {
  let current = node;
  while (ts.isParenthesizedExpression(current)) current = current.expression;
  return current;
}

function calleeName(call: CallExpression, unwrap?: (node: Node) => Node): string | undefined {
  const callee = unwrap ? unwrap(call.expression) : ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

// The path of a declaration below node_modules (`@types/node/fs.d.ts`), or undefined for project
// code.
function modulePathOf(declaration: Node): string | undefined {
  const filename = normalizeSlashes(declaration.getSourceFile().fileName);
  const marker = '/node_modules/';
  const start = filename.lastIndexOf(marker);
  return start < 0 ? undefined : filename.slice(start + marker.length);
}

// A function-like declaration that has a body, so overloads and ambient signatures are left out.
function isFunctionWithBody(node: Node | undefined): node is FunctionWithBody {
  return node !== undefined && ts.isFunctionLike(node) && 'body' in node && Boolean(node.body);
}

function outerParentheses(node: Node): Node {
  let value = node;
  while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  return value;
}

// A direct input to a built-in Promise.all or allSettled whose result is awaited or returned.
function awaitedPromiseGroupInput(call: Node, checker: CheckerAdapter): boolean {
  const element = outerParentheses(call);
  const list = element.parent;
  if (!ts.isArrayLiteralExpression(list)) return false;
  const argument = outerParentheses(list);
  const group = argument.parent;
  if (!ts.isCallExpression(group) || group.arguments[0] !== argument) return false;
  const callee = ts.skipOuterExpressions(group.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    (callee.name.text !== 'all' && callee.name.text !== 'allSettled') ||
    !isUnshadowedGlobal(callee.expression, 'Promise', checker)
  )
    return false;
  const consumer = outerParentheses(group).parent;
  return ts.isAwaitExpression(consumer) || ts.isReturnStatement(consumer);
}

export { awaitedPromiseGroupInput, calleeName, isFunctionWithBody, modulePathOf, outerParentheses, skipParentheses };
