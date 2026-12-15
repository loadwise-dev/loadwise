// `typeorm-scope-unverified`: a Repository, EntityManager or select QueryBuilder call on an entity
// that `typeormScopes` protects must pin the configured property to the trusted authorization
// helper. Needs resolved typeorm types.
import { ts } from '../../shared/analysis/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { isTypeormPackage } from '../../performance/orm/orm-owners.js';
import { packageNameOf } from '../../shared/system/text-helpers.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { stringValue } from '../../performance/schema/ts-helpers.js';
import {
  chainedCalls,
  entityName,
  methodName,
  objectEntries,
  plainSyntax,
  receiverOf,
  scopeMessage,
  scopedDocument,
  scopedFilter,
} from './object-filter.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type {
  CheckerAdapter,
  ScopePolicy,
  SecurityRuleContext,
  SymbolAdapter,
  TypeAdapter,
} from '../../shared/types.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const { plain, trustedValue } = scopeEvidence();
const ruleId = 'typeorm-scope-unverified';

// Where each operation keeps its filter: `options` holds `{ where }`, `where` is the filter itself.
const optionReads = new Set(['find', 'findOne', 'findOneOrFail', 'findAndCount', 'count', 'exists']);
const whereReads = new Set(['findBy', 'findOneBy', 'findOneByOrFail', 'findAndCountBy', 'countBy', 'existsBy']);
const aggregates = new Set(['sum', 'average', 'minimum', 'maximum']);
const criteriaWrites = new Set(['delete', 'softDelete', 'restore', 'increment', 'decrement']);
const unfilteredWrites = new Set(['updateAll', 'deleteAll', 'clear']);
const executors = new Set([
  'getMany',
  'getOne',
  'getOneOrFail',
  'getManyAndCount',
  'getCount',
  'getExists',
  'getRawMany',
  'getRawOne',
  'getRawAndEntities',
  'stream',
]);
// QueryBuilder steps that neither widen the WHERE nor read another table.
const neutralSteps = new Set([
  'select',
  'addSelect',
  'andWhere',
  'setParameter',
  'setParameters',
  'orderBy',
  'addOrderBy',
  'skip',
  'take',
  'limit',
  'offset',
  'groupBy',
  'addGroupBy',
  'cache',
  'withDeleted',
]);

function inTypeorm(declaration: Node): boolean {
  const segments = normalizeSlashes(declaration.getSourceFile().fileName).split('/node_modules/');
  return segments.length > 1 && isTypeormPackage(packageNameOf(segments[segments.length - 1]));
}

// The TypeORM class that declares a method, such as `Repository` for `repo.find`.
function typeormOwner(symbol: SymbolAdapter | undefined): string | undefined {
  const declaration = symbol?.declarations?.[0];
  const owner = declaration?.parent;
  if (!owner || !(ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner)) || !owner.name) return;
  if (inTypeorm(declaration)) return owner.name.text;
}

// `Invoice` for a `Repository<Invoice>` or a class extending it.
function repositoryEntity(type: TypeAdapter, checker: CheckerAdapter, depth = 0): string | undefined {
  const symbol = type.getSymbol();
  const declarations = symbol?.declarations ?? [];
  if (!symbol || depth > 3) return;
  if (symbol.name === 'Repository' && declarations.length && declarations.every(inTypeorm))
    return checker.getTypeArguments(type)[0]?.getSymbol()?.name;
  if (!declarations.some((node) => ts.isClassDeclaration(node))) return;
  for (const base of checker.getBaseTypes(type)) {
    const entity = repositoryEntity(base, checker, depth + 1);
    if (entity) return entity;
  }
}

// Shapes TypeORM answers with related rows, which carry their own scope.
function relatedRows(options: ReadonlyMap<string, Expression>): boolean {
  return options.has('relations') || options.has('join');
}

function scopedWhere(where: Expression | undefined, scope: ScopePolicy, checker: CheckerAdapter): boolean {
  const node = where && plain(where);
  const syntax = plainSyntax(scope.field);
  // An array of where objects is an OR: every alternative must keep the scope.
  if (node && ts.isArrayLiteralExpression(node))
    return node.elements.length > 0 && node.elements.every((element) => scopedFilter(element, scope, checker, syntax));
  return scopedFilter(where, scope, checker, syntax);
}

function constrainWhere(scope: ScopePolicy): string {
  return 'Constrain where.' + scope.field + ' to the scalar returned by the configured authorization function.';
}

// `find({ where, relations })` and the other calls that take find options.
function optionsEvidence(options: Expression | undefined, scope: ScopePolicy, checker: CheckerAdapter) {
  const entries = objectEntries(options, checker);
  if (!entries) return 'Use explicit find options so the scope can be checked.';
  if (relatedRows(entries)) return 'The query loads relations. Verify their scope separately.';
  if (!scopedWhere(entries.get('where'), scope, checker)) return constrainWhere(scope);
}

function writeEvidence(operation: string, args: readonly Expression[], scope: ScopePolicy, checker: CheckerAdapter) {
  if (operation === 'insert') {
    const data = args[0] && plain(args[0]);
    const rows = data && ts.isArrayLiteralExpression(data) ? data.elements : [data];
    if (!rows.length || !rows.every((row) => scopedDocument(row, scope, checker, true)))
      return 'Each inserted row needs the scoped property set by the configured authorization function.';
    return;
  }
  if (!scopedWhere(args[0], scope, checker)) return constrainWhere(scope);
  if (!scopedDocument(args[1], scope, checker, false))
    return 'Verify the update preserves the authorized scope with explicit assignments.';
}

function missingEvidence(
  operation: string,
  args: readonly Expression[],
  scope: ScopePolicy,
  context: SecurityRuleContext,
): string | undefined {
  const checker = context.checker;
  if (!context.strictNullChecks) return 'Enable strictNullChecks to verify the scope value.';
  if (unfilteredWrites.has(operation)) return 'This operation affects every row. Filter it by the scoped property.';
  if (optionReads.has(operation)) return optionsEvidence(args[0], scope, checker);
  if (operation === 'update' || operation === 'insert') return writeEvidence(operation, args, scope, checker);
  // `findBy(where)` and `delete(criteria)` take the filter first; `sum(column, where)` second.
  const where = aggregates.has(operation) ? args[1] : args[0];
  if (!scopedWhere(where, scope, checker)) return constrainWhere(scope);
}

const knownOperations = new Set([
  ...optionReads,
  ...whereReads,
  ...aggregates,
  ...criteriaWrites,
  ...unfilteredWrites,
  'update',
  'insert',
]);

// QueryBuilder shares parameter names across clauses. Each later binding wins, including
// assignments from another condition whose SQL does not mention the scope.
function finalParameters(steps: ReturnType<typeof chainedCalls>, checker: CheckerAdapter) {
  const parameters = new Map<string, Expression>();
  for (const { name, call } of steps) {
    const [first, second] = call.arguments;
    if (name === 'setParameter') {
      const key = first && stringValue(first);
      if (key && second) parameters.set(key, second);
      else parameters.clear();
      continue;
    }
    if (name !== 'where' && name !== 'andWhere' && name !== 'setParameters') continue;
    const values = name === 'setParameters' ? first : second;
    if (!values) continue;
    const entries = objectEntries(values, checker);
    if (!entries) parameters.clear();
    else for (const [key, value] of entries) parameters.set(key, value);
  }
  return parameters;
}

// `alias.field = :name` with `{ name: requireOrg() }`: the one WHERE text this check can verify.
const parameterCondition = /^\s*(?:(\w+)\.)?(\w+)\s*=\s*:(\w+)\s*$/;

function verifiedCondition(
  step: CallExpression,
  alias: string | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  parameters: ReadonlyMap<string, Expression>,
) {
  const match = parameterCondition.exec(stringValue(step.arguments[0]) ?? '');
  if (!match || match[2] !== scope.field || (match[1] !== undefined && match[1] !== alias)) return false;
  const parameter = parameters.get(match[3]);
  return Boolean(parameter && trustedValue(parameter, scope, checker));
}

function checkQueryBuilder(
  root: CallExpression,
  alias: string | undefined,
  model: string,
  scope: ScopePolicy,
  context: SecurityRuleContext,
) {
  const steps = chainedCalls(root);
  const executed = steps.findIndex((step) => executors.has(step.name));
  if (executed < 0) return;
  const site = steps[executed].call.expression;
  const node = ts.isPropertyAccessExpression(site) ? site.name : site;
  if (!context.strictNullChecks) {
    context.report(node, ruleId, scopeMessage(model, 'Enable strictNullChecks to verify the scope value.'));
    return;
  }
  // A later where() replaces every earlier condition.
  const lastWhere = steps.slice(0, executed).findLastIndex((step) => step.name === 'where');
  const effective = steps.slice(Math.max(lastWhere, 0), executed);
  const parameters = finalParameters(steps.slice(0, executed), context.checker);
  const verified = effective.some(
    (step) =>
      ['where', 'andWhere'].includes(step.name) &&
      verifiedCondition(step.call, alias, scope, context.checker, parameters),
  );
  const opaque = steps.slice(0, executed).some((step) => step.name !== 'where' && !neutralSteps.has(step.name));
  if (verified && !opaque) return;
  context.report(
    node,
    ruleId,
    scopeMessage(
      model,
      'Constrain the WHERE with ' +
        (alias ? alias + '.' : '') +
        scope.field +
        ' = :parameter bound to the configured authorization function.',
    ),
    opaque || lastWhere >= 0
      ? 'Review the QueryBuilder conditions, joins and parameters for the configured scope.'
      : undefined,
  );
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const scopes = context.policy?.typeormScopes;
  const operation = methodName(call);
  const receiver = receiverOf(call);
  if (!scopes || !operation || !receiver || ts.isOptionalChain(call)) return;
  if (!knownOperations.has(operation) && operation !== 'createQueryBuilder') return;
  const access = call.expression;
  const name = ts.isPropertyAccessExpression(access) ? access.name : access;
  const owner = typeormOwner(context.checker.getSymbolAtLocation(name));
  let model: string | undefined;
  let args: readonly Expression[] = call.arguments;
  if (owner === 'Repository') model = repositoryEntity(context.checker.getTypeAtLocation(receiver), context.checker);
  else if (owner === 'EntityManager' || owner === 'DataSource') {
    model = entityName(call.arguments[0], context.checker);
    args = call.arguments.slice(1);
  }
  if (!model || !Object.hasOwn(scopes, model)) return;
  const scope = scopes[model];
  if (operation === 'createQueryBuilder') {
    // `manager.createQueryBuilder(Invoice, 'i')` names the alias after the entity.
    checkQueryBuilder(call, stringValue(args[0]), model, scope, context);
    return;
  }
  const detail = missingEvidence(operation, args, scope, context);
  if (detail) context.report(name, ruleId, scopeMessage(model, detail));
}

export const checks: SecurityCheckModule['checks'] = { CallExpression: [check] };
