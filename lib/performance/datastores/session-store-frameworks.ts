// session-memory-store for framework session storages: Remix / React Router
// `createMemorySessionStorage()` and AdonisJS `defineConfig({ store: 'memory' })`.
import { ts } from '../engine/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import { createFileContext } from '../../security/file-context.js';
import type { CallExpression, Node } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'session-memory-store';
const REMIX_SESSION_MODULES = new Set(['@remix-run/node', '@remix-run/cloudflare', '@remix-run/deno', 'react-router']);
const ADONIS_SESSION = '@adonisjs/session';
// Demos and test setups pick the memory store behind an environment switch.
const ENVIRONMENT_SWITCH = /NODE_ENV|import\.meta\.env|\bis(?:Dev|Development|Test|Prod|Production)\b/;
const REMIX_MESSAGE =
  '`createMemorySessionStorage()` keeps sessions in process memory: they grow without bound, are lost on restart and are not shared across instances. Use cookie, file or database-backed session storage.';
const ADONIS_MESSAGE =
  "The active Adonis session store is `'memory'`, so sessions live in process memory: they are lost on restart and not shared across instances. Use the cookie, redis or database store.";

function importedCallee(call: CallExpression, context: PerformanceRuleContext) {
  return importedFrom(ts.skipOuterExpressions(call.expression), context.checker);
}

function isEnvironmentSwitched(node: Node): boolean {
  for (let parent = node.parent; parent; parent = parent.parent) {
    const condition = ts.isIfStatement(parent)
      ? parent.expression
      : ts.isConditionalExpression(parent)
        ? parent.condition
        : ts.isBinaryExpression(parent)
          ? parent.left
          : undefined;
    if (condition && ENVIRONMENT_SWITCH.test(condition.getText())) return true;
  }
  return false;
}

// `store: 'memory'` on the options of `defineConfig` from @adonisjs/session.
function adonisMemoryStore(call: CallExpression): Node | undefined {
  const options = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  const store = options.properties.find((property) => property.name?.getText() === 'store');
  if (!store || !ts.isPropertyAssignment(store)) return;
  const value = ts.skipOuterExpressions(store.initializer);
  return ts.isStringLiteralLike(value) && value.text === 'memory' ? store : undefined;
}

function checkFrameworkSessionStore(call: CallExpression, context: PerformanceRuleContext): void {
  const binding = importedCallee(call, context);
  if (!binding) return;
  const isRemix = REMIX_SESSION_MODULES.has(binding.module) && binding.exported === 'createMemorySessionStorage';
  const adonisStore =
    binding.module === ADONIS_SESSION && binding.exported === 'defineConfig' ? adonisMemoryStore(call) : undefined;
  if (!isRemix && !adonisStore) return;
  if (createFileContext(call.getSourceFile()).isTestSource || isEnvironmentSwitched(call)) return;
  if (isRemix) context.report(call.expression, RULE_ID, REMIX_MESSAGE);
  else if (adonisStore) context.report(adonisStore, RULE_ID, ADONIS_MESSAGE);
}

export { checkFrameworkSessionStore };
