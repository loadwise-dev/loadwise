// graphql-batching-unbounded for Mercurius: `app.register(mercurius, { allowBatchedQueries: true })`
// with no query depth, depth or cost validation rule, or persisted-query allowlist.
import { ts } from '../performance/engine/compiler.js';
import { singleUseConstValue } from '../performance/request/phase5-ast.js';
import {
  constInitializer,
  effectiveProperty,
  resolveImportedBinding,
  resolveRequiredModule,
  staticFalsy,
  staticNullish,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

const RULE_ID = 'graphql-batching-unbounded';
const MERCURIUS = 'mercurius';
const LIMIT_TEXT = /(?:depth|complexity|cost)/i;
const MESSAGE =
  'Mercurius accepts batched queries without a `queryDepth`, a depth or cost validation rule, or a persisted-query allowlist, so one request can carry any number of expensive queries.';

function propertyValue(options: ObjectLiteralExpression, name: string): Expression | 'unknown' | undefined {
  const property = effectiveProperty(options, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return property;
  if (ts.isPropertyAssignment(property)) return unwrapExpression(property.initializer);
  return ts.isShorthandPropertyAssignment(property) ? property.name : 'unknown';
}

// A depth limit, persisted queries only, or validation rules that name a depth, complexity or cost
// rule. Leave unreadable limits and rules alone.
function hasLimit(options: ObjectLiteralExpression, context: SecurityRuleContext): boolean {
  const depth = propertyValue(options, 'queryDepth');
  if (depth === 'unknown' || (depth !== undefined && !staticNullish(depth, context.checker))) return true;
  const persisted = propertyValue(options, 'onlyPersisted');
  if (persisted === 'unknown' || (persisted !== undefined && !staticFalsy(persisted, context.checker))) return true;
  const rules = propertyValue(options, 'validationRules');
  if (rules === 'unknown') return true;
  if (rules === undefined || staticNullish(rules, context.checker)) return false;
  const array = singleUseConstValue(rules, context.checker);
  if (!array || !ts.isArrayLiteralExpression(array)) return true;
  // For a stored array, an opaque entry could be a prebuilt limit rule.
  const storedArray = array !== rules;
  return array.elements.some(
    (element) =>
      ts.isSpreadElement(element) ||
      (storedArray && !ts.isFunctionLike(unwrapExpression(element))) ||
      LIMIT_TEXT.test(element.getText()) ||
      usesLimitImport(element, context),
  );
}

// A rule imported from a depth, complexity or cost package under any local name:
// `import limit from 'graphql-depth-limit'` then `const guard = limit(5); validationRules: [guard]`.
function usesLimitImport(rules: Node, context: SecurityRuleContext): boolean {
  const seen = new Set<Node>();
  function visit(node: Node): boolean | undefined {
    if (seen.has(node)) return;
    seen.add(node);
    if (ts.isIdentifier(node)) {
      const binding = resolveImportedBinding(node, context.checker);
      if (binding && LIMIT_TEXT.test(binding.module)) return true;
      const initializer = constInitializer(node, context.checker);
      if (initializer && visit(initializer)) return true;
    }
    return ts.forEachChild(node, visit);
  }
  return visit(rules) === true;
}

// `mercurius` imported or required, or `require('mercurius')` inline.
function isMercurius(plugin: Expression, context: SecurityRuleContext): boolean {
  const value = unwrapExpression(plugin);
  const binding = resolveImportedBinding(value, context.checker) ?? resolveRequiredModule(value, context.checker);
  return binding?.module === MERCURIUS;
}

function checkMercuriusBatching(call: CallExpression, context: SecurityRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'register') return;
  const [plugin, optionsArgument] = call.arguments;
  if (!plugin || !optionsArgument || !isMercurius(plugin, context)) return;
  const options = singleUseConstValue(optionsArgument, context.checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (
    options.properties.some(
      (property) => ts.isGetAccessorDeclaration(property) || staticPropertyName(property.name) === '__proto__',
    )
  )
    return;
  const batching = propertyValue(options, 'allowBatchedQueries');
  if (!batching || batching === 'unknown' || batching.kind !== ts.SyntaxKind.TrueKeyword || hasLimit(options, context))
    return;
  context.report(call, RULE_ID, MESSAGE);
}

export { checkMercuriusBatching };
