// `mikro-orm-scope-unverified`: an EntityManager or EntityRepository call on an entity that
// `mikroOrmScopes` protects must pin the configured property to the trusted authorization helper. An
// entity's default `@Filter` can provide the same evidence unless the call overrides `filters`.
// Needs resolved @mikro-orm types.
import { ts } from '../../shared/analysis/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { decoratorCall, decoratorsOf } from '../../performance/schema/ts-helpers.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import {
  entityName,
  methodName,
  mongoSyntax,
  objectEntries,
  receiverOf,
  scopeMessage,
  resolvedDeclaration,
  scopedDocument,
  scopedFilter,
} from './object-filter.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ScopePolicy, SecurityRuleContext, TypeAdapter } from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain } = scopeEvidence();
const ruleId = 'mikro-orm-scope-unverified';
const managers = new Set(['EntityManager', 'SqlEntityManager']);
const repositories = new Set(['EntityRepository', 'SqlEntityRepository']);
// `em.find(Invoice, where, options)`; repositories drop the entity argument.
const whereCalls = new Set([
  'find',
  'findOne',
  'findOneOrFail',
  'findAndCount',
  'count',
  'nativeDelete',
  'nativeUpdate',
]);

function inMikroOrm(declaration: Node): boolean {
  return /\/node_modules\/@mikro-orm\//.test(normalizeSlashes(declaration.getSourceFile().fileName));
}

function ownerClass(name: Node, checker: CheckerAdapter): string | undefined {
  const declaration = resolvedDeclaration(name, checker);
  const owner = declaration?.parent;
  if (declaration && owner && ts.isClassDeclaration(owner) && owner.name && inMikroOrm(declaration))
    return owner.name.text;
}

// The `Invoice` class for an `EntityRepository<Invoice>` or a class extending it.
function repositoryEntity(type: TypeAdapter, checker: CheckerAdapter, depth = 0): Node | undefined {
  const symbol = type.getSymbol();
  const declarations = symbol?.declarations ?? [];
  if (!symbol || depth > 3) return;
  if (repositories.has(symbol.name) && declarations.length && declarations.every(inMikroOrm))
    return checker.getTypeArguments(type)[0]?.getSymbol()?.declarations?.find(ts.isClassDeclaration);
  if (!declarations.some((node) => ts.isClassDeclaration(node))) return;
  for (const base of checker.getBaseTypes(type)) {
    const entity = repositoryEntity(base, checker, depth + 1);
    if (entity) return entity;
  }
}

// `@Filter({ name, cond, default: true })` on the entity class.
function hasScopedDefaultFilter(declaration: Node | undefined, scope: ScopePolicy, checker: CheckerAdapter): boolean {
  if (!declaration || !ts.isClassDeclaration(declaration)) return false;
  return decoratorsOf(declaration).some((decorator) => {
    const call = decoratorCall(decorator);
    const options = call?.name === 'Filter' ? objectEntries(call.args[0], checker) : undefined;
    if (options?.get('default')?.kind !== ts.SyntaxKind.TrueKeyword) return false;
    const condition = plain(options.get('cond'));
    if (!condition) return false;
    const predicate = ts.isArrowFunction(condition) ? condition.body : condition;
    return !ts.isBlock(predicate) && scopedFilter(predicate, scope, checker, mongoSyntax(scope.field));
  });
}

function optionsOf(operation: string, args: readonly Expression[], checker: CheckerAdapter) {
  const index = operation === 'findAll' ? 0 : operation === 'nativeUpdate' ? 2 : 1;
  return args[index] ? objectEntries(args[index], checker) : new Map<string, Expression>();
}

function missingEvidence(
  operation: string,
  args: readonly Expression[],
  scope: ScopePolicy,
  checker: CheckerAdapter,
): string | undefined {
  const where = operation === 'findAll' ? objectEntries(args[0], checker)?.get('where') : args[0];
  if (optionsOf(operation, args, checker)?.has('populate'))
    return 'The query populates relations. Verify their scope separately.';
  const filter = where && plain(where);
  if (filter && !ts.isObjectLiteralExpression(filter))
    return 'A primary key lookup does not prove the scope. Filter by the key and ' + scope.field + '.';
  if (!scopedFilter(where, scope, checker, mongoSyntax(scope.field)))
    return (
      'Constrain the filter on ' + scope.field + ' to the scalar returned by the configured authorization function.'
    );
  if (operation === 'nativeUpdate' && !scopedDocument(args[1], scope, checker, false))
    return 'Verify the update preserves the authorized scope with explicit values.';
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.mikroOrmScopes;
  const operation = methodName(call);
  const receiver = receiverOf(call);
  if (!scopes || !operation || !receiver || ts.isOptionalChain(call)) return;
  if (!whereCalls.has(operation) && operation !== 'findAll') return;
  const checker = context.checker;
  const access = call.expression;
  const site = ts.isPropertyAccessExpression(access) ? access.name : access;
  const owner = ownerClass(site, checker);
  let model: string | undefined;
  let entity: Node | undefined;
  let args: readonly Expression[] = call.arguments;
  if (owner && managers.has(owner)) {
    model = entityName(call.arguments[0], checker);
    const target = plain(call.arguments[0]);
    entity = target && ts.isIdentifier(target) ? resolvedDeclaration(target, checker) : undefined;
    args = call.arguments.slice(1);
  } else if (owner && repositories.has(owner)) {
    entity = repositoryEntity(checker.getTypeAtLocation(receiver), checker);
    model = entity && ts.isClassDeclaration(entity) ? entity.name?.text : undefined;
  }
  if (!model || !Object.hasOwn(scopes, model)) return;
  if (
    hasScopedDefaultFilter(entity, scopes[model], checker) &&
    optionsOf(operation, args, checker)?.has('filters') === false
  )
    return;
  const detail = context.strictNullChecks
    ? missingEvidence(operation, args, scopes[model], checker)
    : 'Enable strictNullChecks to verify the scope value.';
  if (detail) context.report(site, ruleId, scopeMessage(model, detail));
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
