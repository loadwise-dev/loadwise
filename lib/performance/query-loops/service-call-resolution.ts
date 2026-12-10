import fs from 'node:fs';
import path from 'node:path';
import { ts } from '../engine/compiler.js';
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

function serviceSignatureDeclaration(call: CallExpression, checker: CheckerAdapter): Node | undefined {
  const declaration = signatureDeclaration(call, checker);
  if (!declaration || (!ts.isFunctionDeclaration(declaration) && !ts.isMethodDeclaration(declaration)))
    return declaration;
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

function methodName(call: CallExpression): string | undefined {
  const callee = call.expression;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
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

interface NearestManifest {
  readonly name?: string;
  readonly dependencies: ReadonlySet<string>;
}

const directoryManifests = new Map<string, NearestManifest | null>();
const MAX_MANIFEST_BYTES = 1 << 20;
const dependencyFields = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'] as const;

// A stat error (`false`) still ends the package lookup with no proven manifest, so an ancestor package
// never claims a directory whose own boundary cannot be checked; `undefined` means no manifest.
function manifestStats(manifestPath: string): fs.Stats | false | undefined {
  try {
    return fs.statSync(manifestPath, { throwIfNoEntry: false });
  } catch {
    return false;
  }
}

function parsedManifest(manifestPath: string, manifest: fs.Stats): NearestManifest | undefined {
  // A device or oversized file behind a scanned package.json must not stall the analysis.
  if (!manifest.isFile() || manifest.size > MAX_MANIFEST_BYTES) return;
  try {
    const parsed: unknown = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    if (!parsed || typeof parsed !== 'object') return;
    const dependencies = new Set<string>();
    for (const field of dependencyFields) {
      const entries = field in parsed ? Reflect.get(parsed, field) : undefined;
      if (entries && typeof entries === 'object') for (const name of Object.keys(entries)) dependencies.add(name);
    }
    const name = 'name' in parsed && typeof parsed.name === 'string' ? parsed.name : undefined;
    return { name, dependencies };
  } catch {
    // Malformed manifest cannot prove package identity.
  }
}

function nearestManifest(file: SourceFile): NearestManifest | undefined {
  let current = path.dirname(path.resolve(file.fileName));
  const visited: string[] = [];
  while (true) {
    if (directoryManifests.has(current)) {
      const cached = directoryManifests.get(current) ?? undefined;
      for (const dir of visited) directoryManifests.set(dir, cached ?? null);
      return cached;
    }
    visited.push(current);
    const manifestPath = path.join(current, 'package.json');
    const stats = manifestStats(manifestPath);
    if (stats !== undefined) {
      const manifest = stats ? parsedManifest(manifestPath, stats) : undefined;
      for (const dir of visited) directoryManifests.set(dir, manifest ?? null);
      return manifest;
    }
    const parent = path.dirname(current);
    if (parent === current) {
      for (const dir of visited) directoryManifests.set(dir, null);
      return;
    }
    current = parent;
  }
}

function sourcePackageName(file: SourceFile): string | undefined {
  return nearestManifest(file)?.name;
}

// The package around a source file declares this dependency in its nearest package.json.
function declaresDependency(file: SourceFile, packageName: string): boolean {
  return nearestManifest(file)?.dependencies.has(packageName) ?? false;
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
      sourcePackageName(declaration.getSourceFile()) === 'payload'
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
  declaresDependency,
  familyEntry,
  isProjectFunction,
  methodName,
  operationFamily,
  serviceSignatureDeclaration,
  signatureDeclaration,
};
