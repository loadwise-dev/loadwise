import { ts } from '../../shared/analysis/compiler.js';
import { modelFallbackInPackages } from '../models/index.js';
import { importedClient } from '../models/client-imports.js';
import type { Node, PropertyAccessExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const NODE_MODULES_MARKER = '/node_modules/';
const withinNodeModulesCache = new WeakMap<SourceFile, string | null>();

function withinNodeModules(sourceFile: SourceFile): string | null {
  const cached = withinNodeModulesCache.get(sourceFile);
  if (cached !== undefined) return cached;
  const filename = normalizeSlashes(sourceFile.fileName);
  const start = filename.lastIndexOf(NODE_MODULES_MARKER);
  const result = start < 0 ? null : filename.slice(start + NODE_MODULES_MARKER.length);
  withinNodeModulesCache.set(sourceFile, result);
  return result;
}

// True when the type (every non-null member of a union) is declared by one of `packages` under
// node_modules, optionally with one of `typeNames`.
function typeFromPackage(type: TypeAdapter, packages: readonly string[], typeNames?: readonly string[]): boolean {
  if (type.flags & ts.TypeFlags.Intersection)
    return !!type.types?.some((member) => typeFromPackage(member, packages, typeNames));
  if (type.isUnion()) {
    const nullish = ts.TypeFlags.Null | ts.TypeFlags.Undefined;
    let hasNonNull = false;
    for (const member of type.types ?? []) {
      if (member.flags & nullish) continue;
      hasNonNull = true;
      if (!typeFromPackage(member, packages, typeNames)) return false;
    }
    return hasNonNull;
  }
  const symbol = type.getSymbol();
  if (!symbol || (typeNames && !typeNames.includes(symbol.name))) return false;
  return (
    symbol.declarations?.some((declaration) => {
      const withinModules = withinNodeModules(declaration.getSourceFile());
      if (withinModules === null) return false;
      return packages.some((name) => withinModules.startsWith(name + '/'));
    }) ?? false
  );
}

// True when `access` (`receiver.method`) calls a project model of one of `packages`' ORM and the
// package's types are missing, so `typeFromPackage` cannot see it. Reduced precision: the model is
// recognised from source.
function receiverFromModel(access: PropertyAccessExpression, checker: CheckerAdapter, packages: readonly string[]) {
  return modelFallbackInPackages(access, checker, packages);
}

function createPackageTypeChecker(checker: CheckerAdapter) {
  const nodeTypes = new WeakMap<Node, TypeAdapter>();
  return (node: Node, packages: readonly string[], typeNames?: readonly string[]): boolean => {
    let type = nodeTypes.get(node);
    if (type === undefined) {
      type = checker.getTypeAtLocation(node);
      nodeTypes.set(node, type);
    }
    if (typeFromPackage(type, packages, typeNames)) return true;
    // An unresolved type: the driver's package may be missing, so recognise the client from source.
    if (!(type.flags & ts.TypeFlags.Any)) return false;
    const client = importedClient(node, checker);
    return !!client && packages.includes(client.packageName) && (!typeNames || typeNames.includes(client.typeName));
  };
}

export { createPackageTypeChecker, typeFromPackage, receiverFromModel };
