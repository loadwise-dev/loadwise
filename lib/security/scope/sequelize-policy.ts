// `sequelize-scope-unverified`: a static Sequelize model call on a model that `sequelizeScopes`
// protects must pin the configured attribute to the trusted authorization helper. A model with a
// `defaultScope`, or a call through `Model.scope(...)`, is trusted to carry the scope. Needs resolved
// sequelize types.
import { ts } from '../../shared/analysis/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { declaredInPackage, decoratorCall, decoratorsOf, stringValue } from '../../performance/schema/ts-helpers.js';
import {
  methodName,
  objectEntries,
  receiverOf,
  scopeMessage,
  resolvedDeclaration,
  scopedDocument,
  scopedFilter,
} from './object-filter.js';
import type { CallExpression, ClassDeclaration, Expression, Node } from 'typescript';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';
import type { FilterSyntax } from './object-filter.js';

const { plain } = scopeEvidence();
const ruleId = 'sequelize-scope-unverified';
const packages = ['sequelize', '@sequelize/core', 'sequelize-typescript'];

const optionCalls = new Set(['findAll', 'findOne', 'findAndCountAll', 'count', 'destroy', 'restore', 'findOrCreate']);
// `Model.max('total', { where })`: the options follow the attribute or values.
const secondOptionCalls = new Set(['max', 'min', 'sum', 'increment', 'decrement', 'update']);
const creates = new Set(['create', 'bulkCreate']);

// `[Op.and]` with `Op` imported from Sequelize.
function sequelizeOperator(name: Expression, checker: CheckerAdapter): string | undefined {
  const node = plain(name);
  if (!ts.isPropertyAccessExpression(node) || !ts.isIdentifier(node.expression)) return;
  const binding = checker.getSymbolAtLocation(node.expression)?.declarations?.[0];
  if (!binding || !ts.isImportSpecifier(binding) || (binding.propertyName ?? binding.name).text !== 'Op') return;
  const specifier = binding.parent.parent.parent.moduleSpecifier;
  if (ts.isStringLiteral(specifier) && packages.includes(specifier.text)) return '[Op.' + node.name.text + ']';
}

function sequelizeSyntax(field: string): FilterSyntax {
  return {
    fieldKeys: new Set([field]),
    and: '[Op.and]',
    or: '[Op.or]',
    equals: '[Op.eq]',
    computedKey: sequelizeOperator,
  };
}

interface ModelTarget {
  name: string;
  // The model declares or is called through a project scope, which this check trusts.
  scoped: boolean;
}

function definesDefaultScope(options: Expression | undefined, checker: CheckerAdapter): boolean {
  return Boolean(objectEntries(options, checker)?.has('defaultScope'));
}

// `Invoice.init(attributes, { defaultScope })` in the model's file, or `@DefaultScope(...)`.
function classHasDefaultScope(declaration: ClassDeclaration, checker: CheckerAdapter): boolean {
  if (decoratorsOf(declaration).some((decorator) => decoratorCall(decorator)?.name === 'DefaultScope')) return true;
  const name = declaration.name?.text;
  let found = false;
  const visit = (node: Node): void => {
    if (found) return;
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'init' &&
      ts.isIdentifier(node.expression.expression) &&
      node.expression.expression.text === name &&
      definesDefaultScope(node.arguments[1], checker)
    )
      found = true;
    else ts.forEachChild(node, visit);
  };
  visit(declaration.getSourceFile());
  return found;
}

function modelTarget(receiver: Expression, checker: CheckerAdapter): ModelTarget | undefined {
  const node = plain(receiver);
  // `Invoice.scope('tenant').findAll()` applies a project scope; `unscoped()` removes the default one.
  if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
    const step = node.expression.name.text;
    const inner =
      step === 'scope' || step === 'unscoped' ? modelTarget(node.expression.expression, checker) : undefined;
    // Sequelize also clears the default scope with scope() or scope(null).
    const scoped =
      step === 'scope' &&
      node.arguments.some((argument) => {
        const value = plain(argument);
        return (
          value.kind !== ts.SyntaxKind.NullKeyword &&
          !(ts.isIdentifier(value) && value.text === 'undefined') &&
          !(ts.isArrayLiteralExpression(value) && !value.elements.length)
        );
      });
    return inner && { name: inner.name, scoped };
  }
  if (!ts.isIdentifier(node)) return;
  const declaration = resolvedDeclaration(node, checker);
  if (declaration && ts.isClassDeclaration(declaration) && declaration.name)
    return { name: declaration.name.text, scoped: classHasDefaultScope(declaration, checker) };
  // `const Invoice = sequelize.define('Invoice', attributes, options)`.
  const initializer = declaration && ts.isVariableDeclaration(declaration) ? plain(declaration.initializer) : undefined;
  if (
    initializer &&
    ts.isCallExpression(initializer) &&
    ts.isPropertyAccessExpression(initializer.expression) &&
    initializer.expression.name.text === 'define'
  ) {
    const name = stringValue(initializer.arguments[0]);
    if (name) return { name, scoped: definesDefaultScope(initializer.arguments[2], checker) };
  }
}

function missingEvidence(
  operation: string,
  args: readonly Expression[],
  scope: ScopePolicy,
  context: SecurityRuleContext,
): string | undefined {
  const checker = context.checker;
  if (!context.strictNullChecks) return 'Enable strictNullChecks to verify the scope value.';
  if (operation === 'findByPk')
    return 'A primary key lookup does not prove the scope. Use findOne with the key and the scoped attribute.';
  if (creates.has(operation)) {
    const data = args[0] && plain(args[0]);
    const rows = operation === 'bulkCreate' && data && ts.isArrayLiteralExpression(data) ? data.elements : [data];
    const valid = operation === 'create' || (data && ts.isArrayLiteralExpression(data));
    if (!valid || !rows.length || !rows.every((row) => scopedDocument(row, scope, checker, true)))
      return 'Each created row needs the scoped attribute set by the configured authorization function.';
    return;
  }
  const options = objectEntries(secondOptionCalls.has(operation) ? args[1] : args[0], checker);
  if (!options) return 'Use explicit query options so the scope can be checked.';
  if (options.has('include')) return 'The query includes associations. Verify their scope separately.';
  if (!scopedFilter(options.get('where'), scope, checker, sequelizeSyntax(scope.field)))
    return 'Constrain where.' + scope.field + ' to the scalar returned by the configured authorization function.';
  const defaults = options.get('defaults');
  if (operation === 'findOrCreate' && defaults && !scopedDocument(defaults, scope, checker, false))
    return 'Verify the creation defaults preserve the authorized scope.';
  if (operation === 'update' && !scopedDocument(args[0], scope, checker, false))
    return 'Verify the update preserves the authorized scope with explicit values.';
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.sequelizeScopes;
  const operation = methodName(call);
  const receiver = receiverOf(call);
  if (!scopes || !operation || !receiver || ts.isOptionalChain(call)) return;
  if (!(
    optionCalls.has(operation) ||
    secondOptionCalls.has(operation) ||
    creates.has(operation) ||
    operation === 'findByPk'
  ))
    return;
  const access = call.expression;
  const name = ts.isPropertyAccessExpression(access) ? access.name : access;
  if (!declaredInPackage(name, context.checker, packages)) return;
  const model = modelTarget(receiver, context.checker);
  if (!model || model.scoped || !Object.hasOwn(scopes, model.name)) return;
  const detail = missingEvidence(operation, call.arguments, scopes[model.name], context);
  if (detail) context.report(name, ruleId, scopeMessage(model.name, detail));
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
