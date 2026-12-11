import { ts } from '../performance/engine/compiler.js';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import {
  isUnshadowedGlobal,
  outermostExpression,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type { Expression, ObjectLiteralElementLike, ObjectLiteralExpression, Statement } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// `{ ...error, stack: error.stack }` keeps the trace only when the final `stack` reads, in place,
// the stack of a spread value. Spread sources must be plain references, so equal text in the same
// literal names the same binding, and with a checker their type must declare `stack`.
function preservesStackOnClonedObject(node: ObjectLiteralExpression, checker: CheckerAdapter | undefined): boolean {
  const spreadSources = new Set<string>();
  for (const property of node.properties) {
    if (!ts.isSpreadAssignment(property)) continue;
    const source = unwrapExpression(property.expression);
    if (isPlainReference(source) && declaresStack(source, checker)) spreadSources.add(source.getText());
  }
  let preserved = false;
  for (const property of node.properties) {
    if (ts.isPropertyAssignment(property) && staticPropertyName(property.name) === 'stack')
      preserved = isSpreadStackRead(unwrapExpression(property.initializer), spreadSources);
    else if (mayDefineStack(property)) preserved = false;
  }
  return preserved;
}

// Spreads, accessors, methods and unresolved computed keys can all replace a copied `stack`; a
// spread object literal cannot when none of its own properties can.
function mayDefineStack(property: ObjectLiteralElementLike): boolean {
  if (ts.isSpreadAssignment(property)) {
    const source = unwrapExpression(property.expression);
    return !ts.isObjectLiteralExpression(source) || source.properties.some(mayDefineStack);
  }
  const name = staticPropertyName(property.name);
  return name === undefined || name === 'stack';
}

function isPlainReference(expression: Expression): boolean {
  if (ts.isIdentifier(expression) || expression.kind === ts.SyntaxKind.ThisKeyword) return true;
  return (
    ts.isPropertyAccessExpression(expression) &&
    !expression.questionDotToken &&
    isPlainReference(unwrapExpression(expression.expression))
  );
}

function declaresStack(source: Expression, checker: CheckerAdapter | undefined): boolean {
  return !checker || checker.getPropertyOfType(checker.getTypeAtLocation(source), 'stack') !== undefined;
}

// Only cross diagnostic statements with literal or serialized arguments. Passing
// the guarded object to an arbitrary helper could replace the error before the copy.
function diagnostic(statement: Statement, checker: CheckerAdapter): boolean {
  if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return false;
  const call = statement.expression;
  const method = call.expression;
  if (
    !ts.isPropertyAccessExpression(method) ||
    !isPlainReference(method.expression) ||
    !/^(?:log|info|warn|error|debug|trace)$/.test(method.name.text)
  )
    return false;
  const owner = method.expression;
  const name = ts.isIdentifier(owner) ? owner.text : ts.isPropertyAccessExpression(owner) ? owner.name.text : '';
  if (!/^(?:console|_?logger|_?log)$/i.test(name)) return false;
  return call.arguments.every((arg) => {
    if (ts.isStringLiteralLike(arg)) return true;
    if (
      !ts.isCallExpression(arg) ||
      !ts.isPropertyAccessExpression(arg.expression) ||
      arg.expression.name.text !== 'stringify' ||
      !isUnshadowedGlobal(arg.expression.expression, 'JSON', checker)
    )
      return false;
    const [value, replacer, indent] = arg.arguments;
    return (
      !!value &&
      isPlainReference(value) &&
      (!replacer || replacer.kind === ts.SyntaxKind.NullKeyword) &&
      (!indent || ts.isNumericLiteral(indent)) &&
      arg.arguments.length <= 3
    );
  });
}

// A missing dependency can leave a guarded result.error typed as any. The copy is
// visible, but neither the existence of the original stack nor its loss is proven.
function copiesUnresolvedError(node: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  const [spread, stack] = node.properties;
  if (node.properties.length !== 2 || !ts.isSpreadAssignment(spread) || !ts.isPropertyAssignment(stack)) return false;
  const source = spread.expression;
  if (
    !ts.isIdentifier(source) ||
    staticPropertyName(stack.name) !== 'stack' ||
    !ts.isPropertyAccessExpression(stack.initializer) ||
    stack.initializer.questionDotToken ||
    stack.initializer.name.text !== 'stack' ||
    !ts.isIdentifier(stack.initializer.expression) ||
    checker.getSymbolAtLocation(stack.initializer.expression) !== checker.getSymbolAtLocation(source) ||
    !(checker.getTypeAtLocation(source).flags & ts.TypeFlags.Any)
  )
    return false;
  const binding = checker.getSymbolAtLocation(source)?.valueDeclaration;
  if (
    !binding ||
    !ts.isBindingElement(binding) ||
    !ts.isObjectBindingPattern(binding.parent) ||
    binding.initializer ||
    binding.dotDotDotToken ||
    !ts.isIdentifier(binding.name) ||
    staticPropertyName(binding.propertyName ?? binding.name) !== 'error'
  )
    return false;
  const declaration = binding.parent.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    !ts.isVariableDeclarationList(declaration.parent) ||
    !isConstDeclaration(declaration) ||
    declaration.type ||
    !declaration.initializer ||
    !isPlainReference(declaration.initializer)
  )
    return false;
  const block = declaration.parent.parent.parent;
  const thrown = outermostExpression(node).parent;
  if (
    !ts.isBlock(block) ||
    !ts.isIfStatement(block.parent) ||
    block.parent.thenStatement !== block ||
    !ts.isThrowStatement(thrown) ||
    thrown.parent !== block ||
    declaration.parent.declarations.length !== 1 ||
    binding.parent.elements.length !== 1
  )
    return false;
  const index = block.statements.indexOf(thrown);
  if (
    block.statements[index - 1] !== declaration.parent.parent ||
    !block.statements.slice(0, index - 1).every((statement) => diagnostic(statement, checker))
  )
    return false;
  const guard = block.parent.expression;
  if (
    !ts.isPropertyAccessExpression(guard) ||
    guard.name.text !== 'error' ||
    guard.expression.getText() !== declaration.initializer.getText()
  )
    return false;
  // The final property can lack a symbol on both sides when the receiver is any.
  // Compare the roots so a shadowed receiver cannot match by spelling alone.
  function root(expression: Expression): Expression {
    while (ts.isPropertyAccessExpression(expression)) expression = expression.expression;
    return expression;
  }
  const symbol = checker.getSymbolAtLocation(root(guard.expression));
  return !!symbol && symbol === checker.getSymbolAtLocation(root(declaration.initializer));
}

function isSpreadStackRead(value: Expression, spreadSources: Set<string>): boolean {
  return (
    (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) &&
    !value.questionDotToken &&
    staticMemberName(value) === 'stack' &&
    spreadSources.has(unwrapExpression(value.expression).getText())
  );
}

export { copiesUnresolvedError, preservesStackOnClonedObject };
