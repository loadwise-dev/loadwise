// session-memory-store for framework session storages: Remix / React Router
// `createMemorySessionStorage()` and AdonisJS `defineConfig({ store: 'memory' })`.
import { ts } from '../../shared/analysis/compiler.js';
import { createFileContext } from '../../security/file-context.js';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  singleUseConstValue,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'session-memory-store';
const MAX_ALIAS_DEPTH = 8;
const REMIX_SESSION_MODULES = new Set(['@remix-run/node', '@remix-run/cloudflare', '@remix-run/deno', 'react-router']);
const ADONIS_SESSION = '@adonisjs/session';
// Flags whose truth says the process is not production, or is production.
const NON_PRODUCTION_FLAGS = /^(?:isDev|isDevelopment|isTest|isLocal|DEV)$/;
const PRODUCTION_FLAGS = /^(?:isProd|isProduction|PROD)$/;
const ENVIRONMENT_NAME = /(?:NODE_ENV|MODE)$/;
const REMIX_MESSAGE =
  '`createMemorySessionStorage()` keeps sessions in process memory: they grow without bound, are lost on restart and are not shared across instances. Use cookie, file or database-backed session storage.';
const ADONIS_MESSAGE =
  "The active Adonis session store is `'memory'`, so sessions live in process memory: they are lost on restart and not shared across instances. Use the cookie, redis or database store.";

// `a && b` holds only when both hold, so one side that says which environment it is decides, unless
// the sides disagree. `a || b` says something only when both sides say the same.
function logicalMeansNonProduction(
  left: boolean | undefined,
  right: boolean | undefined,
  conjunction: boolean,
): boolean | undefined {
  if (!conjunction) return left === right ? left : undefined;
  if (left === undefined) return right;
  if (right === undefined) return left;
  return left === right ? left : undefined;
}

// True when the condition holding means a non-production process, false when it means production,
// undefined when it says neither.
function meansNonProduction(condition: Expression): boolean | undefined {
  const expression = ts.skipOuterExpressions(condition);
  if (ts.isPrefixUnaryExpression(expression) && expression.operator === ts.SyntaxKind.ExclamationToken) {
    const inner = meansNonProduction(expression.operand);
    return inner === undefined ? undefined : !inner;
  }
  if (ts.isIdentifier(expression) || ts.isPropertyAccessExpression(expression)) {
    const name = ts.isIdentifier(expression) ? expression.text : expression.name.text;
    if (NON_PRODUCTION_FLAGS.test(name)) return true;
    return PRODUCTION_FLAGS.test(name) ? false : undefined;
  }
  if (!ts.isBinaryExpression(expression)) return;
  const operator = expression.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken || operator === ts.SyntaxKind.BarBarToken) {
    return logicalMeansNonProduction(
      meansNonProduction(expression.left),
      meansNonProduction(expression.right),
      operator === ts.SyntaxKind.AmpersandAmpersandToken,
    );
  }
  const equality = operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken;
  const inequality =
    operator === ts.SyntaxKind.ExclamationEqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsToken;
  if (!equality && !inequality) return;
  const [environment, literal] = ts.isStringLiteralLike(expression.right)
    ? [expression.left, expression.right]
    : [expression.right, expression.left];
  if (!ts.isStringLiteralLike(literal) || !ENVIRONMENT_NAME.test(environment.getText())) return;
  const equalsNonProduction = literal.text !== 'production';
  return equality ? equalsNonProduction : !equalsNonProduction;
}

// Only on the non-production branch of an environment check: the then-branch of `NODE_ENV ===
// 'test'`, the else-branch of `NODE_ENV === 'production'`, or the right side of `isDev && ...`.
function isNonProductionBranch(node: Node): boolean {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) || ts.isConditionalExpression(parent)) {
      const [condition, whenTrue, whenFalse] = ts.isIfStatement(parent)
        ? [parent.expression, parent.thenStatement, parent.elseStatement]
        : [parent.condition, parent.whenTrue, parent.whenFalse];
      const nonProduction = meansNonProduction(condition);
      if ((child === whenTrue && nonProduction === true) || (child === whenFalse && nonProduction === false))
        return true;
    } else if (ts.isBinaryExpression(parent) && child === parent.right) {
      const operator = parent.operatorToken.kind;
      const nonProduction = meansNonProduction(parent.left);
      if (operator === ts.SyntaxKind.AmpersandAmpersandToken && nonProduction === true) return true;
      if (operator === ts.SyntaxKind.BarBarToken && nonProduction === false) return true;
    }
  }
  return false;
}

// `store: 'memory'` on the options of `defineConfig` from @adonisjs/session. A const alias of the
// string names the same store, because a const binding cannot change after it is read.
function adonisStoreValue(expression: Expression, context: PerformanceRuleContext): Expression {
  let value = unwrapExpression(expression);
  for (let depth = 0; depth < MAX_ALIAS_DEPTH && ts.isIdentifier(value); depth++) {
    const initializer = constInitializer(value, context.checker);
    if (!initializer) break;
    value = initializer;
  }
  return value;
}

function adonisMemoryStore(call: CallExpression, context: PerformanceRuleContext): Node | undefined {
  const argument = call.arguments[0];
  const options = argument && singleUseConstValue(argument, context.checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (options.properties.some(ts.isGetAccessorDeclaration)) return;
  const store = effectiveProperty(options, 'store', {
    guardSpreadGetters: true,
    resolveSpread: (expression) => singleUseConstValue(expression, context.checker),
  });
  if (!store || store === 'unknown' || !ts.isPropertyAssignment(store)) return;
  const value = adonisStoreValue(store.initializer, context);
  return ts.isStringLiteralLike(value) && value.text === 'memory' ? store : undefined;
}

function checkFrameworkSessionStore(call: CallExpression, context: PerformanceRuleContext): void {
  const binding = importedMember(call.expression, context.checker);
  if (!binding) return;
  const isRemix = REMIX_SESSION_MODULES.has(binding.module) && binding.exported === 'createMemorySessionStorage';
  const adonisStore =
    binding.module === ADONIS_SESSION && binding.exported === 'defineConfig'
      ? adonisMemoryStore(call, context)
      : undefined;
  if (!isRemix && !adonisStore) return;
  if (createFileContext(call.getSourceFile()).isTestSource || isNonProductionBranch(call)) return;
  if (isRemix) context.report(call.expression, RULE_ID, REMIX_MESSAGE);
  else if (adonisStore) context.report(adonisStore, RULE_ID, ADONIS_MESSAGE);
}

export { checkFrameworkSessionStore };
