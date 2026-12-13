// retry-without-backoff for superagent's own `.retry(count)`, which resends a failed request at once:
// superagent has no retry delay option.
import { ts } from '../../shared/analysis/compiler.js';
import { resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { describeTimeoutCall } from '../request/http-client-timeouts.js';
import { literalCount, superagentAgentDefaults } from '../request/superagent-agents.js';
import type { CallExpression, Expression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

// `.retry()` and `.retry(true)` retry once; `.retry(0)` and a count the rule cannot read stay quiet.
function retriesAtLeastOnce(call: CallExpression, context: PerformanceRuleContext): boolean {
  const count = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (!count) return true;
  if (count.kind === ts.SyntaxKind.TrueKeyword) return true;
  return (literalCount(count, context.checker) ?? 0) > 0;
}

// Whether the chain under `.retry()` starts at a superagent request such as `superagent.get(url)`,
// made directly or on an agent from `superagent.agent()`.
function startsAtSuperagent(receiver: Expression, context: PerformanceRuleContext): boolean {
  let current = unwrapExpression(receiver);
  while (ts.isCallExpression(current)) {
    const target = describeTimeoutCall(current, (identifier) => resolveImportedBinding(identifier, context.checker));
    if (target) return target.library === 'superagent';
    if (superagentAgentDefaults(current, context.checker)) return true;
    const callee = unwrapExpression(current.expression);
    if (!ts.isPropertyAccessExpression(callee)) return false;
    current = unwrapExpression(callee.expression);
  }
  return false;
}

export function checkSuperagentRetry(node: CallExpression, context: PerformanceRuleContext): void {
  const callee = unwrapExpression(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'retry' || !retriesAtLeastOnce(node, context))
    return;
  if (!startsAtSuperagent(callee.expression, context)) return;
  context.report(
    callee.name,
    'retry-without-backoff',
    "superagent's `.retry()` resends a failed request immediately, with no wait between attempts, so a struggling server is hit again at full speed. Drop `.retry()` and retry in a loop that waits with exponential backoff and jitter (for example `delay = base * 2 ** attempt + random jitter`).",
  );
}
