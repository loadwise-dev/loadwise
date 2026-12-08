// Scope evidence shared by the object-filter policies (TypeORM, Sequelize, MikroORM, Mongoose,
// MongoDB and Knex): a filter object proves the scope when one of its top-level keys pins the
// configured field to the trusted helper, because every one of those libraries ANDs top-level keys.
import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { outermostExpression } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ScopePolicy } from '../../shared/types.js';

const { plain, trustedValue } = scopeEvidence();

interface FilterSyntax {
  // Keys that name the scoped field, such as `organizationId` or `invoice.organization_id`.
  readonly fieldKeys: ReadonlySet<string>;
  // `$and`/`$or` (MongoDB, MikroORM) or `[Op.and]`/`[Op.or]` (Sequelize).
  readonly and?: string;
  readonly or?: string;
  // `$eq` or `[Op.eq]`: `{ organizationId: { $eq: requireOrg() } }`.
  readonly equals?: string;
  // The spelling of an accepted computed key, such as `[Op.and]`; any other computed key is opaque.
  readonly computedKey?: (name: Expression, checker: CheckerAdapter) => string | undefined;
}

// The top-level keys of an object literal. A spread, method or unknown computed key may override the
// scoped field, so the object is opaque.
function objectEntries(
  expression: Expression | undefined,
  checker: CheckerAdapter,
  syntax?: FilterSyntax,
): Map<string, Expression> | undefined {
  const node = expression && plain(expression);
  if (!node || !ts.isObjectLiteralExpression(node)) return;
  const entries = new Map<string, Expression>();
  for (const property of node.properties) {
    let key: string | undefined;
    let value: Expression | undefined;
    if (ts.isShorthandPropertyAssignment(property)) {
      key = property.name.text;
      value = property.name;
    } else if (ts.isPropertyAssignment(property)) {
      const name = property.name;
      value = property.initializer;
      if (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name))
        key = name.text;
      else if (ts.isComputedPropertyName(name)) key = syntax?.computedKey?.(name.expression, checker);
    }
    if (key === undefined || value === undefined || key === '__proto__' || entries.has(key)) return;
    entries.set(key, value);
  }
  return entries;
}

function trustedEquality(value: Expression, scope: ScopePolicy, checker: CheckerAdapter, syntax: FilterSyntax) {
  if (trustedValue(value, scope, checker)) return true;
  const operator = syntax.equals && objectEntries(value, checker, syntax);
  const equals = operator && operator.size === 1 ? operator.get(syntax.equals ?? '') : undefined;
  return equals !== undefined && trustedValue(equals, scope, checker);
}

// Any verified conjunct narrows every result; every alternative of a disjunction must narrow it.
function scopedFilter(
  expression: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  syntax: FilterSyntax,
): boolean {
  const entries = objectEntries(expression, checker, syntax);
  if (!entries) return false;
  for (const key of syntax.fieldKeys) {
    const value = entries.get(key);
    if (value && trustedEquality(value, scope, checker, syntax)) return true;
  }
  const conjunction = syntax.and ? plain(entries.get(syntax.and)) : undefined;
  if (
    conjunction &&
    ts.isArrayLiteralExpression(conjunction) &&
    conjunction.elements.some((element) => scopedFilter(element, scope, checker, syntax))
  )
    return true;
  const alternatives = syntax.or ? plain(entries.get(syntax.or)) : undefined;
  return Boolean(
    alternatives &&
    ts.isArrayLiteralExpression(alternatives) &&
    alternatives.elements.length &&
    alternatives.elements.every((element) => scopedFilter(element, scope, checker, syntax)),
  );
}

// TypeORM and Knex-style plain keys: the field, or the field qualified by a table or alias.
function plainSyntax(field: string, qualifiers: readonly string[] = []): FilterSyntax {
  return { fieldKeys: new Set([field, ...qualifiers.map((qualifier) => qualifier + '.' + field)]) };
}

// `$and`, `$or` and `$eq`, as MongoDB, Mongoose and MikroORM spell them.
function mongoSyntax(field: string): FilterSyntax {
  return { fieldKeys: new Set([field]), and: '$and', or: '$or', equals: '$eq' };
}

// A write document keeps the scope when it does not touch the scoped field, or sets it to the trusted
// helper. `creating` requires the field. Spreads and computed keys are opaque.
function scopedDocument(
  expression: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  creating: boolean,
): boolean {
  const entries = objectEntries(expression, checker);
  if (!entries) return false;
  const value = entries.get(scope.field);
  if (value === undefined) return !creating;
  return trustedValue(value, scope, checker);
}

// A MongoDB update document: operator objects such as `$set` must keep the scope, and `$rename`
// may not move another field onto it. A pipeline update or a bare replacement field is opaque unless
// `bareFieldsAreSet` (Mongoose casts bare keys into `$set`).
function scopedMongoUpdate(
  expression: Expression | undefined,
  scope: ScopePolicy,
  checker: CheckerAdapter,
  bareFieldsAreSet: boolean,
): boolean {
  const entries = objectEntries(expression, checker);
  if (!entries) return false;
  const bare = new Map<string, Expression>();
  for (const [key, value] of entries) {
    if (!key.startsWith('$')) {
      if (!bareFieldsAreSet) return false;
      bare.set(key, value);
      continue;
    }
    const fields = objectEntries(value, checker);
    if (!fields) return false;
    // Every rename target must be a literal other than the scoped field.
    if (
      key === '$rename' &&
      [...fields.values()].some((target) => [undefined, scope.field].includes(stringText(target)))
    )
      return false;
    const scoped = fields.get(scope.field);
    // `$setOnInsert` writes only when an upsert inserts, so a trusted value there keeps the scope.
    const assigns = key === '$set' || key === '$setOnInsert';
    if (scoped && !(assigns && trustedValue(scoped, scope, checker))) return false;
  }
  const scoped = bare.get(scope.field);
  return !scoped || trustedValue(scoped, scope, checker);
}

function stringText(node: Expression): string | undefined {
  const value = plain(node);
  if (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value)) return value.text;
}

// The method a call invokes, `find` in `repo.find()` or `repo['find']()`.
function methodName(call: CallExpression): string | undefined {
  const access = call.expression;
  if (ts.isPropertyAccessExpression(access)) return access.name.text;
  if (ts.isElementAccessExpression(access) && ts.isStringLiteralLike(access.argumentExpression))
    return access.argumentExpression.text;
}

// `repo.find(...)` -> `repo`.
function receiverOf(call: CallExpression): Expression | undefined {
  const access = call.expression;
  if (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) return access.expression;
}

// The calls chained after `call`, such as `.populate().lean()` after `Model.find()`.
function chainedCalls(call: CallExpression, throughWrappers = false): { name: string; call: CallExpression }[] {
  const chained: { name: string; call: CallExpression }[] = [];
  let current: Node = throughWrappers ? outermostExpression(call) : call;
  while (
    (ts.isPropertyAccessExpression(current.parent) ||
      (throughWrappers && ts.isElementAccessExpression(current.parent))) &&
    current.parent.expression === current
  ) {
    const access = current.parent;
    if (!ts.isCallExpression(access.parent) || access.parent.expression !== access) break;
    chained.push({ name: methodName(access.parent) ?? '', call: access.parent });
    current = throughWrappers ? outermostExpression(access.parent) : access.parent;
  }
  return chained;
}

// The symbol a name refers to, through import aliases.
function resolvedDeclaration(node: Node, checker: CheckerAdapter): Node | undefined {
  let symbol = checker.getSymbolAtLocation(node);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

// The name of a class passed as an entity target, `Invoice` in `em.find(Invoice, ...)`, or a string
// entity name.
function entityName(target: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const node = target && plain(target);
  if (!node) return;
  if (ts.isStringLiteral(node)) return node.text;
  if (!ts.isIdentifier(node)) return;
  const declaration = resolvedDeclaration(node, checker);
  if (declaration && ts.isClassDeclaration(declaration) && declaration.name) return declaration.name.text;
}

// `Invoice scope policy: <what is missing>`, the message every object-filter policy reports.
function scopeMessage(model: string, detail: string): string {
  return model + ' scope policy: ' + detail;
}

export {
  chainedCalls,
  entityName,
  methodName,
  mongoSyntax,
  objectEntries,
  plainSyntax,
  receiverOf,
  resolvedDeclaration,
  scopedDocument,
  scopedFilter,
  scopeMessage,
  scopedMongoUpdate,
};
export type { FilterSyntax };
