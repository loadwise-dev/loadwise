// open-redirect targets of SvelteKit, h3/Nitro, Next's `permanentRedirect` and AdonisJS's redirect
// builder.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import { strip, isResponseReceiver } from './shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

// Imported redirect functions and the position of their target argument.
const redirectExports: Record<string, Record<string, number>> = {
  '@sveltejs/kit': { redirect: 1 },
  'next/navigation': { permanentRedirect: 0 },
  // `sendRedirect(event, url)` on h3 1.x and Nitro; `redirect(url)` on h3 2.x.
  h3: { sendRedirect: 1, redirect: 0 },
  nitropack: { sendRedirect: 1 },
  'nitropack/runtime': { sendRedirect: 1 },
};
// AdonisJS `Redirect` builder methods that return the builder.
const adonisBuilderMethods = new Set(['withQs', 'clearQs', 'status']);

function importedRedirectTarget(callee: Expression, call: CallExpression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(callee)) return;
  const binding = importedFrom(callee, context.checker);
  const position = binding && redirectExports[binding.module]?.[binding.exported ?? callee.text];
  return position === undefined ? undefined : call.arguments[position];
}

// `response.redirect().toPath(url)` and `response.redirect().withQs().toPath(url)`.
function adonisPathTarget(callee: Expression, call: CallExpression) {
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'toPath') return;
  let builder = strip(callee.expression);
  while (
    ts.isCallExpression(builder) &&
    ts.isPropertyAccessExpression(builder.expression) &&
    adonisBuilderMethods.has(builder.expression.name.text)
  )
    builder = strip(builder.expression.expression);
  const isRedirectBuilder =
    ts.isCallExpression(builder) &&
    builder.arguments.length === 0 &&
    ts.isPropertyAccessExpression(builder.expression) &&
    builder.expression.name.text === 'redirect' &&
    isResponseReceiver(builder.expression.expression);
  return isRedirectBuilder ? call.arguments[0] : undefined;
}

function frameworkRedirectTarget(call: CallExpression, context: SecurityRuleContext): Expression | undefined {
  const callee = strip(call.expression);
  return importedRedirectTarget(callee, call, context) ?? adonisPathTarget(callee, call);
}

export { frameworkRedirectTarget };
