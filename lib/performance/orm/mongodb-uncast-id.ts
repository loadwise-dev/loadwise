// The driver does not cast string operands to ObjectId. Infer the collection's ID type before
// checking its filters so that collections using string IDs stay quiet.
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../engine/compiler.js';
import { identifiersByName } from '../request/phase5-ast.js';
import { declaredTypeOf, packageOf, propertyName, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { isObjectIdExpression } from './mongoose-patterns.js';
import type { CallExpression, Expression, Identifier, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE = 'mongodb-uncast-id';
const MONGODB_PACKAGES = ['mongodb'];
const OBJECT_ID_PACKAGES = new Set(['mongodb', 'bson']);
const LOGICAL_OPERATORS = ['$and', '$or', '$nor'];
const MAX_COLLECTION_ALIAS_DEPTH = 8;
// Collection methods whose first argument is a filter.
const FILTER_METHODS = new Set([
  'countDocuments',
  'deleteMany',
  'deleteOne',
  'find',
  'findOne',
  'findOneAndDelete',
  'findOneAndReplace',
  'findOneAndUpdate',
  'replaceOne',
  'updateMany',
  'updateOne',
]);
const objectIdCollections = new WeakMap<SourceFile, Set<string>>();

function localConstDeclaration(name: Identifier, checker: CheckerAdapter) {
  const symbol = resolvedSymbol(name, checker);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !isConstDeclaration(declaration)) return;
  return declaration.getSourceFile().fileName === name.getSourceFile().fileName ? declaration : undefined;
}

// A const binding does not freeze a filter or pipeline. Follow its literal only if the
// local binding is read once, so it cannot be passed or aliased before the query uses it.
function filterLiteral(expression: Expression, checker: CheckerAdapter): Expression {
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(value)) return value;
  const declaration = localConstDeclaration(value, checker);
  if (!declaration?.initializer) return value;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isObjectLiteralExpression(initializer) && !ts.isArrayLiteralExpression(initializer)) return value;

  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement)) return value;
  const scope = statement.parent;
  if (
    !ts.isBlock(scope) &&
    (!ts.isSourceFile(scope) ||
      !ts.isExternalModule(scope) ||
      ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword))
  )
    return value;

  const references = identifiersByName(scope).get(value.text) ?? [];
  const shared = references.some((reference) => {
    if (reference === value || reference === declaration.name) return false;
    const symbol = ts.isShorthandPropertyAssignment(reference.parent)
      ? checker.getShorthandAssignmentValueSymbol(reference.parent)
      : resolvedSymbol(reference, checker);
    return (symbol?.valueDeclaration ?? symbol?.declarations?.[0]) === declaration;
  });
  return shared ? value : initializer;
}

// Later spreads or computed keys can replace an earlier filter property. Only use the value the
// object is known to supply.
function effectiveFilterValue(filter: ObjectLiteralExpression, key: string): Expression | undefined {
  const property = effectiveProperty(filter, key, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  if (ts.isPropertyAssignment(property)) return property.initializer;
}

function filterObject(
  expression: Expression | undefined,
  checker: CheckerAdapter,
): ObjectLiteralExpression | undefined {
  if (!expression) return;
  const value = filterLiteral(expression, checker);
  return ts.isObjectLiteralExpression(value) ? value : undefined;
}

// The objects an `_id` can sit in: the filter argument, or each `$match` of an aggregate pipeline.
function filtersOf(call: CallExpression, method: string, checker: CheckerAdapter): ObjectLiteralExpression[] {
  if (method !== 'aggregate' && method !== 'insertOne' && !FILTER_METHODS.has(method)) return [];
  const first = call.arguments[0] && filterLiteral(call.arguments[0], checker);
  if (!first) return [];
  if (method !== 'aggregate') return ts.isObjectLiteralExpression(first) ? [first] : [];
  if (!ts.isArrayLiteralExpression(first)) return [];

  const filters: ObjectLiteralExpression[] = [];
  for (const element of first.elements) {
    const stage = filterObject(element, checker);
    const match = stage && filterObject(effectiveFilterValue(stage, '$match'), checker);
    if (match) filters.push(match);
  }
  return filters;
}

function logicalFilters(expression: Expression | undefined, checker: CheckerAdapter): ObjectLiteralExpression[] {
  if (!expression) return [];
  const branches = filterLiteral(expression, checker);
  if (!ts.isArrayLiteralExpression(branches)) return [];
  return branches.elements.map((branch) => filterObject(branch, checker)).filter((branch) => branch !== undefined);
}

function idValues(call: CallExpression, method: string, checker: CheckerAdapter): Expression[] {
  const filters = filtersOf(call, method, checker);
  const values: Expression[] = [];
  for (let index = 0; index < filters.length; index++) {
    const filter = filters[index];
    const value = effectiveFilterValue(filter, '_id');
    if (value) values.push(value);
    if (method === 'insertOne') continue;
    for (const operator of LOGICAL_OPERATORS) {
      const expression = effectiveFilterValue(filter, operator);
      for (const nested of logicalFilters(expression, checker)) filters.push(nested);
    }
  }
  return values;
}

// A name stands for its declaration, so same-named bindings in other scopes stay apart; any other
// expression is keyed by its text.
function bindingKey(expression: Expression, checker: CheckerAdapter): string {
  const symbol = ts.isIdentifier(expression) ? resolvedSymbol(expression, checker) : undefined;
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (declaration) return `binding:${declaration.getSourceFile().fileName}:${declaration.pos}`;
  return 'text:' + expression.getText();
}

function constOrigin(expression: Expression, checker: CheckerAdapter) {
  let value = ts.skipOuterExpressions(expression);
  let binding = value;
  for (let depth = 0; depth < MAX_COLLECTION_ALIAS_DEPTH && ts.isIdentifier(value); depth++) {
    const declaration = localConstDeclaration(value, checker);
    if (!declaration) break;
    binding = value;
    if (!declaration.initializer) break;
    value = ts.skipOuterExpressions(declaration.initializer);
  }
  return { binding, value };
}

// A direct collection factory is identified by its database binding and collection name.
// For other factories, use the original const binding so two independent calls stay distinct.
function collectionKey(receiver: Expression, checker: CheckerAdapter): string {
  const { binding, value } = constOrigin(receiver, checker);
  if (ts.isCallExpression(value) && ts.isPropertyAccessExpression(value.expression)) {
    const name = value.expression.name.text === 'collection' ? stringValue(value.arguments[0]) : undefined;
    if (name !== undefined) {
      const database = constOrigin(value.expression.expression, checker).binding;
      return `collection:${bindingKey(database, checker)}:${name}`;
    }
  }
  return bindingKey(binding, checker);
}

function containsObjectId(node: Node): boolean {
  return (
    isObjectIdExpression(node) || (ts.forEachChild(node, (child) => containsObjectId(child) || undefined) ?? false)
  );
}

// The collections that some `_id` filter or inserted document in the file builds with ObjectId.
function collectionsWithObjectIds(sourceFile: SourceFile, checker: CheckerAdapter): Set<string> {
  const known = objectIdCollections.get(sourceFile);
  if (known) return known;
  const keys = new Set<string>();
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const ids = idValues(node, node.expression.name.text, checker);
      if (ids.some(containsObjectId)) keys.add(collectionKey(node.expression.expression, checker));
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  objectIdCollections.set(sourceFile, keys);
  return keys;
}

// `Collection<{ _id: ObjectId }>`: the schema type argument declares an ObjectId `_id`.
function schemaDeclaresObjectId(receiver: Expression, checker: CheckerAdapter): boolean {
  const [schema] = checker.getTypeArguments(checker.getTypeAtLocation(receiver));
  const declaration = schema && checker.getPropertyOfType(schema, '_id')?.valueDeclaration;
  const typeNode = declaration && declaredTypeOf(declaration);
  if (!typeNode) return false;
  const symbol = checker.getTypeAtLocation(typeNode).getSymbol();
  return (
    symbol?.name === 'ObjectId' &&
    (symbol.declarations?.some((declaration) => OBJECT_ID_PACKAGES.has(packageOf(declaration) ?? '')) ?? false)
  );
}

// A string-typed variable or expression; literals are left alone since a collection can hold a few
// documents with fixed string ids.
function isStringVariable(value: Expression, checker: CheckerAdapter): boolean {
  const inner = ts.skipOuterExpressions(value);
  if (ts.isStringLiteralLike(inner) || ts.isTemplateExpression(inner) || isObjectIdExpression(inner)) return false;
  return Boolean(checker.getTypeAtLocation(inner).flags & ts.TypeFlags.String);
}

// A mutable or readonly string array, such as the operand of `{ $in: ids }`.
function isStringArrayVariable(value: Expression, checker: CheckerAdapter): boolean {
  const inner = ts.skipOuterExpressions(value);
  if (ts.isArrayLiteralExpression(inner)) return false;
  const type = checker.getTypeAtLocation(inner);
  if (!checker.isArrayType(type)) return false;
  const [element] = checker.getTypeArguments(type);
  return Boolean(element && element.flags & ts.TypeFlags.String);
}

interface UncastOperand {
  value: Expression;
  exclusion?: '$ne' | '$nin';
}

// The string operands an `_id` value compares against: the value itself, `$eq`/`$ne` operands, and
// `$in`/`$nin` elements or `string[]` operands.
function uncastOperands(value: Expression, checker: CheckerAdapter): UncastOperand[] {
  const inner = ts.skipOuterExpressions(value);
  if (!ts.isObjectLiteralExpression(inner)) return isStringVariable(value, checker) ? [{ value }] : [];
  return inner.properties.flatMap((property): UncastOperand[] => {
    const operator = propertyName(property);
    if (!ts.isPropertyAssignment(property)) return [];
    const operand = property.initializer;
    if (operator === '$eq' || operator === '$ne')
      return isStringVariable(operand, checker)
        ? [{ value: operand, exclusion: operator === '$ne' ? operator : undefined }]
        : [];
    if (operator !== '$in' && operator !== '$nin') return [];
    const list = ts.skipOuterExpressions(operand);
    const values = ts.isArrayLiteralExpression(list)
      ? list.elements.filter((element) => isStringVariable(element, checker))
      : isStringArrayVariable(operand, checker)
        ? [operand]
        : [];
    return values.map((value) => ({ value, exclusion: operator === '$nin' ? operator : undefined }));
  });
}

function comparisonMessage(exclusion: UncastOperand['exclusion']): string {
  if (exclusion === '$ne')
    return 'The MongoDB driver does not cast strings to ObjectId. The string operand of `$ne` does not exclude the corresponding ObjectId `_id`. Convert it with `new ObjectId(id)`.';
  if (exclusion === '$nin')
    return 'The MongoDB driver does not cast strings to ObjectId. String operands of `$nin` do not exclude the corresponding ObjectId `_id` values. Convert each string with `new ObjectId(id)`.';
  return 'The MongoDB driver does not cast strings to ObjectId. This string operand cannot match an ObjectId `_id` in the comparison. Convert the string with `new ObjectId(id)`.';
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  if (method !== 'aggregate' && !FILTER_METHODS.has(method)) return;
  const { checker } = context;
  const values = idValues(call, method, checker).flatMap((value) => uncastOperands(value, checker));
  if (!values.length) return;
  const receiver = callee.expression;
  if (!context.isPackageType(receiver, MONGODB_PACKAGES, ['Collection'])) return;
  const objectIds =
    schemaDeclaresObjectId(receiver, checker) ||
    collectionsWithObjectIds(call.getSourceFile(), checker).has(collectionKey(receiver, checker));
  if (!objectIds) return;
  for (const { value, exclusion } of values) context.report(value, RULE, comparisonMessage(exclusion));
}

export { check };
