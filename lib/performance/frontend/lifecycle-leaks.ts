// The resources a component lifecycle hook can start and must release: timers, global listeners,
// sockets, observers and endless subscriptions. Shared by the React, Vue, Angular, Svelte, Solid and
// Lit cleanup rules.
import { ts } from '../../shared/analysis/compiler.js';
import { calleeName, isBrowserGlobal, isGlobalEventTarget } from './frontend-helpers.js';
import { isTimerGlobal } from './lifecycle-frameworks.js';
import { unmanagedSubscription } from './rxjs-subscriptions.js';
import type { NewExpression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const DEFINITE_LEAK_CONSTRUCTORS = new Set(['WebSocket', 'EventSource']);
const OBSERVER_CONSTRUCTORS = new Set(['ResizeObserver', 'IntersectionObserver', 'MutationObserver']);

const SUBSCRIBE_MAY_COMPLETE_REASON =
  'The source may complete on its own (route params, single-emission or finite observables); dismiss if it does.';
const OBSERVER_REASON =
  'An observer attached to an element the component owns is collected with that element; it leaks when attached to document-level targets.';

interface Leak {
  label: string;
  release: string;
  reason?: string;
}

function leakOfConstructor(node: NewExpression, checker: CheckerAdapter): Leak | undefined {
  if (!ts.isIdentifier(node.expression) || !isBrowserGlobal(node.expression, checker)) return;
  const name = node.expression.text;
  if (DEFINITE_LEAK_CONSTRUCTORS.has(name)) return { label: `new ${name}()`, release: 'close' };
  if (OBSERVER_CONSTRUCTORS.has(name))
    return { label: `new ${name}()`, release: 'disconnect', reason: OBSERVER_REASON };
}

function leakOfNode(node: Node, checker: CheckerAdapter): Leak | undefined {
  if (ts.isNewExpression(node)) return leakOfConstructor(node, checker);
  if (!ts.isCallExpression(node)) return;
  const name = calleeName(node);
  if (name === 'setInterval' && isTimerGlobal(node.expression, checker))
    return { label: 'setInterval()', release: 'clearInterval' };
  const callee = ts.skipOuterExpressions(node.expression);
  if (
    name === 'addEventListener' &&
    ts.isPropertyAccessExpression(callee) &&
    isGlobalEventTarget(callee.expression, checker)
  ) {
    return { label: 'addEventListener()', release: 'removeEventListener' };
  }
  const kind = unmanagedSubscription(node, checker);
  if (kind)
    return {
      label: 'subscribe()',
      release: 'unsubscribe',
      reason: kind === 'unknown' ? SUBSCRIBE_MAY_COMPLETE_REASON : undefined,
    };
}

export { SUBSCRIBE_MAY_COMPLETE_REASON, leakOfNode, type Leak };
