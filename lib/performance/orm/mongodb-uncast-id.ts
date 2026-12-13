// The driver does not cast string operands to ObjectId. Infer the collection's ID type before
// checking its filters so that collections using string IDs stay quiet.
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../../shared/analysis/compiler.js';
import { identifiersByName } from '../request/phase5-ast.js';
import { declaredTypeOf, packageOf, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { cacheWithin } from './scoped-caches.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE = 'mongodb-uncast-id';
const MONGODB_PACKAGES = ['mongodb'];
const OBJECT_ID_PACKAGES = new Set(['mongodb', 'bson']);
const LOGICAL_OPERATORS = ['$and', '$or', '$nor'];
const COMPARISON_OPERATORS = ['$eq', '$ne', '$in', '$nin'] as const;
// Each cache holds what the checker resolved, which can change while the cached file does not.
const collectionOriginsByChecker = new WeakMap<CheckerAdapter, WeakMap<VariableDeclaration, CollectionOrigin>>();
const stableBindingsByChecker = new WeakMap<CheckerAdapter, WeakMap<Node, boolean>>();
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
const objectIdCollectionsByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, Set<string>>>();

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

function* expandedElements(array: ArrayLiteralExpression, checker: CheckerAdapter): Iterable<Expression> {
  const elements = [...array.elements].reverse();
  for (let element = elements.pop(); element; element = elements.pop()) {
    if (!ts.isSpreadElement(element)) {
      yield element;
      continue;
    }
    const source = filterLiteral(element.expression, checker);
    if (!ts.isArrayLiteralExpression(source)) continue;
    for (let index = source.elements.length - 1; index >= 0; index--) elements.push(source.elements[index]);
  }
}

// The objects an `_id` can sit in: the filter argument, or each `$match` of an aggregate pipeline.
function filtersOf(call: CallExpression, method: string, checker: CheckerAdapter): ObjectLiteralExpression[] {
  if (method !== 'aggregate' && method !== 'insertOne' && method !== 'distinct' && !FILTER_METHODS.has(method))
    return [];
  const filter = call.arguments[method === 'distinct' ? 1 : 0];
  const first = filter && filterLiteral(filter, checker);
  if (!first) return [];
  if (method !== 'aggregate') return ts.isObjectLiteralExpression(first) ? [first] : [];
  if (!ts.isArrayLiteralExpression(first)) return [];

  const filters: ObjectLiteralExpression[] = [];
  for (const element of expandedElements(first, checker)) {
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
  const filters: ObjectLiteralExpression[] = [];
  for (const branch of expandedElements(branches, checker)) {
    const filter = filterObject(branch, checker);
    if (filter) filters.push(filter);
  }
  return filters;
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

function bindingDeclaration(expression: Expression, checker: CheckerAdapter): Node | undefined {
  const symbol = ts.isIdentifier(expression) ? resolvedSymbol(expression, checker) : undefined;
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

// A name stands for its declaration, so same-named bindings in other scopes stay apart.
function bindingKey(expression: Expression, checker: CheckerAdapter): string {
  const declaration = bindingDeclaration(expression, checker);
  if (declaration) return `binding:${declaration.getSourceFile().fileName}:${declaration.pos}`;
  return 'text:' + expression.getText();
}

interface CollectionOrigin {
  binding: Expression;
  value: Expression;
}

// Follow immutable aliases once per declaration. A cycle provides no source identity.
function constOrigin(expression: Expression, checker: CheckerAdapter): CollectionOrigin {
  let value = ts.skipOuterExpressions(expression);
  let binding = value;
  const seen = new Set<VariableDeclaration>();
  const collectionOrigins = cacheWithin(collectionOriginsByChecker, checker);
  while (ts.isIdentifier(value)) {
    const declaration = localConstDeclaration(value, checker);
    if (!declaration?.initializer || !ts.isIdentifier(declaration.name)) break;
    if (seen.has(declaration)) return { binding: expression, value: expression };
    const known = collectionOrigins.get(declaration);
    if (known) {
      for (const alias of seen) collectionOrigins.set(alias, known);
      return known;
    }
    seen.add(declaration);
    binding = declaration.name;
    value = ts.skipOuterExpressions(declaration.initializer);
  }
  const origin = { binding, value };
  for (const alias of seen) collectionOrigins.set(alias, origin);
  return origin;
}

function assignmentTargetDeclaration(reference: Identifier, checker: CheckerAdapter): Node | undefined {
  const parent = reference.parent;
  if (ts.isShorthandPropertyAssignment(parent) && parent.name === reference) {
    if (!ts.isAssignmentTarget(reference) && !ts.isAssignmentTarget(parent)) return;
    let symbol = checker.getShorthandAssignmentValueSymbol(parent);
    if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
    return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  }
  return ts.isAssignmentTarget(reference) ? bindingDeclaration(reference, checker) : undefined;
}

function stableDatabaseBinding(database: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(database)) return false;
  const declaration = bindingDeclaration(database, checker);
  if (!declaration) return false;
  if (ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration)) return true;
  if (!ts.isVariableDeclaration(declaration) && !ts.isParameter(declaration)) return false;
  const file = database.getSourceFile();
  if (declaration.getSourceFile() !== file) return false;
  const stableDatabaseBindings = cacheWithin(stableBindingsByChecker, checker);
  const known = stableDatabaseBindings.get(declaration);
  if (known !== undefined) return known;
  const stable = !(identifiersByName(file).get(database.text) ?? []).some(
    (reference) => assignmentTargetDeclaration(reference, checker) === declaration,
  );
  stableDatabaseBindings.set(declaration, stable);
  return stable;
}

// Share evidence across collection calls only when their database handle is stable. A const
// collection that captured a mutable database still has an identity of its own.
function collectionKey(receiver: Expression, checker: CheckerAdapter): string {
  const { binding, value } = constOrigin(receiver, checker);
  if (ts.isCallExpression(value) && ts.isPropertyAccessExpression(value.expression)) {
    const name = value.expression.name.text === 'collection' ? stringValue(value.arguments[0]) : undefined;
    if (name !== undefined) {
      const database = constOrigin(value.expression.expression, checker);
      const stable = stableDatabaseBinding(database.value, checker)
        ? database.value
        : stableDatabaseBinding(database.binding, checker)
          ? database.binding
          : undefined;
      if (stable) return `collection:${bindingKey(stable, checker)}:${name}`;
      if (!ts.isIdentifier(binding)) return `collection-call:${value.getStart()}`;
    }
  }
  return bindingKey(binding, checker);
}

function isObjectIdType(node: Node, checker: CheckerAdapter): boolean {
  const symbol = checker.getTypeAtLocation(node).getSymbol();
  return (
    symbol?.name === 'ObjectId' &&
    (symbol.declarations?.some((declaration) => OBJECT_ID_PACKAGES.has(packageOf(declaration) ?? '')) ?? false)
  );
}

function containsObjectId(node: Node, checker: CheckerAdapter): boolean {
  const value = ts.isExpression(node) ? ts.skipOuterExpressions(node) : node;
  if (ts.isCallExpression(value) || ts.isNewExpression(value)) return isObjectIdType(value, checker);
  if (ts.isArrayLiteralExpression(value)) {
    return value.elements.some((element) => !ts.isSpreadElement(element) && containsObjectId(element, checker));
  }
  if (ts.isConditionalExpression(value)) {
    return containsObjectId(value.whenTrue, checker) || containsObjectId(value.whenFalse, checker);
  }
  if (
    ts.isBinaryExpression(value) &&
    (value.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      value.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
      value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken)
  ) {
    return containsObjectId(value.left, checker) || containsObjectId(value.right, checker);
  }
  return false;
}

function idHasObjectIdEvidence(expression: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(value)) return containsObjectId(value, checker);
  return COMPARISON_OPERATORS.some((operator) => {
    const operand = effectiveFilterValue(value, operator);
    return !!operand && containsObjectId(operand, checker);
  });
}

// The collections that some `_id` filter or inserted document in the file builds with ObjectId.
function collectionsWithObjectIds(sourceFile: SourceFile, checker: CheckerAdapter): Set<string> {
  const objectIdCollections = cacheWithin(objectIdCollectionsByChecker, checker);
  const known = objectIdCollections.get(sourceFile);
  if (known) return known;
  const keys = new Set<string>();
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const ids = idValues(node, node.expression.name.text, checker);
      if (ids.some((value) => idHasObjectIdEvidence(value, checker)))
        keys.add(collectionKey(node.expression.expression, checker));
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
  return !!typeNode && isObjectIdType(typeNode, checker);
}

// A string-typed variable or expression; literals are left alone since a collection can hold a few
// documents with fixed string ids.
function isStringVariable(value: Expression, checker: CheckerAdapter): boolean {
  const inner = ts.skipOuterExpressions(value);
  if (ts.isStringLiteralLike(inner) || ts.isTemplateExpression(inner)) return false;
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
  array?: boolean;
}

// The string operands an `_id` value compares against: the value itself, `$eq`/`$ne` operands, and
// `$in`/`$nin` elements or `string[]` operands.
function uncastOperands(value: Expression, checker: CheckerAdapter): UncastOperand[] {
  const inner = ts.skipOuterExpressions(value);
  if (!ts.isObjectLiteralExpression(inner)) return isStringVariable(value, checker) ? [{ value }] : [];
  return COMPARISON_OPERATORS.flatMap((operator): UncastOperand[] => {
    const operand = effectiveFilterValue(inner, operator);
    if (!operand) return [];
    if (operator === '$eq' || operator === '$ne')
      return isStringVariable(operand, checker)
        ? [{ value: operand, exclusion: operator === '$ne' ? operator : undefined }]
        : [];
    const exclusion = operator === '$nin' ? operator : undefined;
    const list = ts.skipOuterExpressions(operand);
    if (ts.isArrayLiteralExpression(list))
      return [...expandedElements(list, checker)]
        .filter((element) => isStringVariable(element, checker))
        .map((value) => ({ value, exclusion }));
    return isStringArrayVariable(operand, checker) ? [{ value: operand, exclusion, array: true }] : [];
  });
}

function comparisonMessage({ exclusion, array }: UncastOperand): string {
  if (exclusion === '$ne')
    return 'The MongoDB driver does not cast strings to ObjectId. The string operand of `$ne` does not exclude the corresponding ObjectId `_id`. Convert it with `new ObjectId(id)`.';
  if (exclusion === '$nin')
    return 'The MongoDB driver does not cast strings to ObjectId. String operands of `$nin` do not exclude the corresponding ObjectId `_id` values. Convert each string element with `new ObjectId(id)`.';
  if (array)
    return 'The MongoDB driver does not cast strings to ObjectId. String elements of this array cannot match ObjectId `_id` values. Convert each string element with `new ObjectId(id)`.';
  return 'The MongoDB driver does not cast strings to ObjectId. This string operand cannot match an ObjectId `_id` in the comparison. Convert the string with `new ObjectId(id)`.';
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  if (method !== 'aggregate' && method !== 'distinct' && !FILTER_METHODS.has(method)) return;
  const { checker } = context;
  const values = idValues(call, method, checker).flatMap((value) => uncastOperands(value, checker));
  if (!values.length) return;
  const receiver = callee.expression;
  if (!context.isPackageType(receiver, MONGODB_PACKAGES, ['Collection'])) return;
  const objectIds =
    schemaDeclaresObjectId(receiver, checker) ||
    collectionsWithObjectIds(call.getSourceFile(), checker).has(collectionKey(receiver, checker));
  if (!objectIds) return;
  for (const operand of values) context.report(operand.value, RULE, comparisonMessage(operand));
}

export { check };
