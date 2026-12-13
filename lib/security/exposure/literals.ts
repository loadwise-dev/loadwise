// Syntax helpers shared by the exposure rules: option objects, literal values and call shapes.
import { ts } from '../../shared/analysis/compiler.js';
import {
  effectiveProperty,
  staticPropertyName,
  unwrapExpression as unwrap,
} from '../../shared/analysis/ast-semantics.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SpreadElement,
  Statement,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function nameText(name: Node): string | undefined {
  return ts.isIdentifier(name) || ts.isStringLiteralLike(name) ? name.text : undefined;
}

// The object literal an options expression stands for: itself, or a `const` that holds one.
function objectLiteralOf(
  expression: Expression | undefined,
  checker: CheckerAdapter,
): ObjectLiteralExpression | undefined {
  const node = unwrap(expression);
  if (!node) return;
  if (ts.isObjectLiteralExpression(node)) return node;
  if (!ts.isIdentifier(node)) return;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  const initializer = unwrap(declaration.initializer);
  return initializer && ts.isObjectLiteralExpression(initializer) ? initializer : undefined;
}

// Undefined means the receiver is not a literal. Null means its selected value is unknown.
function literalMemberValue(
  receiver: Expression,
  name: string,
  checker: CheckerAdapter,
): Expression | null | undefined {
  const literal = objectLiteralOf(receiver, checker);
  if (!literal) return;
  const property = effectiveProperty(literal, name, { checker });
  if (!property || property === 'unknown') return null;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  return ts.isShorthandPropertyAssignment(property) ? property.name : null;
}

interface FoundProperty {
  property: PropertyAssignment | ShorthandPropertyAssignment;
  value: Expression | Identifier;
}

// { property, value } for the member `name` of an object literal; value is the unwrapped
// initializer.
function findProperty(literal: ObjectLiteralExpression, name: string): FoundProperty | undefined {
  for (const property of literal.properties) {
    if (ts.isPropertyAssignment(property) && nameText(property.name) === name)
      return { property, value: unwrap(property.initializer) };
    if (ts.isShorthandPropertyAssignment(property) && property.name.text === name)
      return { property, value: property.name };
  }
}

// Undefined means absent. Null means the effective value (or inherited value) is unknown.
function effectiveDataProperty(literal: ObjectLiteralExpression, name: string): FoundProperty | null | undefined {
  let hasPrototypeInitializer = false;
  for (let index = literal.properties.length - 1; index >= 0; index--) {
    const property = literal.properties[index];
    if (ts.isSpreadAssignment(property) || ts.isComputedPropertyName(property.name)) return null;
    const key = nameText(property.name);
    if (key === '__proto__' && ts.isPropertyAssignment(property)) hasPrototypeInitializer = true;
    if (key !== name) continue;
    if (ts.isPropertyAssignment(property)) return { property, value: unwrap(property.initializer) };
    if (ts.isShorthandPropertyAssignment(property)) return { property, value: property.name };
    return null;
  }
  if (hasPrototypeInitializer) return null;
}

// A spread or computed key means the literal does not state every option, so a missing one proves
// nothing.
function isFullyLiteral(literal: ObjectLiteralExpression): boolean {
  return literal.properties.every(
    (property) => !ts.isSpreadAssignment(property) && !(property.name && ts.isComputedPropertyName(property.name)),
  );
}

function isTrue(node: Node | undefined) {
  return node?.kind === ts.SyntaxKind.TrueKeyword;
}

function isFalse(node: Node | undefined) {
  return node?.kind === ts.SyntaxKind.FalseKeyword;
}

// `res.status(500).json(...)` -> `res`; undefined when the chain does not start at a plain
// identifier.
function chainRootName(expression: Expression) {
  let node = unwrap(expression);
  while (
    node &&
    (ts.isPropertyAccessExpression(node) || ts.isCallExpression(node) || ts.isElementAccessExpression(node))
  )
    node = unwrap(node.expression);
  return node && ts.isIdentifier(node) ? node.text : undefined;
}

// The called method name of `receiver.method(...)`.
function methodName(call: CallExpression) {
  const callee = unwrap(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
}

// Parentheses, `as`, `!` and `await` removed. bindings.cjs offers the same, but its type-assertion
// check is missing from the native syntax, which would skip every file that reads it.
function unwrapAwaited(expression: Expression): Expression;
function unwrapAwaited(expression: Expression | undefined): Expression | undefined;
function unwrapAwaited(expression: Expression | undefined): Expression | undefined {
  let value = expression && ts.skipOuterExpressions(expression);
  while (value && ts.isAwaitExpression(value)) value = ts.skipOuterExpressions(value.expression);
  return value;
}

// A spread's type is its element type, which says nothing about whether an element exists. Only a
// tuple with a required first element proves that.
function spreadMayPassNothing(value: SpreadElement, checker: CheckerAdapter) {
  const type = checker.getTypeAtLocation(value.expression);
  const first = checker.isTupleType?.(type) ? type.getProperty('0') : undefined;
  return !first || Boolean(first.flags & ts.SymbolFlags.Optional);
}

// Yields, in order, each value that may be passed first: `f(...tags, value)` passes an element of
// `tags`, or `value` when `tags` is empty. Every candidate after the first is therefore conditional.
// Spread array and string literals are looked through; a non-empty string stands for its first
// character. Returns true once a position is certainly filled, including by a hole's `undefined`.
function* firstArgumentCandidates(
  elements: readonly Expression[],
  checker: CheckerAdapter,
): Generator<Expression, boolean> {
  for (const element of elements) {
    if (!ts.isSpreadElement(element)) {
      if (!ts.isOmittedExpression(element)) yield element;
      return true;
    }
    const spread = unwrapAwaited(element.expression);
    if (ts.isArrayLiteralExpression(spread)) {
      if (yield* firstArgumentCandidates(spread.elements, checker)) return true;
    } else if (ts.isStringLiteralLike(spread)) {
      if (!spread.text) continue;
      yield spread;
      return true;
    } else {
      yield element;
      if (!spreadMayPassNothing(element, checker)) return true;
    }
  }
  return false;
}

// Assesses what a call passes first, stopping at the first candidate `assess` has a result for. A
// result for a later candidate becomes `conditionalResult`, as that value is passed only when every
// spread before it is empty.
function assessFirstArgument<Result>(
  call: CallExpression,
  checker: CheckerAdapter,
  assess: (value: Expression) => Result | undefined,
  conditionalResult: Result,
): Result | undefined {
  let isFallback = false;
  for (const candidate of firstArgumentCandidates(call.arguments, checker)) {
    const result = assess(candidate);
    if (result) return isFallback ? conditionalResult : result;
    isFallback = true;
  }
}

const nonProductionWhenTrue = [
  /NODE_ENV\s*(?:!==|!=)\s*['"]production['"]/,
  /NODE_ENV\s*(?:===|==)\s*['"](?:development|dev|local|test)['"]/,
  /(?<!!)\b(?:isDev|isDevelopment|isLocal|isTest)\b/,
  /!\s*(?:isProd|isProduction)\b/,
];
const nonProductionWhenFalse = [
  /NODE_ENV\s*(?:===|==)\s*['"]production['"]/,
  /(?<!!)\b(?:isProd|isProduction)\b/,
  /!\s*(?:isDev|isDevelopment|isLocal|isTest)\b/,
];

function matchesAny(patterns: readonly RegExp[], text: string) {
  return patterns.some((pattern) => pattern.test(text));
}

// The conditions `node` runs under inside its function: `{ condition, branch }` for each enclosing
// if, ternary or
// `&&`, innermost first, where branch is 'true' or 'false'.
interface EnclosingBranch {
  condition: Expression;
  branch: 'true' | 'false';
}

function* enclosingBranches(node: Node): Generator<EnclosingBranch> {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) return;
    let condition: Expression | undefined;
    let branch: 'true' | 'false' | undefined;
    if (ts.isIfStatement(parent)) {
      condition = parent.expression;
      branch = child === parent.thenStatement ? 'true' : child === parent.elseStatement ? 'false' : undefined;
    } else if (ts.isConditionalExpression(parent)) {
      condition = parent.condition;
      branch = child === parent.whenTrue ? 'true' : child === parent.whenFalse ? 'false' : undefined;
    } else if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken) {
      condition = parent.left;
      branch = child === parent.right ? 'true' : undefined;
    }
    if (branch && condition) yield { condition, branch };
  }
}

function alwaysExits(statement: Statement): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  if (!ts.isBlock(statement)) return false;
  const last = statement.statements.at(-1);
  return last !== undefined && alwaysExits(last);
}

// Conditions of earlier `if (cond) return/throw;` guards in enclosing blocks, innermost first.
function* precedingExitGuards(node: Node): Generator<Expression> {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) return;
    if (!ts.isBlock(parent)) continue;
    for (const statement of parent.statements) {
      if (statement === child) break;
      if (ts.isIfStatement(statement) && !statement.elseStatement && alwaysExits(statement.thenStatement)) {
        yield statement.expression;
      }
    }
  }
}

// True when `node` only runs outside production: inside the right branch of an environment check,
// or after an early-exit production guard.
function underNonProductionGuard(node: Node) {
  for (const { condition, branch } of enclosingBranches(node)) {
    if (matchesAny(branch === 'true' ? nonProductionWhenTrue : nonProductionWhenFalse, condition.getText())) {
      return true;
    }
  }
  for (const condition of precedingExitGuards(node)) {
    if (matchesAny(nonProductionWhenFalse, condition.getText())) return true;
  }
  return false;
}

// The values an object or array literal holds: property initializers, shorthand names and spread
// sources. Methods and accessors are code, not data, and array holes hold nothing.
function literalValues(node: ObjectLiteralExpression | ArrayLiteralExpression): Expression[] {
  if (ts.isArrayLiteralExpression(node))
    return node.elements.flatMap((element) => {
      if (ts.isOmittedExpression(element)) return [];
      return [ts.isSpreadElement(element) ? element.expression : element];
    });
  // Inline spreads copy properties in source order. Only the final value of each key survives.
  const values = new Map<string | Node, Expression>();
  const pending = [...node.properties].reverse();
  for (let property = pending.pop(); property; property = pending.pop()) {
    if (ts.isSpreadAssignment(property)) {
      const spread = unwrap(property.expression);
      if (!ts.isObjectLiteralExpression(spread)) {
        values.set(property, property.expression);
        continue;
      }
      for (let index = spread.properties.length - 1; index >= 0; index--) pending.push(spread.properties[index]);
      continue;
    }
    const key = staticPropertyName(property.name) ?? property;
    if (ts.isPropertyAssignment(property)) values.set(key, property.initializer);
    else if (ts.isShorthandPropertyAssignment(property)) values.set(key, property.name);
    else values.delete(key);
  }
  return [...values.values()];
}

export {
  literalValues,
  literalMemberValue,
  unwrap,
  unwrapAwaited,
  nameText,
  objectLiteralOf,
  findProperty,
  effectiveDataProperty,
  isFullyLiteral,
  isTrue,
  isFalse,
  chainRootName,
  methodName,
  assessFirstArgument,
  enclosingBranches,
  precedingExitGuards,
  underNonProductionGuard,
};
