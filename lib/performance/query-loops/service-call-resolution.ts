import fs from 'node:fs';
import path from 'node:path';
import { createManifestReader } from '../../reliability/manifest-snapshot.js';
import { isRecord } from '../../shared/system/is-record.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isFunctionLikeDeclaration } from '../request/request-handlers.js';
import { isGeneratedPrismaFile } from '../orm/prisma.js';
import { packageOf } from '../schema/ts-helpers.js';
import { isTypeormPackage } from '../orm/orm-queries.js';
import { packageOperations, payloadOperations, prismaOperations } from './service-loop-operations.js';
import type { CallExpression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { PackageOperations } from './service-loop-operations.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

function signatureDeclaration(call: CallExpression, checker: CheckerAdapter): Node | undefined {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (declaration) return declaration;
  const name = ts.isPropertyAccessExpression(call.expression) ? call.expression.name : call.expression;
  return checker.getSymbolAtLocation(name)?.declarations?.[0];
}

function isProjectFunction(declaration: Node | undefined): declaration is FunctionWithBody {
  if (!declaration || !isFunctionLikeDeclaration(declaration) || !declaration.body) return false;
  const file = declaration.getSourceFile();
  return !file.isDeclarationFile && !normalizeSlashes(file.fileName).includes('/node_modules/');
}

// The first implementation by file and position among the class methods a union receiver can
// call, or undefined when the call is not one. Checkers order union members by lookup history,
// so their own choice is not stable.
function canonicalUnionMethod(call: CallExpression, resolved: Node, checker: CheckerAdapter): Node | undefined {
  const property = call.expression;
  if (!ts.isPropertyAccessExpression(property) || !ts.isIdentifier(property.name)) return;
  const receiver = checker.getTypeAtLocation(property.expression);
  if (!receiver.isUnion() || !receiver.types) return;
  let chosen: Node | undefined;
  let includesResolved = false;
  for (const member of receiver.types) {
    const symbol = checker.getPropertyOfType(member, property.name.text);
    const implementation = symbol && classMethodImplementation(symbol.declarations ?? []);
    if (!implementation) return;
    includesResolved ||= symbol.declarations?.includes(resolved) === true;
    if (!chosen || precedes(implementation, chosen)) chosen = implementation;
  }
  return includesResolved ? chosen : undefined;
}

// The one project implementation of a method declared, with any overloads, in a single class.
function classMethodImplementation(declarations: readonly Node[]): Node | undefined {
  let implementation: Node | undefined;
  let owner: Node | undefined;
  for (const declaration of declarations) {
    if (!ts.isMethodDeclaration(declaration) || (owner && declaration.parent !== owner)) return;
    owner = declaration.parent;
    if (isProjectFunction(declaration) && !implementation) implementation = declaration;
    else if (declaration.body) return;
  }
  return owner && ts.isClassDeclaration(owner) ? implementation : undefined;
}

// File names compare in UTF-16 order, then positions.
function precedes(declaration: Node, other: Node): boolean {
  const file = declaration.getSourceFile().fileName;
  const otherFile = other.getSourceFile().fileName;
  return file === otherFile ? declaration.pos < other.pos : file < otherFile;
}

function serviceSignatureDeclaration(call: CallExpression, checker: CheckerAdapter): Node | undefined {
  const declaration = signatureDeclaration(call, checker);
  if (!declaration || (!ts.isFunctionDeclaration(declaration) && !ts.isMethodDeclaration(declaration)))
    return declaration;
  if (ts.isMethodDeclaration(declaration)) {
    const method = canonicalUnionMethod(call, declaration, checker);
    if (method) return method;
  }
  if (declaration.body || !declaration.name || declaration.getSourceFile().isDeclarationFile) return declaration;
  // The checker resolves the call to the chosen overload signature. Only use the
  // executable declaration of that same symbol, never a same-named implementation.
  const siblings = checker.getSymbolAtLocation(declaration.name)?.declarations;
  if (!siblings?.includes(declaration)) return declaration;
  const implementations = siblings.filter(
    (sibling) => sibling.parent === declaration.parent && isProjectFunction(sibling),
  );
  return implementations.length === 1 ? implementations[0] : declaration;
}

// Only `receiver.name()`: unlike library-transactions' `methodName`, a bare `name()` call has none.
function accessedMethodName(call: CallExpression): string | undefined {
  const callee = call.expression;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

function calleeLabel(call: CallExpression): string {
  const text = call.expression.getText().replaceAll(/\s+/g, '');
  return text.length <= 60 ? text : (accessedMethodName(call) ?? text);
}

function insideCatch(node: Node, owner: Node): boolean {
  for (let current = node.parent; current && current !== owner; current = current.parent)
    if (ts.isCatchClause(current)) return true;
  return false;
}

const payloadAdapterOperations = new Set([
  ...payloadOperations,
  'findOne',
  'findDistinct',
  'findGlobalVersions',
  'createGlobal',
  'createVersion',
  'createGlobalVersion',
  'updateOne',
  'updateMany',
  'updateVersion',
  'updateGlobalVersion',
  'upsert',
  'deleteOne',
  'deleteMany',
  'deleteVersions',
  'countVersions',
  'countGlobalVersions',
  'queryDrafts',
  'copy',
]);

// A manifest can change between scans even when a watch build keeps the same source file.
// Stop at the first boundary, including an unreadable or malformed package.
function sourceManifest(file: SourceFile): Record<string, unknown> | undefined {
  let current = path.dirname(path.resolve(file.fileName));
  while (true) {
    const manifestPath = path.join(current, 'package.json');
    try {
      if (fs.statSync(manifestPath, { throwIfNoEntry: false })) {
        const manifest = createManifestReader()(manifestPath);
        return isRecord(manifest) ? manifest : undefined;
      }
    } catch {
      return;
    }
    const parent = path.dirname(current);
    if (parent === current) return;
    current = parent;
  }
}

// Installed Payload declarations already use the ORM rule. Here the signature points to the
// project implementation of the Local API in its source workspace.
function isSourcePayloadFindByID(declaration: Node): boolean {
  const member = ts.isArrowFunction(declaration) ? declaration.parent : declaration;
  return (
    (ts.isPropertyDeclaration(member) || ts.isMethodDeclaration(member)) &&
    ts.isIdentifier(member.name) &&
    member.name.text === 'findByID' &&
    ts.isClassDeclaration(member.parent) &&
    member.parent.name?.text === 'BasePayload' &&
    !packageOf(declaration) &&
    sourceManifest(declaration.getSourceFile())?.name === 'payload'
  );
}

// The client family of a database or cache call, or undefined for anything else.
function operationFamily(method: string, declaration: Node): string | undefined {
  const owningPackage = packageOf(declaration);
  if (
    owningPackage === '@prisma/client' ||
    owningPackage === '.prisma' ||
    isGeneratedPrismaFile(declaration.getSourceFile())
  )
    return prismaOperations.has(method) ? 'prisma' : undefined;
  const typeName = enclosingTypeName(declaration);
  if (!owningPackage) {
    if (
      typeName === 'BaseDatabaseAdapter' &&
      payloadAdapterOperations.has(method) &&
      sourceManifest(declaration.getSourceFile())?.name === 'payload'
    )
      return 'payload';
    return;
  }
  if (owningPackage === 'payload' && typeName === 'BaseDatabaseAdapter' && payloadAdapterOperations.has(method))
    return 'payload';
  const entry = familyEntry(owningPackage);
  if (!entry) return;
  if (entry.owners && (typeName === undefined || !entry.owners.has(typeName))) return;
  // Redis clients expose each command in both lower and camel case.
  const command = entry.family === 'redis' ? method.toLowerCase() : method;
  if (entry.operations.has(command)) return entry.family;
}

// Forks published under a scope, such as @n8n/typeorm, keep TypeORM's API.
function familyEntry(owningPackage: string): PackageOperations | undefined {
  const name = isTypeormPackage(owningPackage) ? 'typeorm' : owningPackage;
  return packageOperations.find(({ packages }) => packages.includes(name));
}

function enclosingTypeName(declaration: Node): string | undefined {
  let current: Node | undefined = declaration;
  while (current && !ts.isClassLike(current) && !ts.isInterfaceDeclaration(current)) current = current.parent;
  return current?.name?.text;
}

export {
  accessedMethodName,
  calleeLabel,
  familyEntry,
  insideCatch,
  isProjectFunction,
  isSourcePayloadFindByID,
  operationFamily,
  serviceSignatureDeclaration,
  signatureDeclaration,
  sourceManifest,
};
