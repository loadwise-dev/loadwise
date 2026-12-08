// orm-cartesian-include for MikroORM and Objection. A MikroORM `populate` under the joined load
// strategy and an Objection `withGraphJoined` expression load every relation with SQL joins in one
// query, so two sibling collections multiply each other's rows. Only sibling collections count: a
// collection nested under another one repeats the parent columns but does not multiply. Relation
// cardinality comes from the entity metadata: MikroORM relation decorators and Objection
// `relationMappings`.
import { ts } from '../engine/compiler.js';
import { declaredInPackage, decoratorsOf, objectProperty, propertyName } from '../schema/ts-helpers.js';
import {
  classProperties,
  classSymbolOf,
  isMethodCall,
  relationTree,
  repositoryEntity,
  stringLiteralValue,
} from './cartesian-includes.js';
import type { RelationTree } from './cartesian-includes.js';
import { MIKRO_ORM_PACKAGES as MIKRO_ORM } from './mikro-orm-packages.js';
import type {
  Block,
  CallExpression,
  ClassLikeDeclaration,
  Expression,
  Node,
  ObjectLiteralExpression,
  PropertyDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { MethodCall } from '../types/method-call.js';

const RULE_ID = 'orm-cartesian-include';
const MIN_SIBLING_COLLECTIONS = 2;
const OBJECTION = ['objection'];
const MAX_OBJECTION_RELATION_TEXT_LENGTH = 4096;
// Where the options object sits for `em.<method>(Entity, ...)`; a repository call takes one
// argument fewer because the entity is the repository's.
const MIKRO_ORM_OPTIONS_INDEX = new Map([
  ['find', 2],
  ['findOne', 2],
  ['findOneOrFail', 2],
  ['findAndCount', 2],
  ['findAll', 1],
]);
const MIKRO_ORM_RELATIONS = new Set(['OneToMany', 'ManyToMany', 'ManyToOne', 'OneToOne']);
const MIKRO_ORM_COLLECTIONS = new Set(['OneToMany', 'ManyToMany']);
const JOINED_STRATEGY = 'joined';
const JOINED_MEMBER = 'JOINED';
const OBJECTION_COLLECTIONS = new Set(['HasManyRelation', 'ManyToManyRelation', 'BelongsToManyRelation']);
const OBJECTION_SINGLES = new Set(['BelongsToOneRelation', 'HasOneRelation', 'HasOneThroughRelation']);
// One token of an Objection relation expression: a name, or one of `.`, `,`, `[` and `]`.
const RELATION_TOKEN = /\s*([\w$]+|[.,[\]])\s*/y;
// Modifier lists (`pets(onlyDogs)`) and aliases (`children as kids`) do not change what is joined.
const RELATION_DECORATIONS = /\([^)]*\)|\s+as\s+[\w$]+/g;

const MIKRO_ORM_MESSAGE =
  "This query populates two collection relations with the joined strategy, so the SQL returns one row per combination of their items and the result grows as the product of the two sizes. Load the second collection in its own query (set `strategy: 'select-in'` or `'balanced'`).";
const OBJECTION_MESSAGE =
  'This `withGraphJoined` expression joins two collection relations in one SQL statement, so it returns one row per combination of their items and the result grows as the product of the two sizes. Load the second collection in its own query (use `withGraphFetched` for the collections).';

/** A relation of an entity class: whether it holds a list, and the class it points at. */
interface Relation {
  isCollection: boolean;
  targetSymbol: SymbolAdapter | undefined;
}

type RelationLookup = (classSymbol: SymbolAdapter | undefined, name: string) => Relation | undefined;

// True when two sibling branches at some level each load a collection.
function joinsSiblingCollections(
  classSymbol: SymbolAdapter | undefined,
  tree: RelationTree,
  lookup: RelationLookup,
): { hasCollection: boolean; multiplies: boolean } {
  let branches = 0;
  let multiplies = false;
  for (const [name, subtree] of Object.entries(tree)) {
    const relation = lookup(classSymbol, name);
    if (!relation) continue;
    const nested = joinsSiblingCollections(relation.targetSymbol, subtree, lookup);
    multiplies ||= nested.multiplies;
    if (relation.isCollection || nested.hasCollection) branches += 1;
  }
  return { hasCollection: branches > 0, multiplies: multiplies || branches >= MIN_SIBLING_COLLECTIONS };
}

function memberNamed(classSymbol: SymbolAdapter | undefined, name: string): PropertyDeclaration | undefined {
  return classProperties(classSymbol).find((member) => propertyName(member) === name);
}

// Keep traversal bounded and skip names reserved by plain-object relation trees.
const MAX_RELATION_DEPTH = 32;
function unsafeRelationKey(name: string): boolean {
  return name === 'prototype' || Object.hasOwn(Object.prototype, name);
}

// Reject unsupported paths before the shared tree builder runs.
function unsupportedPopulatePath(populate: Expression | undefined, depth = 0): boolean {
  const value = populate && ts.skipOuterExpressions(populate);
  if (!value) return false;
  if (ts.isArrayLiteralExpression(value)) {
    return value.elements.some((element) => {
      const path = stringLiteralValue(element);
      if (!path) return false;
      const segments = path.split('.');
      return depth + segments.length > MAX_RELATION_DEPTH || segments.some(unsafeRelationKey);
    });
  }
  if (!ts.isObjectLiteralExpression(value)) return false;
  return value.properties.some((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const name = propertyName(property);
    return Boolean(
      name &&
      (depth >= MAX_RELATION_DEPTH ||
        unsafeRelationKey(name) ||
        unsupportedPopulatePath(property.initializer, depth + 1)),
    );
  });
}

// --- MikroORM
// -------------------------------------------------------------------------------------------------

// `() => Post` -> the Post class.
function arrowTarget(factory: Expression | undefined, checker: CheckerAdapter): SymbolAdapter | undefined {
  const value = factory && ts.skipOuterExpressions(factory);
  const body = value && ts.isArrowFunction(value) ? value.body : undefined;
  return body && !ts.isBlock(body) ? classSymbolOf(body, checker) : undefined;
}

// A relation declared with `@OneToMany(() => Post, ...)` or `@OneToMany({ entity: () => Post })`.
// A relation that sets its own `strategy` is left alone, since that can override the query's.
function mikroOrmRelation(classSymbol: SymbolAdapter | undefined, name: string, checker: CheckerAdapter) {
  const member = memberNamed(classSymbol, name);
  for (const decorator of member ? decoratorsOf(member) : []) {
    const expression = decorator.expression;
    if (!ts.isCallExpression(expression) || !ts.isIdentifier(expression.expression)) continue;
    const kind = expression.expression.text;
    if (!MIKRO_ORM_RELATIONS.has(kind) || !declaredInPackage(expression.expression, checker, MIKRO_ORM)) continue;
    const options = expression.arguments.find((argument) => ts.isObjectLiteralExpression(argument));
    if (objectProperty(options, 'strategy')) return;
    const targetSymbol =
      arrowTarget(expression.arguments[0], checker) ?? arrowTarget(objectProperty(options, 'entity'), checker);
    return { isCollection: MIKRO_ORM_COLLECTIONS.has(kind), targetSymbol };
  }
}

// A spread or a repeated key could override the strategy, so only one plain `strategy` counts.
function usesJoinedStrategy(options: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  const strategies = options.properties.filter((property) => propertyName(property) === 'strategy');
  if (options.properties.some(ts.isSpreadAssignment) || strategies.length !== 1) return false;
  const strategy = objectProperty(options, 'strategy');
  if (!strategy) return false;
  if (stringLiteralValue(strategy) === JOINED_STRATEGY) return true;
  return (
    ts.isPropertyAccessExpression(strategy) &&
    strategy.name.text === JOINED_MEMBER &&
    declaredInPackage(strategy, checker, MIKRO_ORM)
  );
}

function checkMikroOrmPopulate(call: MethodCall, context: PerformanceRuleContext): void {
  const index = MIKRO_ORM_OPTIONS_INDEX.get(call.expression.name.text);
  if (index === undefined || !declaredInPackage(call.expression, context.checker, MIKRO_ORM)) return;
  const firstArgument = call.arguments[0];
  const entityArgument = firstArgument && classSymbolOf(firstArgument, context.checker);
  const entityClass = entityArgument ?? repositoryEntity(call.expression.expression, context.checker);
  const optionsArgument = call.arguments[entityArgument ? index : index - 1];
  const options = optionsArgument && ts.skipOuterExpressions(optionsArgument);
  if (
    !entityClass ||
    !options ||
    !ts.isObjectLiteralExpression(options) ||
    !usesJoinedStrategy(options, context.checker)
  )
    return;
  const populate = objectProperty(options, 'populate');
  if (unsupportedPopulatePath(populate)) return;
  const tree = relationTree(populate);
  const lookup: RelationLookup = (classSymbol, name) => mikroOrmRelation(classSymbol, name, context.checker);
  if (!joinsSiblingCollections(entityClass, tree, lookup).multiplies) return;
  context.report(call.expression.name, RULE_ID, MIKRO_ORM_MESSAGE);
}

// --- Objection
// ------------------------------------------------------------------------------------------------

// `'[pets, children.[pets, movies]]'` -> { pets: {}, children: { pets: {}, movies: {} } }; undefined
// for recursion (`^`) or text this small parser does not understand.
function parseRelationExpression(text: string): RelationTree | undefined {
  // Bound decoration matching before examining untrusted source text.
  if (text.length > MAX_OBJECTION_RELATION_TEXT_LENGTH) return;
  const source = text.replaceAll(RELATION_DECORATIONS, '');
  const tokens: string[] = [];
  RELATION_TOKEN.lastIndex = 0;
  while (RELATION_TOKEN.lastIndex < source.length) {
    const match = RELATION_TOKEN.exec(source);
    if (!match) return;
    tokens.push(match[1]);
  }
  let position = 0;
  // A comma-separated list of paths, each `name`, `name.path` or `name.[list]`.
  function list(into: RelationTree, closing: string | undefined, depth: number): boolean {
    for (;;) {
      if (!path(into, depth)) return false;
      const token = tokens[position++];
      if (token === closing) return true;
      if (token !== ',') return false;
    }
  }
  function path(into: RelationTree, depth: number): boolean {
    if (depth >= MAX_RELATION_DEPTH) return false;
    const token = tokens[position++];
    if (token === '[') return list(into, ']', depth + 1);
    if (!token || !/^[\w$]+$/.test(token) || unsafeRelationKey(token)) return false;
    const subtree = (into[token] ??= {});
    if (tokens[position] !== '.') return true;
    position += 1;
    return path(subtree, depth + 1);
  }
  const tree: RelationTree = {};
  return list(tree, undefined, 0) && position === tokens.length + 1 ? tree : undefined;
}

// `{ pets: true, children: { pets: true } }` -> the same tree.
function objectRelationTree(value: Expression, depth = 0): RelationTree | undefined {
  if (depth >= MAX_RELATION_DEPTH || !ts.isObjectLiteralExpression(value)) return;
  const tree: RelationTree = {};
  for (const property of value.properties) {
    const name = ts.isPropertyAssignment(property) ? propertyName(property) : undefined;
    if (!name || unsafeRelationKey(name) || !ts.isPropertyAssignment(property)) return;
    const nested = ts.skipOuterExpressions(property.initializer);
    if (nested.kind === ts.SyntaxKind.TrueKeyword) tree[name] = {};
    else {
      const subtree = objectRelationTree(nested, depth + 1);
      if (!subtree) return;
      tree[name] = subtree;
    }
  }
  return tree;
}

// The value a block returns when its last statement is its only return; a getter that returns from
// a branch could return other mappings.
function soleReturnValue(block: Block): Expression | undefined {
  const last = block.statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression) return;
  let returns = 0;
  (function visit(node: Node): void {
    if (ts.isReturnStatement(node)) returns += 1;
    if (!ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  })(block);
  return returns === 1 ? ts.skipOuterExpressions(last.expression) : undefined;
}

// The object literal of `static relationMappings = {...}`, `= () => ({...})` or a static getter.
function relationMappings(declaration: ClassLikeDeclaration): Expression | undefined {
  for (const member of declaration.members) {
    const isStatic =
      ts.canHaveModifiers(member) &&
      Boolean(ts.getModifiers(member)?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword));
    if (!isStatic || propertyName(member) !== 'relationMappings') continue;
    let value: Node | undefined;
    if (ts.isPropertyDeclaration(member)) value = member.initializer && ts.skipOuterExpressions(member.initializer);
    if (ts.isGetAccessorDeclaration(member)) value = member.body;
    if (value && ts.isArrowFunction(value)) value = value.body;
    if (value && ts.isBlock(value)) value = soleReturnValue(value);
    const literal = value && ts.isExpression(value) ? ts.skipOuterExpressions(value) : undefined;
    return literal && ts.isObjectLiteralExpression(literal) ? literal : undefined;
  }
}

// `pets: { relation: Model.HasManyRelation, modelClass: Animal }` in the model's own mappings.
function objectionRelation(classSymbol: SymbolAdapter | undefined, name: string, checker: CheckerAdapter) {
  for (const declaration of (classSymbol?.declarations ?? []).filter(ts.isClassLike)) {
    const mapping = objectProperty(relationMappings(declaration), name);
    const relation = objectProperty(mapping, 'relation');
    const kind = relation && ts.isPropertyAccessExpression(relation) ? relation.name : relation;
    if (!kind || !ts.isIdentifier(kind) || !declaredInPackage(kind, checker, OBJECTION)) continue;
    const isCollection = OBJECTION_COLLECTIONS.has(kind.text);
    if (!isCollection && !OBJECTION_SINGLES.has(kind.text)) continue;
    const modelClass = objectProperty(mapping, 'modelClass');
    const targetSymbol = modelClass && (classSymbolOf(modelClass, checker) ?? arrowTarget(modelClass, checker));
    return { isCollection, targetSymbol };
  }
}

// The model of `Person.query()` at the start of a builder chain.
function queryRootModel(receiver: Expression, checker: CheckerAdapter): SymbolAdapter | undefined {
  let current = ts.skipOuterExpressions(receiver);
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    const access = current.expression;
    if (access.name.text === 'query' && current.arguments.length === 0)
      return classSymbolOf(access.expression, checker);
    current = ts.skipOuterExpressions(access.expression);
  }
}

function checkObjectionGraph(call: MethodCall, context: PerformanceRuleContext): void {
  const expression = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!expression || !declaredInPackage(call.expression, context.checker, OBJECTION)) return;
  const text = stringLiteralValue(expression);
  const tree = text === undefined ? objectRelationTree(expression) : parseRelationExpression(text);
  const model = tree && queryRootModel(call.expression.expression, context.checker);
  if (!tree || !model) return;
  const lookup: RelationLookup = (classSymbol, name) => objectionRelation(classSymbol, name, context.checker);
  if (!joinsSiblingCollections(model, tree, lookup).multiplies) return;
  context.report(call.expression.name, RULE_ID, OBJECTION_MESSAGE);
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  if (!isMethodCall(call)) return;
  const method = call.expression.name.text;
  if (method === 'withGraphJoined') return checkObjectionGraph(call, context);
  if (MIKRO_ORM_OPTIONS_INDEX.has(method)) checkMikroOrmPopulate(call, context);
}

export { check };
