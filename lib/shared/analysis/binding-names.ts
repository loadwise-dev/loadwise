import { ts } from '../../performance/engine/compiler.js';
import type { BindingName, Node } from 'typescript';

function bindingNames(name: BindingName, names = new Set<string>()): Set<string> {
  if (ts.isIdentifier(name)) names.add(name.text);
  else {
    // Native array patterns can represent a hole as an element with no binding name.
    for (const element of name.elements)
      if (!ts.isOmittedExpression(element) && element.name) bindingNames(element.name, names);
  }
  return names;
}

// A destructuring leaf that is a member access writes a path, not a bare name, so a caller that
// tracks member writes passes `members` to collect leaves such as `({ next: state.next } = ...)`.
function assignmentTargetNames(target: Node, names = new Set<string>(), members?: Set<string>): Set<string> {
  const node = ts.isExpression(target) ? ts.skipOuterExpressions(target) : target;
  if (ts.isIdentifier(node)) {
    names.add(node.text);
    return names;
  }
  if (ts.isObjectLiteralExpression(node)) {
    for (const prop of node.properties) {
      if (ts.isShorthandPropertyAssignment(prop)) names.add(prop.name.text);
      else if (ts.isPropertyAssignment(prop)) assignmentTargetNames(prop.initializer, names, members);
      else if (ts.isSpreadAssignment(prop)) assignmentTargetNames(prop.expression, names, members);
    }
    return names;
  }
  if (ts.isArrayLiteralExpression(node)) {
    for (const element of node.elements) {
      if (ts.isOmittedExpression(element)) continue;
      if (ts.isSpreadElement(element)) assignmentTargetNames(element.expression, names, members);
      else assignmentTargetNames(element, names, members);
    }
    return names;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    assignmentTargetNames(node.left, names, members);
    return names;
  }
  const path = memberPath(node);
  if (path !== undefined) members?.add(path);
  return names;
}

// `state.next` and `state['next']` both name the member path `state.next`, so a write to a member and
// a read of the same path are the same value. Bare identifiers are their own path.
function memberPath(target: Node): string | undefined {
  const node = ts.isExpression(target) ? ts.skipOuterExpressions(target) : target;
  if (ts.isIdentifier(node)) return node.text;
  if (ts.isPropertyAccessExpression(node)) {
    const owner = memberPath(node.expression);
    return owner === undefined ? undefined : `${owner}.${node.name.text}`;
  }
  if (ts.isElementAccessExpression(node)) {
    const owner = memberPath(node.expression);
    const key = node.argumentExpression && ts.skipOuterExpressions(node.argumentExpression);
    if (owner === undefined || !key || !ts.isStringLiteralLike(key)) return undefined;
    return `${owner}.${key.text}`;
  }
  return undefined;
}

// A write to a member path carries into a read of that exact path or of a deeper member of it, not
// into a read of the object that owns it.
function writeFeedsRead(written: string, read: string): boolean {
  return written === read || read.startsWith(`${written}.`);
}

export { assignmentTargetNames, bindingNames, memberPath, writeFeedsRead };
