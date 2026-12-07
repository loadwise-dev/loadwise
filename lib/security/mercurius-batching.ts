// graphql-batching-unbounded for Mercurius: `app.register(mercurius, { allowBatchedQueries: true })`
// with no query depth, validation-rule limit, persisted-query allowlist or cost plugin.
import { ts } from '../performance/engine/compiler.js';
import { importedFrom } from './bindings.js';
import type { CallExpression, Expression, ObjectLiteralExpression, SourceFile } from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';

const RULE_ID = 'graphql-batching-unbounded';
const MERCURIUS = 'mercurius';
const LIMIT_TEXT = /(?:depth|complexity|cost)/i;
const MESSAGE =
  'Mercurius accepts batched queries without a `queryDepth`, a depth or cost validation rule, or a persisted-query allowlist, so one request can carry any number of expensive queries.';

function propertyValue(options: ObjectLiteralExpression, name: string) {
  for (const property of options.properties) {
    if (property.name?.getText() !== name) continue;
    return ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : property;
  }
}

function isTrue(options: ObjectLiteralExpression, name: string): boolean {
  return propertyValue(options, name)?.kind === ts.SyntaxKind.TrueKeyword;
}

// A depth or cost limit set on the options, or any import that names one (graphql-depth-limit,
// graphql-query-complexity, a cost plugin registered next to Mercurius).
function hasLimit(options: ObjectLiteralExpression, sourceFile: SourceFile): boolean {
  if (propertyValue(options, 'queryDepth') || isTrue(options, 'onlyPersisted')) return true;
  const rules = propertyValue(options, 'validationRules');
  if (rules && LIMIT_TEXT.test(rules.getText())) return true;
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      LIMIT_TEXT.test(statement.moduleSpecifier.text),
  );
}

// `mercurius` imported or required, or `require('mercurius')` inline.
function isMercurius(plugin: Expression, context: SecurityRuleContext): boolean {
  const value = ts.skipOuterExpressions(plugin);
  if (ts.isCallExpression(value) && ts.isIdentifier(value.expression) && value.expression.text === 'require') {
    const [specifier] = value.arguments;
    return specifier !== undefined && ts.isStringLiteralLike(specifier) && specifier.text === MERCURIUS;
  }
  return importedFrom(value, context.checker)?.module === MERCURIUS;
}

function checkMercuriusBatching(call: CallExpression, context: SecurityRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'register') return;
  const [plugin, optionsArgument] = call.arguments;
  if (!plugin || !optionsArgument || !isMercurius(plugin, context)) return;
  const options = ts.skipOuterExpressions(optionsArgument);
  if (!ts.isObjectLiteralExpression(options) || options.properties.some(ts.isSpreadAssignment)) return;
  if (!isTrue(options, 'allowBatchedQueries') || hasLimit(options, context.sourceFile)) return;
  context.report(call, RULE_ID, MESSAGE);
}

export { checkMercuriusBatching };
