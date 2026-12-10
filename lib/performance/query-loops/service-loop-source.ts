import { ts } from '../engine/compiler.js';
import { packageSchemaDelegates } from '../schema/prisma-owners.js';
import { declaredTypeNode, unchangedConstant } from '../collections/collection-bindings.js';
import { consumesPrismaQuery, isGeneratedPrismaFile } from '../orm/prisma.js';
import { hasInheritedSequelizeScopedRead } from '../models/index.js';
import { declaresDependency } from './service-call-resolution.js';
import { mongodbOperations } from './service-loop-operations.js';
import { identifiersByName } from '../request/phase5-ast.js';
import { resolveImportedBinding } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Identifier, PropertyAccessExpression, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const prismaReads = new Set(['findUnique', 'findUniqueOrThrow', 'findFirst', 'findFirstOrThrow', 'findMany', 'count']);
const forwardedClient = /^(?:\.\.?\/)+generated\/prisma\/client(?:\.[cm]?[jt]s)?$/;
const maximumAliasDepth = 3;

function immutableReceiver(expression: Expression, checker: CheckerAdapter): Expression {
  let value = ts.skipOuterExpressions(expression);
  for (let depth = 0; depth < maximumAliasDepth && ts.isIdentifier(value); depth++) {
    const constant = unchangedConstant(value, checker);
    if (!constant) break;
    value = ts.skipOuterExpressions(constant.binding.initializer);
  }
  return value;
}

function importedClientFile(name: Identifier, checker: CheckerAdapter): SourceFile | undefined {
  const imported = checker.getSymbolAtLocation(name)?.declarations;
  if (imported?.length !== 1 || !ts.isImportSpecifier(imported[0])) return;
  const declaration = imported[0].parent.parent.parent;
  const target = checker.getSymbolAtLocation(declaration.moduleSpecifier)?.declarations;
  return target?.length === 1 && ts.isSourceFile(target[0]) ? target[0] : undefined;
}

function isGeneratedClientForwarder(file: SourceFile, checker: CheckerAdapter): boolean {
  if (isGeneratedPrismaFile(file)) return true;
  const [statement] = file.statements;
  if (
    file.statements.length !== 1 ||
    !ts.isExportDeclaration(statement) ||
    statement.isTypeOnly ||
    statement.exportClause ||
    !statement.moduleSpecifier ||
    !ts.isStringLiteral(statement.moduleSpecifier) ||
    !forwardedClient.test(statement.moduleSpecifier.text)
  ) {
    return false;
  }
  const target = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations;
  return target?.length === 1 && ts.isSourceFile(target[0]) ? isGeneratedPrismaFile(target[0]) : true;
}

function declaredPrismaClient(expression: Expression, checker: CheckerAdapter): SourceFile | undefined {
  const receiver = immutableReceiver(expression, checker);
  const name = ts.isPropertyAccessExpression(receiver) ? receiver.name : receiver;
  if (!ts.isIdentifier(name)) return;
  const type = declaredTypeNode(checker.getSymbolAtLocation(name)?.valueDeclaration);
  if (!type || !ts.isTypeReferenceNode(type) || !ts.isIdentifier(type.typeName)) return;
  const imported = resolveImportedBinding(type.typeName, checker);
  if (imported?.exported !== 'PrismaClient') return;
  const clientFile = importedClientFile(type.typeName, checker);
  if (!clientFile) return;
  return imported.module === '@prisma/client' || isGeneratedClientForwarder(clientFile, checker)
    ? clientFile
    : undefined;
}

// In a source-only checkout a project wrapper can be resolved even when its generated Prisma
// types are absent. Identify the imported client and the declared schema delegate before
// counting an executed read from the helper.
function provenSourcePrismaRead(
  call: CallExpression,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): boolean {
  if (!prismaReads.has(access.name.text) || !consumesPrismaQuery(call, checker)) return false;
  const delegate = immutableReceiver(access.expression, checker);
  if (!ts.isPropertyAccessExpression(delegate)) return false;
  const clientFile = declaredPrismaClient(delegate.expression, checker);
  return (
    !!clientFile &&
    !checker.getSymbolAtLocation(delegate.name) &&
    packageSchemaDelegates(clientFile.fileName).has(delegate.name.text)
  );
}

function isAwaitedFindOne(access: PropertyAccessExpression): boolean {
  const call = access.parent;
  return (
    access.name.text === 'findOne' &&
    ts.isCallExpression(call) &&
    call.expression === access &&
    ts.isAwaitExpression(call.parent)
  );
}

// Const prevents rebinding, but even other method calls on the scope can change its behavior.
function unmodifiedScope(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  const receiver = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(receiver)) return receiver;
  const constant = unchangedConstant(receiver, checker);
  if (!constant || !ts.isMethodDeclaration(constant.scope) || !constant.scope.body) return;
  const symbol = checker.getSymbolAtLocation(receiver);
  if (!symbol) return;
  const references = identifiersByName(constant.scope.body).get(receiver.text) ?? [];
  for (const reference of references) {
    if (reference === constant.binding.name || checker.getSymbolAtLocation(reference) !== symbol) continue;
    const member = reference.parent;
    if (!ts.isPropertyAccessExpression(member) || member.expression !== reference || !isAwaitedFindOne(member)) return;
  }
  return ts.skipOuterExpressions(constant.binding.initializer);
}

// This proves the method body when it runs on its declaring class. The caller must separately prove
// it is invoked on that class, since inherited calls can dispatch scope and findOne on a subclass.
function provenSourceSequelizeScopeRead(
  call: CallExpression,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): boolean {
  if (!isAwaitedFindOne(access)) return false;
  const scope = unmodifiedScope(access.expression, checker);
  if (!scope || !ts.isCallExpression(scope) || !ts.isPropertyAccessExpression(scope.expression)) return false;
  const { expression: receiver, name } = scope.expression;
  if (receiver.kind !== ts.SyntaxKind.ThisKeyword || name.text !== 'scope') return false;
  const method = ts.findAncestor(scope, ts.isFunctionLike);
  return (
    !!method &&
    ts.isMethodDeclaration(method) &&
    ts.findAncestor(call, ts.isFunctionLike) === method &&
    (ts.getCombinedModifierFlags(method) & ts.ModifierFlags.Static) !== 0 &&
    ts.isClassDeclaration(method.parent) &&
    hasInheritedSequelizeScopedRead(method.parent, checker)
  );
}

// Without driver types, `db.collection('users')` has no declaration to resolve. An unchanged
// constant built that way, in a package that declares the MongoDB driver, is a driver collection.
function provenSourceMongoCollectionCall(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  if (!mongodbOperations.has(access.name.text)) return false;
  const receiver = immutableReceiver(access.expression, checker);
  // The collection must come from a constant, not from the call's own receiver expression.
  if (receiver === ts.skipOuterExpressions(access.expression)) return false;
  if (!ts.isCallExpression(receiver) || !ts.isPropertyAccessExpression(receiver.expression)) return false;
  const [collectionName] = receiver.arguments;
  return (
    receiver.expression.name.text === 'collection' &&
    receiver.arguments.length === 1 &&
    ts.isStringLiteralLike(collectionName) &&
    declaresDependency(access.getSourceFile(), 'mongodb')
  );
}

export { provenSourceMongoCollectionCall, provenSourcePrismaRead, provenSourceSequelizeScopeRead };
