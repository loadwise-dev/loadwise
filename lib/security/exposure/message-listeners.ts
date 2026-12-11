// The postmessage-missing-origin-check report shared by every window message listener form, and
// the Angular `@HostListener('window:message', [...])` form.
import { assessMessageMethod } from './message-effects.js';
import { hostMessageListener } from './framework-sinks.js';
import { developmentMessageRouteReason } from './development-message-route.js';
import type { CallExpression, Node } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const LISTENER_MESSAGE =
  'This `message` listener reads `event.data` without checking `event.origin` or `event.source`, so any window or iframe can send it spoofed messages. Compare `event.origin` with the expected origin before using the data.';

function reportMessageListener(node: Node, context: SecurityRuleContext, finding: { advisory?: string } | undefined) {
  if (finding)
    context.report(
      node,
      'postmessage-missing-origin-check',
      LISTENER_MESSAGE,
      finding.advisory ?? developmentMessageRouteReason(node, context),
    );
}

function checkHostMessageListener(call: CallExpression, context: SecurityRuleContext) {
  const listener = hostMessageListener(call, context.checker);
  if (!listener) return;
  const finding =
    listener.kind === 'data-only' ? {} : assessMessageMethod(listener.handler, context.checker, listener.eventIndex);
  reportMessageListener(call, context, finding);
}

export { checkHostMessageListener, reportMessageListener };
