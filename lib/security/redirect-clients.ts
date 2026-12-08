// ssrf-redirect-bypass for ky and superagent. ky passes fetch's `redirect` option through, so its calls are
// checked as fetch calls. superagent follows up to 5 redirects and has no options object; only a chained
// `.redirects(0)` turns them off.
import { ts } from '../performance/engine/compiler.js';
import { resolveImportedBinding, staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { chainedCalls, chainedName, describeTimeoutCall } from '../performance/request/http-client-timeouts.js';
import { isKyCall } from '../performance/request/ky-calls.js';
import type { CallExpression } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

// superagent sends the request when one of these consumes the chain.
const superagentConsumers = new Set(['then', 'catch', 'end', 'pipe']);
const fetchLike = { client: 'fetch', method: 'fetch' } as const;

// Reported only when the chain is sent where it is built, a later `.redirects(0)` being possible otherwise,
// and follows redirects: a literal budget above 0, or no `.redirects()` on a method other than HEAD, which
// superagent starts at 0.
function superagentFollowsRedirects(call: CallExpression): boolean {
  const { calls, outer } = chainedCalls(call);
  const sent =
    calls.some((chained) => superagentConsumers.has(chainedName(chained))) || ts.isAwaitExpression(outer.parent);
  if (!sent) return false;
  // A later `.redirects()` overrides an earlier one.
  const budget = calls.findLast((chained) => chainedName(chained) === 'redirects');
  if (!budget) return staticMemberName(unwrapExpression(call.expression)) !== 'head';
  const count = budget.arguments[0] && unwrapExpression(budget.arguments[0]);
  return !!count && ts.isNumericLiteral(count) && Number(count.text) > 0;
}

export function otherRedirectClient(call: CallExpression, context: SecurityRuleContext) {
  if (isKyCall(call, context.checker)) return fetchLike;
  const target = describeTimeoutCall(call, (identifier) => resolveImportedBinding(identifier, context.checker));
  if (target?.library === 'superagent' && superagentFollowsRedirects(call)) return fetchLike;
}
