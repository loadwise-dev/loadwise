// ssrf-redirect-bypass for ky and superagent. ky passes fetch's `redirect` option through, so its calls are
// checked as fetch calls. superagent follows up to 5 redirects and has no options object; only a chained
// `.redirects(0)`, or one on the agent the request is made on, turns them off.
import { ts } from '../shared/analysis/compiler.js';
import { resolveImportedBinding, staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import {
  chainedCalls,
  chainedName,
  describeTimeoutCall,
  outermost,
} from '../performance/request/http-client-timeouts.js';
import { isKyCall } from '../performance/request/ky-calls.js';
import { literalCount, superagentAgentDefaults } from '../performance/request/superagent-agents.js';
import { referencesOf } from './auth-crypto/shared.js';
import type { CallExpression, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../shared/types.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';

// superagent sends the request when one of these consumes the chain.
const superagentConsumers = new Set(['then', 'catch', 'end', 'pipe']);
const fetchLike = { client: 'fetch', method: 'fetch' } as const;
const superagent = { client: 'superagent', method: 'request' } as const;

// `await request`, or `request.then(...)` and the other calls that send it.
function sends(use: Node): boolean {
  const value = outermost(use);
  if (ts.isAwaitExpression(value.parent)) return true;
  const access = value.parent;
  return (
    ts.isPropertyAccessExpression(access) &&
    superagentConsumers.has(access.name.text) &&
    ts.isCallExpression(access.parent) &&
    access.parent.expression === access
  );
}

// The async function a value is returned from, which resolves it and so sends the request.
function returnedFromAsync(outer: Node): boolean {
  const parent = outer.parent;
  const owner = ts.isReturnStatement(parent)
    ? ts.findAncestor(parent, ts.isFunctionLike)
    : ts.isArrowFunction(parent) && parent.body === outer
      ? parent
      : undefined;
  const modifiers = owner && 'modifiers' in owner ? owner.modifiers : undefined;
  return !!modifiers?.some(({ kind }) => kind === ts.SyntaxKind.AsyncKeyword);
}

// A `const` request whose every use sends it, so no later `.redirects(0)` can be added.
function sentLater(outer: Node, checker: CheckerAdapter): boolean {
  const holder = outer.parent;
  if (!ts.isVariableDeclaration(holder) || holder.initializer !== outer || !ts.isIdentifier(holder.name)) return false;
  if (!hasBitFlag(holder.parent.flags, ts.NodeFlags.Const)) return false;
  const uses = referencesOf(holder.name, holder.getSourceFile(), checker);
  return uses.length > 0 && uses.every(sends);
}

// Reported only when the request is sent where it is built, held, or returned from an async function,
// a later `.redirects(0)` being possible otherwise, and follows redirects: a budget other than a literal
// 0, or no `.redirects()` on a method other than HEAD, which superagent starts at 0.
function superagentFollowsRedirects(call: CallExpression, checker: CheckerAdapter): boolean {
  const { calls, outer } = chainedCalls(call);
  const sent =
    calls.some((chained) => superagentConsumers.has(chainedName(chained))) ||
    ts.isAwaitExpression(outer.parent) ||
    returnedFromAsync(outer) ||
    sentLater(outer, checker);
  if (!sent) return false;
  // A later `.redirects()` overrides an earlier one.
  const budget = calls.findLast((chained) => chainedName(chained) === 'redirects');
  if (!budget) return staticMemberName(unwrapExpression(call.expression)) !== 'head';
  const [count] = budget.arguments;
  return !!count && literalCount(count, checker) !== 0;
}

export function otherRedirectClient(call: CallExpression, context: SecurityRuleContext) {
  if (isKyCall(call, context.checker)) return fetchLike;
  const target = describeTimeoutCall(call, (identifier) => resolveImportedBinding(identifier, context.checker));
  if (target?.library !== 'superagent') return agentRedirectClient(call, context);
  if (superagentFollowsRedirects(call, context.checker)) return superagent;
}

// A request made on a superagent agent whose own defaults leave redirects on.
export function agentRedirectClient(call: CallExpression, context: Pick<SecurityRuleContext, 'checker'>) {
  const defaults = superagentAgentDefaults(call, context.checker);
  // Plugins or other modules can set defaults that are invisible at this request.
  if (!defaults || defaults.exported || defaults.methods.includes('use') || defaults.methods.includes('redirects'))
    return;
  if (superagentFollowsRedirects(call, context.checker)) return superagent;
}
