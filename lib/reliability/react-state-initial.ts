// What `useState` state properties are known to hold at runtime. A declared type or assertion proves nothing, so this
// reads the initial value and every use of the state and its setter, and gives up on anything else.
import { isDefaultLibrary, ts } from '../performance/engine/compiler.js';
import { REACT_MODULES, importedName } from '../performance/frontend/frontend-helpers.js';
import {
  effectiveProperty,
  staticFalsy,
  staticMemberName,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import { isAccess, withoutParentheses } from './source-helpers.js';
import type { AccessExpression } from './source-helpers.js';
import type { Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import { hasBitMask } from '../shared/analysis/ast-helpers.js';

// Kept per file so each state does not walk the whole file again.
const identifiersByFile = new WeakMap<SourceFile, Map<string, Identifier[]>>();
// Whether a state binding skips an assignment to a property, so repeated writes do not check the same uses again.
const verdictsByBinding = new WeakMap<Node, Map<string, boolean>>();

function identifiersNamed(name: Identifier): Identifier[] {
  const sourceFile = name.getSourceFile();
  let identifiers = identifiersByFile.get(sourceFile);
  if (!identifiers) {
    const collected = new Map<string, Identifier[]>();
    walkNodes(sourceFile, (node: Node) => {
      if (!ts.isIdentifier(node)) return;
      const named = collected.get(node.text);
      if (named) named.push(node);
      else collected.set(node.text, [node]);
    });
    identifiersByFile.set(sourceFile, collected);
    identifiers = collected;
  }
  return identifiers.get(name.text) ?? [];
}

function usesOf(name: Identifier, checker: CheckerAdapter): Identifier[] {
  const symbol = checker.getSymbolAtLocation(name);
  return identifiersNamed(name).filter((use) => use.pos !== name.pos && symbolOf(use, checker) === symbol);
}

// The node that stands where `node` is used, past wrappers such as parentheses, `as` and `!`.
function outermostWrapper(node: Node): Node {
  let outer = node;
  while (unwrapExpression(outer.parent) !== outer.parent) outer = outer.parent;
  return outer;
}

function isNonNullishLiteral(value: Expression): boolean {
  const literal = unwrapExpression(value);
  if (ts.isPrefixUnaryExpression(literal))
    return literal.operator === ts.SyntaxKind.MinusToken && isNonNullishLiteral(literal.operand);
  return (
    ts.isStringLiteralLike(literal) ||
    ts.isNumericLiteral(literal) ||
    ts.isBigIntLiteral(literal) ||
    literal.kind === ts.SyntaxKind.TrueKeyword ||
    literal.kind === ts.SyntaxKind.FalseKeyword
  );
}

// Whether the logical assignment `operator` leaves a property that holds `value` alone.
function skipsAssignment(operator: number, value: Expression, checker: CheckerAdapter): boolean {
  if (operator === ts.SyntaxKind.QuestionQuestionEqualsToken) return isNonNullishLiteral(value);
  if (operator === ts.SyntaxKind.BarBarEqualsToken) return isNonNullishLiteral(value) && !staticFalsy(value, checker);
  return operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken && staticFalsy(value, checker);
}

// What an object literal's own `member` starts as, when nothing later in the literal may replace it.
function initialValue(initial: Expression, member: string): Expression | undefined {
  const object = unwrapExpression(initial);
  if (!ts.isObjectLiteralExpression(object)) return;
  const property = effectiveProperty(object, member);
  if (property === undefined || property === 'unknown') return;
  return ts.isPropertyAssignment(property) ? property.initializer : undefined;
}

const listConstructorName = /^(?:(?:Big)?(?:Int|Uint|Float)\d+(?:Clamped)?)?Array$/;

// Where the numeric `length` of an array literal, or of a built-in `Array` or typed array, lives. An array owns one
// that cannot be removed. A typed array inherits it, so changing the prototype changes what is read.
function listLength(initial: Expression, checker: CheckerAdapter): 'own' | 'inherited' | undefined {
  const value = unwrapExpression(initial);
  if (ts.isArrayLiteralExpression(value)) return 'own';
  if (!ts.isNewExpression(value) || !ts.isIdentifier(value.expression)) return;
  const constructorName = value.expression.text;
  if (!listConstructorName.test(constructorName)) return;
  const declarations = checker.getSymbolAtLocation(value.expression)?.declarations ?? [];
  const isBuiltIn =
    declarations.length > 0 &&
    declarations.every((declaration: Node) => isDefaultLibrary(checker, declaration.getSourceFile()));
  if (!isBuiltIn) return;
  return constructorName === 'Array' ? 'own' : 'inherited';
}

// What is called when `name` is the callee, allowing the parentheses that `stateSetterCalledBy` allows.
function parenthesized(name: Node): Node {
  let outer = name;
  while (ts.isParenthesizedExpression(outer.parent)) outer = outer.parent;
  return outer;
}

// `setState(state)`, which gives React the object it already holds.
function isSetBack(use: Identifier, state: object, checker: CheckerAdapter): boolean {
  const callee = parenthesized(use);
  const call = callee.parent;
  if (!ts.isCallExpression(call) || call.expression !== callee) return false;
  const argument = call.arguments[0] && unwrapExpression(call.arguments[0]);
  return Boolean(argument && ts.isIdentifier(argument) && checker.getSymbolAtLocation(argument) === state);
}

// A typed array reads these keys from its own elements, so no getter can run.
function isElementKey(key: string): boolean {
  const index = Number(key);
  return Number.isSafeInteger(index) && index >= 0 && String(index) === key;
}

interface MemberProof {
  member: string;
  skips: (operator: number) => boolean;
  hasElements: boolean;
  isPrimitiveSibling: (key: string) => boolean;
}

// The only uses of the state that cannot change `member`, or let other code do so: `setState(state)`, a logical
// assignment to `state.member` that its initial value skips, and a safe read of an own property or typed array element.
function keepsMember(use: Identifier, proof: MemberProof, setter: object, checker: CheckerAdapter): boolean {
  const { member, skips, hasElements, isPrimitiveSibling } = proof;
  const value = outermostWrapper(use);
  const parent = value.parent;
  if (ts.isCallExpression(parent) && parent.arguments[0] === value) {
    const callee = withoutParentheses(parent.expression);
    return ts.isIdentifier(callee) && checker.getSymbolAtLocation(callee) === setter;
  }
  if (!isAccess(parent) || parent.expression !== value) return false;
  const key = staticMemberName(parent);
  if (key === undefined || (key !== member && !(hasElements && isElementKey(key)) && !isPrimitiveSibling(key)))
    return false;
  const target = outermostWrapper(parent);
  const write = target.parent;
  if (key === member && ts.isBinaryExpression(write) && write.left === target && skips(write.operatorToken.kind))
    return true;
  return !ts.isAssignmentTarget(target) && !ts.isDeleteExpression(write);
}

function provesSkip(binding: Node, member: string, operator: number, checker: CheckerAdapter): boolean {
  if (!ts.isBindingElement(binding) || !ts.isIdentifier(binding.name)) return false;
  const pattern = binding.parent;
  if (!ts.isArrayBindingPattern(pattern)) return false;
  const [stateElement, setterElement] = pattern.elements;
  if (stateElement?.pos !== binding.pos) return false;
  if (!setterElement || !ts.isBindingElement(setterElement) || !ts.isIdentifier(setterElement.name)) return false;
  const declaration = pattern.parent;
  // A module-level binding could be exported, so only one inside a function has all its uses in view.
  if (!ts.isVariableDeclaration(declaration) || !ts.findAncestor(declaration, ts.isFunctionLike)) return false;
  if (!hasBitMask(declaration.parent.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const)) return false;
  const initializer = declaration.initializer && withoutParentheses(declaration.initializer);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  if (importedName(initializer.expression, checker, REACT_MODULES) !== 'useState') return false;
  const [initial] = initializer.arguments;
  if (!initial) return false;
  const isNullishAssignment = (kind: number) => kind === ts.SyntaxKind.QuestionQuestionEqualsToken;
  const list = isNullishAssignment(operator) && member === 'length' ? listLength(initial, checker) : undefined;
  const value = list ? undefined : initialValue(initial, member);
  const skips = list ? isNullishAssignment : value && ((kind: number) => skipsAssignment(kind, value, checker));
  if (!skips?.(operator)) return false;
  const state = checker.getSymbolAtLocation(binding.name);
  const setter = checker.getSymbolAtLocation(setterElement.name);
  if (!state || !setter) return false;
  // Any other setter call, or the setter handed elsewhere, could replace the state with a value that is not known.
  if (!usesOf(setterElement.name, checker).every((use) => isSetBack(use, state, checker))) return false;
  // No use of an array can make its own `length` nullish, so only replacing the state matters.
  if (list === 'own') return true;
  const proof: MemberProof = {
    member,
    skips,
    hasElements: list === 'inherited',
    isPrimitiveSibling(key) {
      const sibling = initialValue(initial, key);
      return Boolean(sibling && (isNonNullishLiteral(sibling) || staticFalsy(sibling, checker)));
    },
  };
  return usesOf(binding.name, checker).every((use) => keepsMember(use, proof, setter, checker));
}

// Whether `state.member` certainly holds a value that the logical assignment `operator` does not replace.
function isSkippedByInitialValue(operator: number, target: AccessExpression, checker: CheckerAdapter): boolean {
  const root = unwrapExpression(target.expression);
  const member = staticMemberName(target);
  if (member === undefined || !ts.isIdentifier(root)) return false;
  const binding = checker.getSymbolAtLocation(root)?.declarations?.[0];
  if (!binding) return false;
  let verdicts = verdictsByBinding.get(binding);
  if (!verdicts) verdictsByBinding.set(binding, (verdicts = new Map()));
  const key = `${operator} ${member}`;
  let verdict = verdicts.get(key);
  if (verdict === undefined) verdicts.set(key, (verdict = provesSkip(binding, member, operator, checker)));
  return verdict;
}

export { isSkippedByInitialValue };
