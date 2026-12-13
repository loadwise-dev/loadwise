import { ts } from '../../shared/analysis/compiler.js';
import { declaredTypeNode, writtenBindings } from '../collections/collection-bindings.js';
import { importedMember } from '../../shared/analysis/ast-semantics.js';
import { mongodbOperations } from './service-loop-operations.js';
import { immutableReceiver } from './service-loop-source.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function isMongoExport(expression: Expression, name: string, checker: CheckerAdapter): boolean {
  const binding = importedMember(expression, checker);
  return binding?.module === 'mongodb' && binding.exported === name;
}

function isMongoConnect(node: Node | undefined, checker: CheckerAdapter): node is CallExpression {
  return (
    node !== undefined &&
    ts.isCallExpression(node) &&
    ts.isPropertyAccessExpression(node.expression) &&
    node.expression.name.text === 'connect' &&
    isMongoExport(node.expression.expression, 'MongoClient', checker)
  );
}

function mongoClientValue(value: Expression, checker: CheckerAdapter): boolean {
  const source = immutableReceiver(value, checker);
  if (ts.isNewExpression(source)) return isMongoExport(source.expression, 'MongoClient', checker);
  return ts.isAwaitExpression(source) && isMongoConnect(ts.skipOuterExpressions(source.expression), checker);
}

function hasMongoDbOrigin(expression: Expression, checker: CheckerAdapter): boolean {
  const source = immutableReceiver(expression, checker);
  if (ts.isCallExpression(source) && ts.isPropertyAccessExpression(source.expression)) {
    return source.expression.name.text === 'db' && mongoClientValue(source.expression.expression, checker);
  }
  if (!ts.isIdentifier(source)) return false;
  const symbol = checker.getSymbolAtLocation(source);
  const declaration = symbol?.valueDeclaration;
  const declaredType = declaredTypeNode(declaration);
  if (
    declaredType &&
    ts.isTypeReferenceNode(declaredType) &&
    ts.isIdentifier(declaredType.typeName) &&
    isMongoExport(declaredType.typeName, 'Db', checker)
  ) {
    return true;
  }
  if (!declaration || !ts.isParameter(declaration)) return false;
  const owner = declaration.parent;
  const writes = writtenBindings(owner, checker);
  if (writes.reassigned.has(symbol) || writes.mutated.has(symbol)) return false;
  // The legacy callback supplies the connected Db. The collection call distinguishes it from newer clients.
  return (
    owner.parameters[1] === declaration &&
    isMongoConnect(owner.parent, checker) &&
    owner.parent.arguments.at(-1) === owner
  );
}

function sourceMongoCollectionDb(receiver: Expression, checker: CheckerAdapter): Expression | undefined {
  const collection = immutableReceiver(receiver, checker);
  if (
    !ts.isCallExpression(collection) ||
    !ts.isPropertyAccessExpression(collection.expression) ||
    ts.isOptionalChain(collection)
  )
    return;
  if (
    collection.expression.name.text === 'collection' &&
    collection.arguments.length === 1 &&
    ts.isStringLiteralLike(collection.arguments[0])
  )
    return collection.expression.expression;
}

// Constructing a cursor is lazy. Only a collection operation or toArray on a known cursor runs a query.
function provenSourceMongoOperation(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const method = access.name.text;
  if (!mongodbOperations.has(method)) return false;
  let receiver = access.expression;
  if (method === 'toArray') {
    const cursor = immutableReceiver(receiver, checker);
    if (!ts.isCallExpression(cursor) || !ts.isPropertyAccessExpression(cursor.expression)) return false;
    if (cursor.expression.name.text !== 'find' && cursor.expression.name.text !== 'aggregate') return false;
    receiver = cursor.expression.expression;
  }
  const db = sourceMongoCollectionDb(receiver, checker);
  return !!db && hasMongoDbOrigin(db, checker);
}

export { isMongoConnect, provenSourceMongoOperation, sourceMongoCollectionDb };
