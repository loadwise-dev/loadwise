// `https://${CONFIGURED_HOST}${requestPath}`: the scheme and host come from untainted values, and a
// request-derived value follows the host directly. Only a leading slash on that value keeps it out of
// the host, which this check does not prove, so the finding stays visible with a reason.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const schemePrefix = /^https?:\/\/$/i;

const configuredHostReason =
  'The host comes from configuration and the request-derived value directly follows it. Confirm that value always starts with `/`.';

function followsConfiguredHost(expression: Expression, context: SecurityRuleContext): boolean {
  let value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const initializer = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (!initializer || !ts.isVariableDeclaration(initializer) || !initializer.initializer) return false;
    if (!hasBitFlag(initializer.parent.flags, ts.NodeFlags.Const)) return false;
    value = unwrapExpression(initializer.initializer);
  }
  if (!ts.isTemplateExpression(value) || !schemePrefix.test(value.head.text)) return false;
  let hostConfigured = false;
  for (const span of value.templateSpans) {
    if (context.taint.trace(span.expression, 'url')) return hostConfigured;
    hostConfigured = true;
    // Literal text between the host and the request value could end the host.
    if (span.literal.text !== '') return false;
  }
  return false;
}

export { configuredHostReason, followsConfiguredHost };
