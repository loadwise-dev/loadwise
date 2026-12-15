// `ldap-filter-injection`: request-derived data reaches the filter slot of a resolved LDAP search
// call without RFC 4515 filter escaping or a filter builder.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { createdBy, initializerOf, methodName, reportTraced, sourceSuffix } from './shared.js';
import type { CallExpression, Expression, NewExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'ldap-filter-injection';
const ldapModules = new Set(['ldapts', 'ldapjs']);

function isLdapClientFactory(creation: CallExpression | NewExpression, context: SecurityRuleContext): boolean {
  const callee = ts.skipOuterExpressions(creation.expression);
  if (ts.isIdentifier(callee)) {
    const binding = importedFrom(callee, context.checker);
    if (!binding || !ldapModules.has(binding.module)) return false;
    return ts.isNewExpression(creation) ? binding.exported === 'Client' : binding.exported === 'createClient';
  }
  if (ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.expression)) {
    const binding = importedFrom(callee.expression, context.checker);
    if (!binding || !ldapModules.has(binding.module)) return false;
    if (binding.exported !== '*' && binding.exported !== 'default') return false;
    return ts.isNewExpression(creation) ? callee.name.text === 'Client' : callee.name.text === 'createClient';
  }
  return false;
}

function isLdapSearchCall(call: CallExpression, context: SecurityRuleContext): boolean {
  if (methodName(call) !== 'search') return false;
  const library = context.libraryCall(call);
  if (library?.module && ldapModules.has(library.module)) return true;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  return createdBy(callee.expression, (creation) => isLdapClientFactory(creation, context), context.checker);
}

function objectLiteralOf(
  expression: Expression | undefined,
  context: SecurityRuleContext,
  visited = new Set<Node>(),
): ObjectLiteralExpression | undefined {
  if (!expression) return;
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value) || visited.has(value)) return;
  visited.add(value);
  return objectLiteralOf(initializerOf(value, context.checker), context, visited);
}

// A later spread whose literal defines `filter` overrides earlier values. A spread that cannot be
// resolved to an object literal is skipped, so the earlier explicit filter is still reported.
// The memo keeps repeated spreads of the same layer from being re-walked exponentially.
function filterInLiteral(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  memo = new Map<ObjectLiteralExpression, Expression | undefined>(),
): Expression | undefined {
  // Mark this literal before descending so cyclic spreads cannot revisit it.
  memo.set(options, undefined);
  for (let index = options.properties.length - 1; index >= 0; index -= 1) {
    const property = options.properties[index];
    if (ts.isPropertyAssignment(property)) {
      const name =
        ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name) ? property.name.text : undefined;
      if (name === 'filter') return property.initializer;
    } else if (ts.isShorthandPropertyAssignment(property) && property.name.text === 'filter') {
      return property.name;
    } else if (ts.isSpreadAssignment(property)) {
      const spread = objectLiteralOf(property.expression, context);
      if (spread && !memo.has(spread)) memo.set(spread, filterInLiteral(spread, context, memo));
      const spreadFilter = spread && memo.get(spread);
      if (spreadFilter) return spreadFilter;
    }
  }
}

function filterExpressionOf(optionsArg: Expression | undefined, context: SecurityRuleContext): Expression | undefined {
  const options = objectLiteralOf(optionsArg, context);
  return options ? filterInLiteral(options, context) : optionsArg;
}

export function check(call: CallExpression, context: SecurityRuleContext): void {
  if (!isLdapSearchCall(call, context)) return;
  const filterExpr = filterExpressionOf(call.arguments[1], context);
  if (!filterExpr) return;
  const trace = context.taint.trace(filterExpr, 'ldap');
  if (!trace) return;
  reportTraced(
    context,
    filterExpr,
    ruleId,
    `LDAP search filter includes request data${sourceSuffix(trace)}, risking LDAP filter injection. Use a filter builder or RFC 4515 filter escaping.`,
    trace,
  );
}
