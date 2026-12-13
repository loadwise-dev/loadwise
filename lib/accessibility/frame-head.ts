import type { ClassDeclaration, Expression, Node } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { importedFrom } from '../security/bindings.js';
import { walkNodes } from '../reliability/walk.js';
import type { CheckerAdapter } from '../shared/types.js';

function isContentDocument(value: Expression): boolean {
  return ts.isPropertyAccessExpression(value) && value.name.text === 'contentDocument';
}

function initializedFromFrame(value: Expression, checker: CheckerAdapter): boolean {
  if (isContentDocument(value)) return true;
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    !!(declaration.parent.flags & ts.NodeFlags.Const) &&
    !!declaration.initializer &&
    isContentDocument(declaration.initializer)
  );
}

function stateInitializer(binding: Node, checker: CheckerAdapter): Expression | null | undefined {
  if (!ts.isVariableDeclaration(binding) || !binding.initializer || !ts.isCallExpression(binding.initializer)) return;
  const hook = importedFrom(binding.initializer.expression, checker);
  if (hook?.exported !== 'useState' || !['react', 'preact/hooks'].includes(hook.module)) return;
  const initial = binding.initializer.arguments[0];
  return !initial || initial.kind === ts.SyntaxKind.NullKeyword ? null : initial;
}

function frameDocumentState(value: Expression, component: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(value)) return false;
  const binding = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || !ts.isArrayBindingPattern(binding.parent)) return false;
  const [document, setter] = binding.parent.elements;
  if (binding !== document || !setter || !ts.isBindingElement(setter) || !ts.isIdentifier(setter.name)) return false;
  const setterSymbol = checker.getSymbolAtLocation(setter.name);
  const initial = stateInitializer(binding.parent.parent, checker);
  if (initial === undefined || (initial && !initializedFromFrame(initial, checker))) return false;
  let assignedFrame = !!initial;
  let assignedOther = false;
  walkNodes(component, (node) => {
    if (!ts.isIdentifier(node) || node === setter.name || checker.getSymbolAtLocation(node) !== setterSymbol) return;
    const call = node.parent;
    if (!ts.isCallExpression(call) || call.expression !== node) {
      assignedOther = true;
      return;
    }
    const [next] = call.arguments;
    if (next && initializedFromFrame(next, checker)) assignedFrame = true;
    else assignedOther = true;
  });
  return assignedFrame && !assignedOther;
}

function frameHeadProperty(value: Expression): boolean {
  return ts.isPropertyAccessExpression(value) && value.name.text === 'head' && isContentDocument(value.expression);
}

function frameHeadField(component: ClassDeclaration, field: string): boolean {
  const property = component.members.find(
    (member) => ts.isPropertyDeclaration(member) && ts.isIdentifier(member.name) && member.name.text === field,
  );
  const initial = property && ts.isPropertyDeclaration(property) ? property.initializer : undefined;
  if (initial && initial.kind !== ts.SyntaxKind.NullKeyword && !frameHeadProperty(initial)) return false;
  let assignedFrame = !!initial && frameHeadProperty(initial);
  let assignedOther = false;
  walkNodes(component, (node) => {
    if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
    const { left, right } = node;
    if (
      !ts.isPropertyAccessExpression(left) ||
      left.expression.kind !== ts.SyntaxKind.ThisKeyword ||
      left.name.text !== field
    )
      return;
    if (frameHeadProperty(right)) assignedFrame = true;
    else assignedOther = true;
  });
  return assignedFrame && !assignedOther;
}

export function isFrameHead(value: Expression, component: Node, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(value)) return false;
  if (value.name.text === 'head')
    return initializedFromFrame(value.expression, checker) || frameDocumentState(value.expression, component, checker);
  return (
    ts.isClassDeclaration(component) &&
    value.expression.kind === ts.SyntaxKind.ThisKeyword &&
    frameHeadField(component, value.name.text)
  );
}
