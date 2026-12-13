// `xpath-injection`: request data concatenated into the expression text of the `xpath` package, which
// lets a caller rewrite the predicate (`' or '1'='1`) and read other nodes of the document.
import { ts } from '../../shared/analysis/compiler.js';
import { calledExport, initializerOf, methodName, reportTraced, sourceSuffix } from './shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'xpath-injection';
// Exports of `xpath` whose first argument is an XPath expression.
const expressionFunctions = new Set(['select', 'select1', 'evaluate', 'parse']);

// `xpath.parse(text).select({ node, variables })` runs an already parsed expression; `parse` was
// the sink. The parsed expression may be stored first: `const query = xpath.parse(text);`.
function isParsedExpression(receiver: Expression, context: SecurityRuleContext): boolean {
  const bare = ts.skipOuterExpressions(receiver);
  const value = ts.isIdentifier(bare) ? initializerOf(bare, context.checker) : bare;
  if (!value || !ts.isCallExpression(value)) return false;
  const callee = ts.skipOuterExpressions(value.expression);
  return (ts.isIdentifier(callee) ? callee.text : methodName(value)) === 'parse';
}

export function check(call: CallExpression, context: SecurityRuleContext): void {
  const [expression] = call.arguments;
  if (!expression || ts.isStringLiteralLike(expression) || ts.isSpreadElement(expression)) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !expressionFunctions.has(callee.name.text)) return;
  if (ts.isPropertyAccessExpression(callee) && isParsedExpression(callee.expression, context)) return;
  const library = context.libraryCall(call);
  const name = calledExport(library);
  if (library?.module !== 'xpath' || name === undefined || !expressionFunctions.has(name)) return;
  const trace = context.taint.trace(expression, 'xpath');
  if (!trace) return;
  reportTraced(
    context,
    expression,
    ruleId,
    `XPath expression includes request data${sourceSuffix(trace)}, risking XPath injection. Pass the value as an XPath variable or match it against an allowlist.`,
    trace,
  );
}
