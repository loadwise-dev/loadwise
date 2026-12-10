// reflected-xss-response: request data interpolated into an HTML string that is sent back
// unescaped.
import { ts } from '../../performance/engine/compiler.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { unwrap, chainRootName, methodName } from './literals.js';
import { reportTraced } from './report.js';
import { expressResponseType } from './response-content-type.js';
import type { BinaryExpression, CallExpression, Expression, ParameterDeclaration } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, TaintParameterModel, Trace } from '../../shared/types.js';

const ruleId = 'reflected-xss-response';
const message = '`<source>` is placed into an HTML response without escaping. Escape it or return JSON.';
const contextualReason = 'Confirm the response is served as HTML and the value reaches it without HTML escaping.';
const responseNames = new Set(['res', 'response', 'reply']);

interface StringParts {
  values: Expression[];
  hasMarkup: boolean;
}

function constStringInitializer(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  const seen = new Set<Expression>();
  let current = unwrap(expression);
  while (ts.isIdentifier(current) && !seen.has(current)) {
    seen.add(current);
    const next = constInitializer(current, checker);
    if (!next) return;
    current = unwrap(next);
  }
  return ts.isStringLiteralLike(current) ||
    ts.isTemplateExpression(current) ||
    (ts.isBinaryExpression(current) && current.operatorToken.kind === ts.SyntaxKind.PlusToken)
    ? current
    : undefined;
}

// The parts of a string built by a template or `+`, and whether any literal part opens a tag.
function stringParts(
  expression: Expression,
  checker: CheckerAdapter,
  parts?: StringParts,
  seen = new Set<Expression>(),
): StringParts {
  const collected: StringParts = parts ?? { values: [], hasMarkup: false };
  const node = unwrap(expression);
  if (seen.has(node)) {
    collected.values.push(node);
    return collected;
  }
  seen.add(node);
  if (ts.isTemplateExpression(node)) {
    collected.hasMarkup ||=
      node.head.text.includes('<') || node.templateSpans.some((span) => span.literal.text.includes('<'));
    node.templateSpans.forEach((span) => stringParts(span.expression, checker, collected, seen));
  } else if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    stringParts(node.left, checker, collected, seen);
    stringParts(node.right, checker, collected, seen);
  } else if (ts.isStringLiteralLike(node)) collected.hasMarkup ||= node.text.includes('<');
  else if (ts.isIdentifier(node)) {
    const resolved = constStringInitializer(node, checker);
    if (resolved) stringParts(resolved, checker, collected, seen);
    else collected.values.push(node);
  } else collected.values.push(node);
  return collected;
}

function directRequestValue(value: Expression, response: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const request = response.parent.parameters[0];
  if (!request || !ts.isIdentifier(request.name)) return false;
  let current = unwrap(value);
  const seen = new Set<Expression>();
  while (!seen.has(current)) {
    seen.add(current);
    if (ts.isPropertyAccessExpression(current)) current = unwrap(current.expression);
    else if (ts.isElementAccessExpression(current) && ts.isStringLiteralLike(current.argumentExpression)) {
      current = unwrap(current.expression);
    } else if (ts.isIdentifier(current)) {
      if (checker.getSymbolAtLocation(current)?.valueDeclaration === request) return true;
      const initializer = constInitializer(current, checker);
      if (!initializer) return false;
      current = unwrap(initializer);
    } else return false;
  }
  return false;
}

// Only a known HTML response supplies `isDirect`. A framework can still opt into contextual
// findings for bare text when the adapter or framework version determines its media type.
interface HtmlResponse {
  isDirect?: (value: Expression, traced: Trace) => boolean;
  markupOptional?: boolean;
  parameterModel?: TaintParameterModel;
}

function checkBody(body: Expression, context: SecurityRuleContext, html?: HtmlResponse, allowContextual = true) {
  const parts = stringParts(body, context.checker);
  if (!parts.hasMarkup && !html?.markupOptional) return;
  let contextual;
  for (const value of parts.values) {
    const traced = context.taint.trace(value, 'html', html?.parameterModel);
    if (!traced) continue;
    if (html?.isDirect?.(value, traced))
      return reportTraced(context, value, ruleId, message.replace('<source>', traced.label), traced);
    if (allowContextual) contextual ??= { value, traced };
  }
  if (contextual)
    reportTraced(
      context,
      contextual.value,
      ruleId,
      message.replace('<source>', contextual.traced.label),
      contextual.traced,
      contextualReason,
    );
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  const body = call.arguments[0];
  if (!body || (method !== 'send' && method !== 'end')) return;
  const response = expressResponseType(call, context);
  if (response?.noBody || response?.type === 'non-html' || (method === 'end' && response?.type !== 'html')) return;
  if (!response && !responseNames.has(chainRootName(call.expression) ?? '')) return;
  const htmlResponse = response?.type === 'html' ? response.parameter : undefined;
  const html = htmlResponse
    ? {
        isDirect: (value: Expression, traced: Trace) =>
          traced.hops === 0 && directRequestValue(value, htmlResponse, context.checker),
      }
    : undefined;
  checkBody(body, context, html, method === 'send');
}

// `ctx.body = '<p>' + ctx.query.name`
function checkAssignment(node: BinaryExpression, context: SecurityRuleContext) {
  if (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = unwrap(node.left);
  if (ts.isPropertyAccessExpression(target) && target.name.text === 'body' && chainRootName(target) === 'ctx')
    checkBody(node.right, context);
}

export { checkCall, checkAssignment, checkBody };
