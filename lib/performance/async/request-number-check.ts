// request-number-unvalidated: a number parsed from request input reaches a query or calculation unchecked.
import { ts } from '../../shared/analysis/compiler.js';
import { calleeName } from '../analysis/call-syntax.js';
import { enclosingRequestHandler } from '../request/request-handlers.js';
import { traceInputs, requestInputOf } from '../request/request-inputs.js';
import { hasRequestDecorator } from './json-input-origin.js';
import { forEachInScope, functionBody } from './function-scope.js';
import type {
  CallExpression,
  Expression,
  Node,
  ParameterDeclaration,
  PrefixUnaryExpression,
  VariableDeclaration,
} from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';
import type { InputSourceOf } from '../types/request-input.js';

const NUMBER_RULE = 'request-number-unvalidated';

const NUMBER_MESSAGE =
  'This number is parsed from request input and used without a check, so `abc` becomes `NaN` and a huge or negative value passes straight through to the query or calculation. Check `Number.isFinite` (or `Number.isInteger`) and the allowed range before using it, or validate the input with a schema.';

const NUMBER_PARSERS = new Set(['Number', 'parseInt', 'parseFloat', 'Number.parseInt', 'Number.parseFloat']);
const NUMBER_CHECKS = new Set([
  'isNaN',
  'isFinite',
  'Number.isNaN',
  'Number.isFinite',
  'Number.isInteger',
  'Number.isSafeInteger',
  'Math.min',
  'Math.max',
]);
const CLAMP_CALL = /clamp/i;
const SINK_METHODS = new Set(['slice', 'splice', 'limit', 'skip', 'take', 'offset', 'at', 'repeat', 'fill']);
const SINK_PROPERTIES = new Set(['limit', 'skip', 'take', 'offset', 'first', 'last', 'top', 'perPage', 'pageSize']);
const QUERY_METHODS =
  /^(?:find\w*|query|execute|raw|where\w*|update\w*|delete\w*|destroy|count|aggregate|paginate|get(?:By\w*)?|select\w*|insert\w*|upsert|create\w*)$/;
const isComparisonOperator = (kind: number): boolean =>
  kind === ts.SyntaxKind.LessThanToken ||
  kind === ts.SyntaxKind.LessThanEqualsToken ||
  kind === ts.SyntaxKind.GreaterThanToken ||
  kind === ts.SyntaxKind.GreaterThanEqualsToken;
const isArithmeticOperator = (kind: number): boolean =>
  kind === ts.SyntaxKind.PlusToken ||
  kind === ts.SyntaxKind.MinusToken ||
  kind === ts.SyntaxKind.AsteriskToken ||
  kind === ts.SyntaxKind.SlashToken ||
  kind === ts.SyntaxKind.PercentToken ||
  kind === ts.SyntaxKind.AsteriskAsteriskToken;

function parsedInput(node: Node): Expression | undefined {
  if (ts.isCallExpression(node) && NUMBER_PARSERS.has(ts.skipOuterExpressions(node.expression).getText()))
    return node.arguments[0];
  const isUnaryPlus = ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.PlusToken;
  if (isUnaryPlus && !ts.isNumericLiteral(node.operand)) return node.operand;
}

// Nest `@Query('page', ParseIntPipe)` and DTO class parameters are validated before the handler
// runs.
function isValidatedParameter(parameter: ParameterDeclaration): boolean {
  const hasPipe = parameter.modifiers?.some(
    (modifier) =>
      ts.isDecorator(modifier) && ts.isCallExpression(modifier.expression) && modifier.expression.arguments.length > 1,
  );
  return !!hasPipe || (!!parameter.type && ts.isTypeReferenceNode(parameter.type));
}

// Request reads that skipped validation: `@Query('page') page: string` counts, a DTO class
// parameter does not.
function rawRequestSource(handler: FunctionWithBody): InputSourceOf {
  const base = requestInputOf(handler);
  return (parameter, node) => {
    if (hasRequestDecorator(parameter)) return isValidatedParameter(parameter) ? undefined : {};
    return base(parameter, node);
  };
}

function isRawRequestNumber(input: Expression, handler: RequestHandlerFunction): boolean {
  const sources = traceInputs(input, handler, rawRequestSource(handler));
  return sources.length > 0 && sources.every((source) => !source.schema);
}

// Walks up from a use of the number through wrappers; true when it lands in a query, a size call,
// an index or arithmetic whose result is kept.
function reachesSink(use: Node): boolean {
  let child: Node = use;
  for (let parent = use.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isParenthesizedExpression(parent) || ts.isAsExpression(parent) || ts.isNonNullExpression(parent)) continue;
    if (ts.isElementAccessExpression(parent)) return parent.argumentExpression === child;
    if (ts.isBinaryExpression(parent)) {
      if (isArithmeticOperator(parent.operatorToken.kind)) return !ts.isExpressionStatement(parent.parent);
      return false;
    }
    if (ts.isPropertyAssignment(parent) || ts.isShorthandPropertyAssignment(parent)) {
      if (ts.isIdentifier(parent.name) && SINK_PROPERTIES.has(parent.name.text)) return true;
      continue;
    }
    if (ts.isObjectLiteralExpression(parent) || ts.isArrayLiteralExpression(parent) || ts.isSpreadElement(parent))
      continue;
    if (ts.isCallExpression(parent)) {
      if (!parent.arguments.some((argument) => argument === child)) return false;
      const name = calleeName(parent) ?? '';
      return SINK_METHODS.has(name) || (ts.isPropertyAccessExpression(parent.expression) && QUERY_METHODS.test(name));
    }
    return false;
  }
  return false;
}

function isGuardOf(node: Node, name: string): boolean {
  const mentions = (expression: Node): boolean => {
    let found = false;
    forEachInScope(expression, (child) => {
      if (ts.isIdentifier(child) && child.text === name) found = true;
    });
    return found;
  };
  if (ts.isCallExpression(node)) {
    const text = ts.skipOuterExpressions(node.expression).getText();
    return (NUMBER_CHECKS.has(text) || CLAMP_CALL.test(text)) && node.arguments.some(mentions);
  }
  if (ts.isBinaryExpression(node)) {
    const kind = node.operatorToken.kind;
    const isAssignment = kind === ts.SyntaxKind.EqualsToken && ts.isIdentifier(node.left) && node.left.text === name;
    return isAssignment || (isComparisonOperator(kind) && (mentions(node.left) || mentions(node.right)));
  }
  // `if (!page) ...` rejects NaN as well as 0.
  return (
    ts.isPrefixUnaryExpression(node) &&
    node.operator === ts.SyntaxKind.ExclamationToken &&
    ts.isIdentifier(node.operand) &&
    node.operand.text === name
  );
}

function namedResultReachesSink(declaration: VariableDeclaration): boolean {
  const declaredName = declaration.name;
  if (!ts.isIdentifier(declaredName)) return false;
  const name = declaredName.text;
  const scope = functionBody(declaration);
  let firstSink: Node | undefined;
  forEachInScope(scope, (node: Node) => {
    const isUse = ts.isIdentifier(node) && node.text === name && node !== declaredName;
    if (isUse && node.pos > declaration.end && reachesSink(node) && (!firstSink || node.pos < firstSink.pos))
      firstSink = node;
  });
  if (!firstSink) return false;
  const sinkPosition = firstSink.pos;
  let guarded = false;
  forEachInScope(scope, (node: Node) => {
    if (!guarded && node.pos > declaration.end && node.pos < sinkPosition && isGuardOf(node, name)) guarded = true;
  });
  return !guarded;
}

function checkRequestNumber(node: CallExpression | PrefixUnaryExpression, context: PerformanceRuleContext): void {
  const input = parsedInput(node);
  if (!input) return;
  const handler = enclosingRequestHandler(node);
  if (!handler || !isRawRequestNumber(input, handler)) return;
  let outer: Node = node;
  while (ts.isParenthesizedExpression(outer.parent)) outer = outer.parent;
  const parent = outer.parent;
  // `Number(x) || 1` replaces NaN with the fallback.
  if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.BarBarToken) return;
  const declared = ts.isVariableDeclaration(parent) && parent.initializer === outer && ts.isIdentifier(parent.name);
  const unchecked = declared ? namedResultReachesSink(parent) : reachesSink(outer);
  if (!unchecked) return;
  context.report(node, NUMBER_RULE, NUMBER_MESSAGE);
}

export { checkRequestNumber };
