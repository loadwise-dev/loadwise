// mongodb-uncast-id: the MongoDB driver never casts a string to ObjectId, so `{ _id: id }` with a string
// `id` matches nothing in a collection whose ids are ObjectIds. The driver has no schema, so the
// collection's id type is taken from its `Collection<{ _id: ObjectId }>` type argument or from
// another `_id` filter on the same collection in the file that builds an ObjectId.
import { ts } from '../engine/compiler.js';
import { declaredTypeOf, initializerOf, stringValue } from '../schema/ts-helpers.js';
import { idValue, isObjectIdExpression, matchFilter } from './mongoose-patterns.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE = 'mongodb-uncast-id';
const MONGODB_PACKAGES = ['mongodb'];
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

// The objects an `_id` can sit in: the filter argument, or each `$match` of an aggregate pipeline.
function filtersOf(call: CallExpression, method: string): ObjectLiteralExpression[] {
  const first = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!first) return [];
  if (method === 'insertOne' || FILTER_METHODS.has(method)) return ts.isObjectLiteralExpression(first) ? [first] : [];
  if (method !== 'aggregate' || !ts.isArrayLiteralExpression(first)) return [];
  return first.elements.flatMap((stage) => matchFilter(stage) ?? []);
}

function idValues(call: CallExpression, method: string): Expression[] {
  return filtersOf(call, method).flatMap((filter) => filter.properties.flatMap((property) => idValue(property) ?? []));
}

// `db.collection('users')`, directly or through a const, names the collection; any other receiver is
// keyed by its text.
function collectionKey(receiver: Expression, checker: CheckerAdapter): string {
  const value = ts.isIdentifier(receiver) ? (initializerOf(receiver, checker) ?? receiver) : receiver;
  if (ts.isCallExpression(value) && ts.isPropertyAccessExpression(value.expression)) {
    const name = value.expression.name.text === 'collection' ? stringValue(value.arguments[0]) : undefined;
    if (name !== undefined) return 'collection:' + name;
  }
  return 'text:' + receiver.getText();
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
      const ids = idValues(node, node.expression.name.text);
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
  return Boolean(typeNode && ts.isTypeReferenceNode(typeNode) && /(?:^|\.)ObjectId$/.test(typeNode.typeName.getText()));
}

// A string-typed variable or expression; literals are left alone since a collection can hold a few
// documents with fixed string ids.
function isStringVariable(value: Expression, checker: CheckerAdapter): boolean {
  const inner = ts.skipOuterExpressions(value);
  if (ts.isStringLiteralLike(inner) || ts.isTemplateExpression(inner) || isObjectIdExpression(inner)) return false;
  return Boolean(checker.getTypeAtLocation(inner).flags & ts.TypeFlags.String);
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  if (method !== 'aggregate' && !FILTER_METHODS.has(method)) return;
  const { checker } = context;
  const values = idValues(call, method).filter((value) => isStringVariable(value, checker));
  if (!values.length) return;
  const receiver = callee.expression;
  if (!context.isPackageType(receiver, MONGODB_PACKAGES, ['Collection'])) return;
  const objectIds =
    schemaDeclaresObjectId(receiver, checker) ||
    collectionsWithObjectIds(call.getSourceFile(), checker).has(collectionKey(receiver, checker));
  if (!objectIds) return;
  for (const value of values) {
    context.report(
      value,
      RULE,
      'The MongoDB driver does not cast strings to ObjectId, and this collection stores ObjectId `_id` values, so matching `_id` against a string finds nothing. Wrap the value in `new ObjectId(id)`.',
    );
  }
}

export { check };
