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

function assignmentTargetNames(target: Node, names = new Set<string>()): Set<string> {
  const node = ts.isExpression(target) ? ts.skipOuterExpressions(target) : target;
  if (ts.isIdentifier(node)) {
    names.add(node.text);
    return names;
  }
  if (ts.isObjectLiteralExpression(node)) {
    for (const prop of node.properties) {
      if (ts.isShorthandPropertyAssignment(prop)) names.add(prop.name.text);
      else if (ts.isPropertyAssignment(prop)) assignmentTargetNames(prop.initializer, names);
      else if (ts.isSpreadAssignment(prop)) assignmentTargetNames(prop.expression, names);
    }
    return names;
  }
  if (ts.isArrayLiteralExpression(node)) {
    for (const element of node.elements) {
      if (ts.isOmittedExpression(element)) continue;
      if (ts.isSpreadElement(element)) assignmentTargetNames(element.expression, names);
      else assignmentTargetNames(element, names);
    }
    return names;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    assignmentTargetNames(node.left, names);
  }
  return names;
}

export { assignmentTargetNames, bindingNames };
