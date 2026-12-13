import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { isStandardArrayCall, outerExpression, standardInterface } from '../collections/repeated.js';
import type {
  ArrowFunction,
  CallExpression,
  ConciseBody,
  Expression,
  FunctionExpression,
  Node,
  ParameterDeclaration,
  SyntaxKind,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const nativeIncludes = new Set(['Array', 'ReadonlyArray', 'String']);

let builtFor: typeof ts.SyntaxKind | undefined;
let logicalOperators = new Set<SyntaxKind>();
let predicateOperators = new Set<SyntaxKind>();
let mirroredOperators = new Map<SyntaxKind, SyntaxKind>();
let existenceTests = new Map<number, Map<SyntaxKind, string>>();

function syntaxTables() {
  if (builtFor === ts.SyntaxKind) {
    return { logicalOperators, predicateOperators, mirroredOperators, existenceTests };
  }
  const kinds = ts.SyntaxKind;
  logicalOperators = new Set<SyntaxKind>([kinds.AmpersandAmpersandToken, kinds.BarBarToken]);
  predicateOperators = new Set<SyntaxKind>([
    ...logicalOperators,
    kinds.QuestionQuestionToken,
    kinds.EqualsEqualsEqualsToken,
    kinds.ExclamationEqualsEqualsToken,
    kinds.LessThanToken,
    kinds.LessThanEqualsToken,
    kinds.GreaterThanToken,
    kinds.GreaterThanEqualsToken,
  ]);
  mirroredOperators = new Map<SyntaxKind, SyntaxKind>([
    [kinds.LessThanToken, kinds.GreaterThanToken],
    [kinds.GreaterThanToken, kinds.LessThanToken],
    [kinds.LessThanEqualsToken, kinds.GreaterThanEqualsToken],
    [kinds.GreaterThanEqualsToken, kinds.LessThanEqualsToken],
  ]);
  existenceTests = new Map<number, Map<SyntaxKind, string>>([
    [
      0,
      new Map<SyntaxKind, string>([
        [kinds.ExclamationEqualsEqualsToken, 'some()'],
        [kinds.ExclamationEqualsToken, 'some()'],
        [kinds.EqualsEqualsEqualsToken, '!some()'],
        [kinds.EqualsEqualsToken, '!some()'],
        [kinds.GreaterThanToken, 'some()'],
        [kinds.LessThanEqualsToken, '!some()'],
      ]),
    ],
    [
      1,
      new Map<SyntaxKind, string>([
        [kinds.GreaterThanEqualsToken, 'some()'],
        [kinds.LessThanToken, '!some()'],
      ]),
    ],
  ]);
  builtFor = ts.SyntaxKind;
  return { logicalOperators, predicateOperators, mirroredOperators, existenceTests };
}

function existenceComparison(length: Node): string | undefined {
  const expression = outerExpression(length);
  const parent = expression.parent;
  if (!ts.isBinaryExpression(parent)) return;
  const lengthOnLeft = parent.left === expression;
  const other = ts.skipOuterExpressions(lengthOnLeft ? parent.right : parent.left);
  if (!ts.isNumericLiteral(other)) return;
  const operator = parent.operatorToken.kind;
  const { mirroredOperators: mirrored, existenceTests: tests } = syntaxTables();
  const normalized = lengthOnLeft ? operator : (mirrored.get(operator) ?? operator);
  return tests.get(Number(other.text))?.get(normalized);
}

function isBooleanConversion(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node) || node.arguments.length !== 1) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isIdentifier(callee) || callee.text !== 'Boolean') return false;
  const declarations = checker.getSymbolAtLocation(callee)?.declarations;
  return (
    !!declarations?.length &&
    declarations.every((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

function consumesTruthiness(length: Node, checker: CheckerAdapter): boolean {
  let expression = outerExpression(length);
  let parent = expression.parent;
  while (ts.isBinaryExpression(parent) && syntaxTables().logicalOperators.has(parent.operatorToken.kind)) {
    expression = outerExpression(parent);
    parent = expression.parent;
  }
  if (ts.isIfStatement(parent) || ts.isWhileStatement(parent) || ts.isDoStatement(parent))
    return parent.expression === expression;
  if (ts.isConditionalExpression(parent) || ts.isForStatement(parent)) return parent.condition === expression;
  if (isBooleanConversion(parent, checker)) return true;
  return ts.isPrefixUnaryExpression(parent) && parent.operator === ts.SyntaxKind.ExclamationToken;
}

// Early exit changes how many times the predicate runs. Accept simple tests
// with recognized operations so callbacks with visible side effects stay intact.
function simpleTest(expression: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (
    ts.isIdentifier(value) ||
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  )
    return true;
  if (ts.isPrefixUnaryExpression(value))
    return value.operator === ts.SyntaxKind.ExclamationToken && simpleTest(value.operand, checker);
  if (ts.isBinaryExpression(value))
    return (
      syntaxTables().predicateOperators.has(value.operatorToken.kind) &&
      simpleTest(value.left, checker) &&
      simpleTest(value.right, checker)
    );
  if (ts.isPropertyAccessExpression(value)) {
    const property = checker.getSymbolAtLocation(value.name);
    if (property?.declarations?.some(ts.isGetAccessorDeclaration)) return false;
    return simpleTest(value.expression, checker);
  }
  if (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'includes' &&
    value.arguments.length === 1
  ) {
    return (
      nativeIncludes.has(standardInterface(value, checker) ?? '') &&
      simpleTest(value.expression.expression, checker) &&
      simpleTest(value.arguments[0], checker)
    );
  }
  return false;
}

function checkFilterExistence(
  call: CallExpression,
  context: PerformanceRuleContext,
  predicate: ArrowFunction | FunctionExpression | undefined,
): void {
  if (!predicate || call.arguments.length !== 1) return;
  const length = outerExpression(call).parent;
  if (!ts.isPropertyAccessExpression(length) || length.name.text !== 'length' || ts.isOptionalChain(length)) return;
  const replacement =
    existenceComparison(length) || (consumesTruthiness(length, context.checker) ? 'some()' : undefined);
  const callee = call.expression;
  if (!replacement || !isStandardArrayCall(call, context.checker) || !ts.isPropertyAccessExpression(callee)) return;
  if (
    predicate.parameters.some(
      (parameter: ParameterDeclaration) => parameter.initializer || !ts.isIdentifier(parameter.name),
    )
  )
    return;
  let condition: ConciseBody = predicate.body;
  if (ts.isBlock(condition)) {
    const [only] = condition.statements;
    if (condition.statements.length !== 1 || !ts.isReturnStatement(only) || !only.expression) return;
    condition = only.expression;
  }
  if (simpleTest(condition, context.checker)) {
    context.report(
      callee.name,
      'filter-for-existence',
      `filter() scans every element and allocates all matches only for an existence check. Use \`${replacement}\` with the same predicate; it stops at the first match, provided the predicate has no side effects.`,
    );
  }
}

export { checkFilterExistence };
