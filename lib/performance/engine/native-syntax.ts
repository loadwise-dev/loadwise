import { requireNative } from './native-runtime.js';
import type * as TypeScript from 'typescript';
import type {
  ArrowFunction,
  BindingElement,
  CallSignatureDeclaration,
  CaseOrDefaultClause,
  ConstructSignatureDeclaration,
  ConstructorDeclaration,
  Expression,
  ExpressionWithTypeArguments,
  FunctionDeclaration,
  FunctionExpression,
  GetAccessorDeclaration,
  HasDecorators,
  HasModifiers,
  IndexSignatureDeclaration,
  IterationStatement,
  MethodDeclaration,
  MethodSignature,
  Modifier,
  ModifierLike,
  Node,
  OmittedExpression,
  OptionalChain,
  ParameterDeclaration,
  ParameterPropertyDeclaration,
  PropertyDeclaration,
  PropertySignature,
  SetAccessorDeclaration,
  SourceFile,
  TypeAssertion,
  VariableDeclaration,
} from 'typescript';
import type { NativeNode } from '../types/native-typescript.js';
const ast = requireNative('typescript/ast');
const guards = requireNative('typescript/ast/is');
const { getCombinedModifierFlags } = requireNative('typescript/ast/utils');
const { ModifierFlags, ObjectFlags, SymbolFlags, TypeFlags } = requireNative('typescript/sync');

function findAncestor<Match extends Node>(
  node: Node | undefined,
  predicate: (candidate: Node) => candidate is Match,
): Match | undefined;
function findAncestor(node: Node | undefined, predicate: (candidate: Node) => boolean | 'quit'): Node | undefined;
function findAncestor(node: Node | undefined, predicate: (candidate: Node) => boolean | 'quit'): Node | undefined {
  for (let ancestor = node; ancestor; ancestor = ancestor.parent) {
    const verdict = predicate(ancestor);
    // As in TypeScript, 'quit' ends the walk without a match even though the string is truthy.
    if (verdict === 'quit') return;
    if (verdict) return ancestor;
  }
}

// A write to the length property cannot be replaced with a count. An assignment
// target can be nested inside a destructuring pattern or transparent wrapper.
function isAssignmentTarget(node: Node): boolean {
  for (let parent: Node | undefined = node.parent; parent; parent = node.parent) {
    if (guards.isBinaryExpression(parent)) {
      return parent.left === node && guards.isAssignmentOperator(parent.operatorToken.kind);
    }
    if (guards.isPrefixUnaryExpression(parent) || guards.isPostfixUnaryExpression(parent)) {
      return parent.operator === ast.SyntaxKind.PlusPlusToken || parent.operator === ast.SyntaxKind.MinusMinusToken;
    }
    if (guards.isForInStatement(parent) || guards.isForOfStatement(parent)) return parent.initializer === node;
    if (
      guards.isSpreadAssignment(parent) ||
      (guards.isPropertyAssignment(parent) && parent.initializer === node) ||
      (guards.isShorthandPropertyAssignment(parent) && parent.name === node)
    ) {
      node = parent.parent;
      continue;
    }
    if (
      !guards.isParenthesizedExpression(parent) &&
      !guards.isArrayLiteralExpression(parent) &&
      !guards.isNonNullExpression(parent) &&
      !guards.isSpreadElement(parent)
    )
      return false;
    node = parent;
  }
  return false;
}

// Decorators sit in the modifier list, as in TypeScript 5 and later.
function getDecorators(node: HasDecorators) {
  const decorators = node.modifiers?.filter(guards.isDecorator);
  return decorators?.length ? decorators : undefined;
}

function isCaseOrDefaultClause(node: Node): node is CaseOrDefaultClause {
  return guards.isCaseClause(node) || guards.isDefaultClause(node);
}

function hasStatement(node: Node): node is Node & { statement: Node } {
  return 'statement' in node;
}

function isIterationStatement(node: Node, lookInLabeledStatement: boolean): node is IterationStatement {
  if (
    node.kind === ast.SyntaxKind.ForStatement ||
    guards.isForInStatement(node) ||
    guards.isForOfStatement(node) ||
    node.kind === ast.SyntaxKind.WhileStatement ||
    node.kind === ast.SyntaxKind.DoStatement
  ) {
    return true;
  }
  return (
    lookInLabeledStatement &&
    node.kind === ast.SyntaxKind.LabeledStatement &&
    hasStatement(node) &&
    isIterationStatement(node.statement, true)
  );
}

function isParameterPropertyDeclaration(node: Node, parent: Node): node is ParameterPropertyDeclaration {
  return (
    guards.isParameterDeclaration(node) &&
    parent.kind === ast.SyntaxKind.Constructor &&
    Boolean(getCombinedModifierFlags(node) & ModifierFlags.ParameterPropertyModifier)
  );
}

// Any native node that carries a modifier list can have modifiers; the rest read as having none.
function canHaveModifiers(node: Node): node is HasModifiers {
  return 'modifiers' in node;
}

function isModifier(candidate: ModifierLike): candidate is Modifier {
  return !guards.isDecorator(candidate);
}

function getModifiers(node: HasModifiers): readonly Modifier[] | undefined {
  const modifiers: Modifier[] = [];
  for (const candidate of node.modifiers ?? []) {
    if (isModifier(candidate)) modifiers.push(candidate);
  }
  return modifiers.length ? modifiers : undefined;
}

function canHaveDecorators(node: Node): node is HasDecorators {
  return (
    guards.isParameterDeclaration(node) ||
    guards.isPropertyDeclaration(node) ||
    guards.isMethodDeclaration(node) ||
    guards.isGetAccessorDeclaration(node) ||
    guards.isSetAccessorDeclaration(node) ||
    guards.isClassDeclaration(node) ||
    guards.isClassExpression(node)
  );
}

function isNativeNode(node: Node): node is NativeNode {
  return 'forEachChild' in node;
}

function forEachChildOf<Result>(node: Node, visit: (child: Node) => Result | undefined): Result | undefined {
  if (!isNativeNode(node)) throw new Error('Expected a node produced by the native compiler.');
  return node.forEachChild(visit);
}

// The native parser folds JSDoc into the tree for JavaScript files: `@type` and `@param {T}` become the
// declaration's `type`, and a JSDoc cast becomes `(value as T)`. Nothing is left to recover from comments.
function skipParentheses(node: Expression): Expression {
  let current = node;
  for (;;) {
    if (guards.isParenthesizedExpression(current)) current = current.expression;
    // `/** @satisfies {T} */ (value)` is not a type assertion in TypeScript; in JavaScript only JSDoc yields this node.
    else if (guards.isSatisfiesExpression(current) && current.flags & ast.NodeFlags.JavaScriptFile)
      current = current.expression;
    else return current;
  }
}

// `implements` and interface heritage clauses are type positions, while a class `extends` clause
// reads the value at runtime, as does a `typeof import(...)` import type.
function isPartOfTypeExpressionWithTypeArguments(node: ExpressionWithTypeArguments): boolean {
  const parent = node.parent;
  return (
    guards.isJSDocImplementsTag(parent) ||
    guards.isJSDocAugmentsTag(parent) ||
    (guards.isHeritageClause(parent) && !isClassExtendsClause(node))
  );
}

// `class X extends Base` evaluates `Base`; `interface X extends Base` does not. Only a class
// extends clause is a value read.
function isClassExtendsClause(node: ExpressionWithTypeArguments): boolean {
  const clause = node.parent;
  return (
    guards.isHeritageClause(clause) &&
    clause.token === ast.SyntaxKind.ExtendsKeyword &&
    (guards.isClassLikeDeclaration(clause.parent) || guards.isClassExpression(clause.parent))
  );
}

// The type annotation a declaration or signature carries: a reference there is erased at emit.
function annotationType(node: Node): Node | undefined {
  if (isAnnotationHolder(node)) return node.type;
  if (isSignatureDeclaration(node)) return node.type;
  if (isSignatureTypeDeclaration(node)) return node.type;
}

// Property, parameter and variable declarations hold their annotation in `type`.
function isAnnotationHolder(
  node: Node,
): node is PropertyDeclaration | PropertySignature | ParameterDeclaration | VariableDeclaration {
  return (
    guards.isPropertyDeclaration(node) ||
    guards.isPropertySignatureDeclaration(node) ||
    guards.isParameterDeclaration(node) ||
    guards.isVariableDeclaration(node)
  );
}

// Signatures and accessors hold their annotation in `type` as well.
function isSignatureDeclaration(
  node: Node,
): node is
  | FunctionDeclaration
  | FunctionExpression
  | ArrowFunction
  | ConstructorDeclaration
  | MethodDeclaration
  | MethodSignature
  | GetAccessorDeclaration
  | SetAccessorDeclaration {
  return (
    guards.isFunctionDeclaration(node) ||
    guards.isFunctionExpression(node) ||
    guards.isArrowFunction(node) ||
    guards.isConstructorDeclaration(node) ||
    guards.isMethodDeclaration(node) ||
    guards.isMethodSignatureDeclaration(node) ||
    guards.isGetAccessorDeclaration(node) ||
    guards.isSetAccessorDeclaration(node)
  );
}

// Call, construct and index signatures and a type assertion hold their annotation in `type`.
function isSignatureTypeDeclaration(
  node: Node,
): node is CallSignatureDeclaration | ConstructSignatureDeclaration | IndexSignatureDeclaration | TypeAssertion {
  return (
    guards.isCallSignatureDeclaration(node) ||
    guards.isConstructSignatureDeclaration(node) ||
    guards.isIndexSignatureDeclaration(node) ||
    guards.isTypeAssertion(node)
  );
}

// A call-like expression's type arguments are types, not values.
function callTypeArguments(node: Node): readonly Node[] | undefined {
  return guards.isCallExpression(node) || guards.isNewExpression(node) || guards.isTaggedTemplateExpression(node)
    ? node.typeArguments
    : undefined;
}

// A type node that is not `void work()` (a value expression), nor an expression-with-type-arguments
// outside an `implements`/interface heritage clause, nor a type parameter outside a mapped/infer type.
function isTypeNodePosition(node: Node): boolean {
  if (guards.isVoidExpression(node.parent)) return false;
  if (guards.isExpressionWithTypeArguments(node)) return isPartOfTypeExpressionWithTypeArguments(node);
  if (guards.isTypeParameterDeclaration(node))
    return guards.isMappedTypeNode(node.parent) || guards.isInferTypeNode(node.parent);
  return true;
}

// The qualified name or property access a reference names (`ns.Config`), or undefined for other nodes.
function typeReferenceContainer(node: Node): Node | undefined {
  if (guards.isIdentifier(node)) {
    if (guards.isQualifiedName(node.parent) && node.parent.right === node) return node.parent;
    if (guards.isPropertyAccessExpression(node.parent) && node.parent.name === node) return node.parent;
    return node;
  }
  return guards.isQualifiedName(node) || guards.isPropertyAccessExpression(node) ? node : undefined;
}

// TypeScript's `isPartOfTypeNode`: whether a reference occupies a type position, so the compiler
// erases it at emit. The native SDK exposes the node guards but not this composed helper, and
// startup routing uses it to decide whether an import really loads its module.
function isPartOfTypeNode(node: Node): boolean {
  if (guards.isTypeNode(node)) return isTypeNodePosition(node);
  const reference = typeReferenceContainer(node);
  if (!reference) return false;
  const parent = reference.parent;
  // `typeof x` and `typeof import(...)` read the value at runtime.
  if (guards.isTypeQueryNode(parent)) return false;
  if (guards.isImportTypeNode(parent)) return !parent.isTypeOf;
  if (guards.isExpressionWithTypeArguments(parent)) return isPartOfTypeExpressionWithTypeArguments(parent);
  if (guards.isTypeNode(parent)) return true;
  if (guards.isTypeParameterDeclaration(parent) || guards.isJSDocTemplateTag(parent))
    return reference === parent.constraint;
  const annotation = annotationType(parent);
  if (annotation !== undefined) return reference === annotation;
  const typeArguments = callTypeArguments(parent);
  return typeArguments !== undefined && typeArguments.some((argument) => argument === reference);
}

const nativeSyntax: Partial<typeof TypeScript> = {
  ...ast,
  ...guards,
  ModifierFlags,
  ObjectFlags,
  SymbolFlags,
  TypeFlags,
  getCombinedModifierFlags,
  // A skipped array binding slot is a nameless BindingElement in the native tree.
  isOmittedExpression: (node: Node): node is OmittedExpression =>
    guards.isOmittedExpression(node) || (guards.isBindingElement(node) && !node.name),
  isBindingElement: (node: Node): node is BindingElement => guards.isBindingElement(node) && Boolean(node.name),
  isFunctionLike: guards.isFunctionLikeDeclaration,
  isClassLike: guards.isClassLikeDeclaration,
  isParameter: guards.isParameterDeclaration,
  isStringLiteralLike: guards.isStringLiteralLikeNode,
  isOptionalChain: (node: Node): node is OptionalChain => Boolean(node.flags & ast.NodeFlags.OptionalChain),
  forEachChild: <Result>(node: Node, visit: (child: Node) => Result | undefined): Result | undefined =>
    forEachChildOf(node, visit),
  findAncestor,
  isAssignmentTarget,
  isTypeAssertionExpression: guards.isTypeAssertion,
  isPropertySignature: guards.isPropertySignatureDeclaration,
  isMethodSignature: guards.isMethodSignatureDeclaration,
  isCaseOrDefaultClause,
  isIterationStatement,
  isParameterPropertyDeclaration,
  getModeForUsageLocation: (file: SourceFile) => file.impliedNodeFormat,
  skipParentheses,
  isPartOfTypeNode,
  getJSDocType: () => undefined,
  getJSDocParameterTags: () => [],
  getDecorators,
  canHaveDecorators,
  getModifiers,
  canHaveModifiers,
};

// The native syntax stands in for the `typescript` module wherever the rules call `loadSyntax()`;
// it implements the subset of that module the rules use.
// The rules read only that subset, so this one assertion widens the partial module to the full type.
// oxlint-disable-next-line typescript/consistent-type-assertions -- the object is a deliberate partial of the compiler module
export default nativeSyntax as typeof TypeScript;
