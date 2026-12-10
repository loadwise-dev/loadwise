// Small syntax helpers that rules share. They read `ts` from the engine at call time, so they work on
// trees from both the bundled and the native compiler; trees parsed directly with bundled TypeScript
// (the maintainability site fixes) need their own copies.
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal, staticPropertyName } from './ast-semantics.js';
import type {
  BindingElement,
  DoStatement,
  Expression,
  ForInStatement,
  ForOfStatement,
  ForStatement,
  Identifier,
  Node,
  SignatureDeclaration,
  VariableDeclaration,
  WhileStatement,
} from 'typescript';
import type { MethodCall } from '../../performance/types/method-call.js';
import type { CheckerAdapter } from '../types.js';

type LoopStatement = ForStatement | ForInStatement | ForOfStatement | WhileStatement | DoStatement;

function withoutParentheses(expression: Expression): Expression {
  let current = expression;
  while (ts.isParenthesizedExpression(current)) current = current.expression;
  return current;
}

// The native compiler does not export ts.isIterationStatement.
function isLoopStatement(node: Node): node is LoopStatement {
  return (
    ts.isForStatement(node) ||
    ts.isForInStatement(node) ||
    ts.isForOfStatement(node) ||
    ts.isWhileStatement(node) ||
    ts.isDoStatement(node)
  );
}

function isMemberCall(node: Node): node is MethodCall {
  return ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression);
}

function isAsyncFunction(node: Node): boolean {
  return (
    ts.canHaveModifiers(node) &&
    Boolean(ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
  );
}

// Without the checker, which site fixes do not have, the name alone decides.
function isGlobalNamed(identifier: Identifier, name: string, checker: CheckerAdapter | undefined): boolean {
  return checker ? isUnshadowedGlobal(identifier, name, checker) : identifier.text === name;
}

// An identifier that is not declared by the project: a global such as `fetch` or `Response`.
function isGlobalIdentifier(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  return !declaration || declaration.getSourceFile().isDeclarationFile;
}

// The nearest function-like ancestor, crossing class boundaries; never the node itself.
function enclosingFunction(node: Node): SignatureDeclaration | undefined {
  return ts.findAncestor(node.parent, ts.isFunctionLike);
}

// The node itself or its nearest ancestor that matches. It reads no syntax kinds, so it also serves
// trees parsed with bundled TypeScript.
function ancestor<Found extends Node>(
  node: Node,
  predicate: (candidate: Node) => candidate is Found,
): Found | undefined;
function ancestor(node: Node, predicate: (candidate: Node) => boolean): Node | undefined;
function ancestor(node: Node, predicate: (candidate: Node) => boolean): Node | undefined {
  for (let current: Node | undefined = node; current; current = current.parent) if (predicate(current)) return current;
}

function hasBitFlag(flags: number, flag: number): boolean {
  const masked = flags & flag;
  return masked !== 0;
}

function hasBitMask(flags: number, mask: number, expected: number): boolean {
  const masked = flags & mask;
  return masked === expected;
}

// `await using` carries the const flag too.
function isConstDeclaration(declaration: VariableDeclaration): boolean {
  return (
    ts.isVariableDeclarationList(declaration.parent) &&
    hasBitMask(declaration.parent.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const)
  );
}

// The static key a destructuring element reads: its property name, or its position in an array pattern
// while no spread comes first.
function bindingElementKey(step: BindingElement): string | undefined {
  if (ts.isObjectBindingPattern(step.parent)) {
    return step.propertyName
      ? staticPropertyName(step.propertyName)
      : ts.isIdentifier(step.name)
        ? step.name.text
        : undefined;
  }
  if (!ts.isArrayBindingPattern(step.parent)) return;
  const elements = step.parent.elements;
  const position = elements.indexOf(step);
  if (
    position < 0 ||
    elements.slice(0, position).some((element) => ts.isBindingElement(element) && element.dotDotDotToken)
  ) {
    return;
  }
  return String(position);
}

export type { LoopStatement };
export {
  ancestor,
  bindingElementKey,
  enclosingFunction,
  hasBitFlag,
  hasBitMask,
  isAsyncFunction,
  isConstDeclaration,
  isGlobalIdentifier,
  isGlobalNamed,
  isLoopStatement,
  isMemberCall,
  withoutParentheses,
};
