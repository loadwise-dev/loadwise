// The values of a redirect target that decide where it points. Request data later in the target, such as a path
// remainder or a query string after a value read from the database, cannot move the redirect to another site, so
// only request data in these positions confirms an open redirect.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { isThirdPartyControllable } from '../taint/sources.js';
import { strip } from './shared.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

// Text before a value that still leaves the value to name the host: nothing, a slash, or a scheme and slashes.
const hostOpenPrefix = /^(?:[a-z][a-z0-9+.-]*:)?\/{0,2}$/i;
const maximumConstHops = 8;

/** The parts of a template or `+` chain in order: literal text or an expression. */
function concatenatedParts(value: Expression): (string | Expression)[] | undefined {
  if (ts.isTemplateExpression(value)) {
    const parts: (string | Expression)[] = [value.head.text];
    for (const span of value.templateSpans) parts.push(span.expression, span.literal.text);
    return parts;
  }
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = strip(value.left);
    const right = strip(value.right);
    return [...(concatenatedParts(left) ?? [partOf(left)]), ...(concatenatedParts(right) ?? [partOf(right)])];
  }
}

function isComposite(value: Expression): boolean {
  return ts.isConditionalExpression(value) || concatenatedParts(value) !== undefined;
}

function partOf(value: Expression): string | Expression {
  return ts.isStringLiteralLike(value) ? value.text : value;
}

function hostLeads(target: Expression, checker: CheckerAdapter, hops = 0): Expression[] {
  const value = strip(target);
  if (hops < maximumConstHops && ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    // A const that is not built by concatenation or a condition is its own lead, traced as it is used.
    if (initializer && isComposite(strip(initializer))) return hostLeads(initializer, checker, hops + 1);
  }
  if (ts.isConditionalExpression(value))
    return [...hostLeads(value.whenTrue, checker, hops), ...hostLeads(value.whenFalse, checker, hops)];
  const parts = concatenatedParts(value);
  if (!parts) return [value];
  let prefix = '';
  for (const part of parts) {
    if (typeof part === 'string') {
      prefix += part;
      if (!hostOpenPrefix.test(prefix)) return [];
      continue;
    }
    return hostLeads(part, checker, hops);
  }
  return [];
}

/**
 * True when request data a link or cross-site form sets reaches a position that decides the redirect's site. The
 * caller has already found such data in the whole target, so a target that is its own lead qualifies.
 */
function requestDecidesTarget(target: Expression, context: SecurityRuleContext): boolean {
  const whole = strip(target);
  return hostLeads(target, context.checker).some((lead) => {
    if (lead === whole) return true;
    const trace = context.taint.trace(lead, 'url');
    return trace !== undefined && isThirdPartyControllable(trace);
  });
}

export { requestDecidesTarget };
