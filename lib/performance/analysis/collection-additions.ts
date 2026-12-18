// The syntax around a collection that changes its size after declaration: loops and iteration callbacks
// that repeat a statement, and the pushes, assignments and hand-offs that fill a local collection.
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { smallLiteralValue, symbolOf } from './collection-trace.js';
import type {
  Declaration,
  Expression,
  ForStatement,
  Identifier,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { Trace } from './collection-trace.js';

const iterationCallbackMethods = new Set([
  'forEach',
  'map',
  'flatMap',
  'filter',
  'reduce',
  'some',
  'every',
  'find',
  'findIndex',
]);
const mutatingMethods = new Set(['push', 'unshift', 'splice']);

// What a repeat walks: a collection, or the trip count of a counting loop over small literals.
type RepeatDomain = Expression | number;

// The `.length` read of a collection, also as `items.length - 1` when counting down from the last index.
function lengthReceiver(expression: Expression | undefined, allowLastIndex: boolean): Expression | undefined {
  let value = expression && ts.skipOuterExpressions(expression);
  if (
    allowLastIndex &&
    value &&
    ts.isBinaryExpression(value) &&
    value.operatorToken.kind === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(ts.skipOuterExpressions(value.right))
  )
    value = ts.skipOuterExpressions(value.left);
  if (value && ts.isPropertyAccessExpression(value) && value.name.text === 'length') return value.expression;
}

// +1 for `i++` or `i += 2`, -1 for `i--` or `i -= 1`, undefined for any other update of the counter.
function counterDirection(incrementor: Expression | undefined, counter: string): number | undefined {
  const step = incrementor && ts.skipOuterExpressions(incrementor);
  if (!step) return;
  if (ts.isPrefixUnaryExpression(step) || ts.isPostfixUnaryExpression(step)) {
    if (!ts.isIdentifier(step.operand) || step.operand.text !== counter) return;
    if (step.operator === ts.SyntaxKind.PlusPlusToken) return 1;
    if (step.operator === ts.SyntaxKind.MinusMinusToken) return -1;
    return;
  }
  if (!ts.isBinaryExpression(step) || !ts.isIdentifier(step.left) || step.left.text !== counter) return;
  const amount = smallLiteralValue(step.right);
  if (!amount || !ts.isNumericLiteral(ts.skipOuterExpressions(step.right))) return;
  if (step.operatorToken.kind === ts.SyntaxKind.PlusEqualsToken) return 1;
  if (step.operatorToken.kind === ts.SyntaxKind.MinusEqualsToken) return -1;
}

const upwardLimits = syntaxKindSet(() => [ts.SyntaxKind.LessThanToken, ts.SyntaxKind.LessThanEqualsToken]);
const downwardLimits = syntaxKindSet(() => [ts.SyntaxKind.GreaterThanToken, ts.SyntaxKind.GreaterThanEqualsToken]);
const inclusiveLimits = syntaxKindSet(() => [ts.SyntaxKind.LessThanEqualsToken, ts.SyntaxKind.GreaterThanEqualsToken]);

// What a counting `for` loop walks, from its counter's start, comparison and direction together:
// `for (let i = 0; i < items.length; i++)` and `for (let i = items.length - 1; i >= 0; i--)` walk `items`,
// `for (let i = 0; i < 5; i++)` runs 5 times. Undefined when the trip count cannot be established.
function forLoopIterable(loop: ForStatement): RepeatDomain | undefined {
  const declarations =
    loop.initializer && ts.isVariableDeclarationList(loop.initializer) && loop.initializer.declarations;
  const [counterDeclaration] = declarations || [];
  if (!declarations || declarations.length !== 1 || !ts.isIdentifier(counterDeclaration.name)) return;
  const counter = counterDeclaration.name.text;
  const condition = loop.condition && ts.skipOuterExpressions(loop.condition);
  if (!condition || !ts.isBinaryExpression(condition)) return;
  const left = ts.skipOuterExpressions(condition.left);
  if (!ts.isIdentifier(left) || left.text !== counter) return;
  const operator = condition.operatorToken.kind;
  const direction = counterDirection(loop.incrementor, counter);
  const inclusive = inclusiveLimits.has(operator) ? 1 : 0;
  const start = counterDeclaration.initializer;
  if (direction === 1 && upwardLimits.has(operator)) {
    const walked = lengthReceiver(condition.right, false);
    if (walked) return walked;
    return tripCount(smallLiteralValue(start), smallLiteralValue(condition.right), inclusive, start, condition.right);
  }
  if (direction === -1 && downwardLimits.has(operator)) {
    const walked = lengthReceiver(start, true);
    if (walked) return walked;
    return tripCount(smallLiteralValue(condition.right), smallLiteralValue(start), inclusive, condition.right, start);
  }
}

// The iterations between two plain non-negative numeric literals, `low` up to `high`.
function tripCount(
  low: number | undefined,
  high: number | undefined,
  inclusive: number,
  lowNode: Expression | undefined,
  highNode: Expression | undefined,
): number | undefined {
  const isPlain = (node: Expression | undefined) => !!node && ts.isNumericLiteral(ts.skipOuterExpressions(node));
  if (low === undefined || high === undefined || !isPlain(lowNode) || !isPlain(highNode)) return;
  return Math.max(0, high - low + inclusive);
}

// The loops and iteration callbacks between `node` and `boundary` that repeat it, as the collections they walk
// or the trip counts of counting loops.
function enclosingIterables(node: Node, boundary: Node | undefined): RepeatDomain[] | undefined {
  const iterables: RepeatDomain[] = [];
  for (let current: Node = node; current.parent && current !== boundary; current = current.parent) {
    const parent = current.parent;
    if ((ts.isForOfStatement(parent) || ts.isForInStatement(parent)) && current === parent.statement)
      iterables.push(parent.expression);
    else if (ts.isForStatement(parent) && current === parent.statement) {
      const iterable = forLoopIterable(parent);
      if (iterable === undefined) return;
      iterables.push(iterable);
    } else if (ts.isWhileStatement(parent) || ts.isDoStatement(parent)) return;
    else if (ts.isFunctionLike(current)) {
      // A named function, route handler or event listener may run any number of times, so only an
      // inline iteration callback has a known repeat count.
      const callee =
        ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === current)
          ? parent.expression
          : undefined;
      if (!callee || !ts.isPropertyAccessExpression(callee) || !iterationCallbackMethods.has(callee.name.text)) return;
      iterables.push(callee.expression);
    }
  }
  return iterables;
}

function isIterationCallback(fn: Node): boolean {
  const call = fn.parent;
  return (
    ts.isCallExpression(call) &&
    call.arguments.some((argument) => argument === fn) &&
    ts.isPropertyAccessExpression(call.expression) &&
    iterationCallbackMethods.has(call.expression.name.text)
  );
}

function isMutationOf(reference: Identifier): Node | undefined {
  const parent = reference.parent;
  if (
    ts.isPropertyAccessExpression(parent) &&
    parent.expression === reference &&
    mutatingMethods.has(parent.name.text) &&
    ts.isCallExpression(parent.parent)
  )
    return parent.parent;
  if (
    ts.isElementAccessExpression(parent) &&
    parent.expression === reference &&
    ts.isBinaryExpression(parent.parent) &&
    parent.parent.left === parent &&
    parent.parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  )
    return parent.parent;
  if (
    ts.isBinaryExpression(parent) &&
    parent.left === reference &&
    parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  )
    return parent;
}

function referencesIn(
  scope: Node,
  declaration: VariableDeclaration | ParameterDeclaration,
  trace: Trace,
): Identifier[] {
  if (!ts.isIdentifier(declaration.name)) return [];
  const name = declaration.name.text;
  const references: Identifier[] = [];
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node.text === name && node !== declaration.name) {
      if (symbolOf(node, trace)?.valueDeclaration === declaration) references.push(node);
    }
    ts.forEachChild(node, visit);
  })(scope);
  return references;
}

// Library and ambient functions such as `Promise.all` or `console.log` read their arguments; a
// project function, or one that cannot be resolved, may fill them.
function isDeclaredOnly(callee: Expression, trace: Trace): boolean {
  const name = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  const declarations = symbolOf(name, trace)?.declarations ?? [];
  return (
    declarations.length > 0 &&
    declarations.every(
      (declaration) =>
        declaration.getSourceFile().isDeclarationFile ||
        (isDeclarationNode(declaration) &&
          hasBitFlag(ts.getCombinedModifierFlags(declaration), ts.ModifierFlags.Ambient)),
    )
  );
}

// Symbols list their declarations as plain nodes; only a module symbol lists a source file, which has no modifiers.
function isDeclarationNode(node: Node): node is Declaration {
  return !ts.isSourceFile(node);
}

// A reference that hands the collection itself to other code, which may fill it: an argument of a
// project call such as `collect(ids, rows)`, or an alias such as `const list = ids` or `{ ids }`.
// An array literal element is a read: `[a, b]` is mostly returned or iterated, rarely filled.
function escapes(reference: Identifier, trace: Trace): boolean {
  const parent = reference.parent;
  if ((ts.isCallExpression(parent) || ts.isNewExpression(parent)) && parent.arguments?.includes(reference))
    return !isDeclaredOnly(parent.expression, trace);
  if (ts.isVariableDeclaration(parent)) return parent.initializer === reference;
  if (ts.isPropertyAssignment(parent))
    return parent.initializer === reference && !ts.isReturnStatement(parent.parent.parent);
  if (ts.isBinaryExpression(parent))
    return parent.right === reference && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
  // `return { ids }` only hands the finished value back; an object kept or passed on is an alias.
  return ts.isShorthandPropertyAssignment(parent) && !ts.isReturnStatement(parent.parent.parent);
}

function isAmbient(declaration: VariableDeclaration): boolean {
  return (
    declaration.getSourceFile().isDeclarationFile ||
    hasBitFlag(ts.getCombinedModifierFlags(declaration), ts.ModifierFlags.Ambient)
  );
}

export { enclosingIterables, escapes, isAmbient, isIterationCallback, isMutationOf, referencesIn };
export type { RepeatDomain };
