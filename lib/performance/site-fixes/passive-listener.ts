import { calleeCall, mentionsIdentifier, ts } from './helpers.js';
import type { ArrowFunction, FunctionExpression, Node } from 'typescript';
import type { FixResult, SiteFixInput } from '../../shared/types.js';

const PASSIVE_CAPABLE_EVENTS = new Set(['wheel', 'touchmove', 'touchstart']);

// True when the handler can call preventDefault(), which a passive listener would silently ignore.
function mayPreventDefault(handler: Node): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      found ||= node.expression.name.text === 'preventDefault';
    }
    ts.forEachChild(node, visit);
  })(handler);
  return found;
}

// True when the handler hands its event to other code (an argument, an assignment, a return), which
// may call preventDefault() where this handler does not show it.
function passesEventOn(handler: ArrowFunction | FunctionExpression): boolean {
  // `arguments[0]` is the event in a function expression; an arrow's `arguments` belongs to the
  // enclosing function, not to the handler.
  if (ts.isFunctionExpression(handler) && mentionsIdentifier(handler.body, 'arguments')) return true;
  // A TypeScript `this` parameter only types the receiver, so the event is the next parameter.
  const eventParameter = handler.parameters.find(
    (parameter) => !ts.isIdentifier(parameter.name) || parameter.name.text !== 'this',
  );
  if (!eventParameter) return false;
  if (!ts.isIdentifier(eventParameter.name) || eventParameter.dotDotDotToken) return true;
  const eventName = eventParameter.name.text;
  let passed = false;
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node.text === eventName && node !== eventParameter.name) {
      const { parent } = node;
      passed ||= !(
        ts.isPropertyAccessExpression(parent) &&
        parent.expression === node &&
        parent.name.text !== 'returnValue' &&
        parent.name.text !== 'preventDefault'
      );
    }
    ts.forEachChild(node, visit);
  })(handler.body);
  return passed;
}

// Adds `{ passive: true }` to `addEventListener('wheel' | 'touchmove' | 'touchstart',
// inlineHandler)` when the handler visibly never calls preventDefault(); any other handler could
// depend on cancelling the event, so no edit is offered.
export function passiveListenerFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const call = calleeCall(node);
  if (!call || call.arguments.length !== 2) return;
  const [eventArg, handler] = call.arguments;
  if (!ts.isStringLiteralLike(eventArg) || !PASSIVE_CAPABLE_EVENTS.has(eventArg.text)) return;
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return;
  if (mayPreventDefault(handler) || passesEventOn(handler)) return;
  return {
    edits: [{ start: handler.end, end: handler.end, text: ', { passive: true }' }],
    note: 'Added `{ passive: true }` so the browser does not block scrolling waiting for preventDefault().',
  };
}
