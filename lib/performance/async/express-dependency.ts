import path from 'node:path';
import { isTempRoot } from '../../shared/project-root.js';
import { parseJsonFile } from '../../shared/system/read-json.js';
import { ts } from '../../shared/analysis/compiler.js';
import { resolveRequiredModule } from '../../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import type { SourceFile } from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../shared/types.js';

interface DependencyVersions {
  express?: unknown;
}

interface PackageManifest {
  dependencies?: DependencyVersions;
  devDependencies?: DependencyVersions;
  peerDependencies?: DependencyVersions;
  version?: unknown;
}

const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies'] as const;

function readManifest(directory: string): PackageManifest | undefined {
  try {
    return parseJsonFile(path.join(directory, 'package.json'));
  } catch {
    return undefined;
  }
}

function expressRange(manifest: PackageManifest | undefined): string | undefined {
  for (const field of DEPENDENCY_FIELDS) {
    const range = manifest?.[field]?.express;
    if (typeof range === 'string') return range;
  }
}

// Major version from a plain range such as `4.18.2`, `^4.18.2`, `~4` or `4.x`; anything else is
// unknown.
function majorOf(range: string): number | undefined {
  const match = /^[\^~=v]*\s*(\d+)(?:\.[\dxX*]+)*(?:-[\w-]+(?:\.[\w-]+)*)?$/.exec(range.trim());
  return match ? Number(match[1]) : undefined;
}

// A range such as `>=4 <6`, `workspace:*`, `catalog:` or `latest` names no major, but the installed
// package does.
function installedExpressMajor(fromDirectory: string): number | undefined {
  for (let directory = fromDirectory; ; directory = path.dirname(directory)) {
    const installed = readManifest(path.join(directory, 'node_modules', 'express'));
    if (typeof installed?.version === 'string') return majorOf(installed.version);
    if (path.dirname(directory) === directory || isTempRoot(directory)) return undefined;
  }
}

interface ExpressDependency {
  declared: boolean;
  major?: number;
}

const expressDependenciesByProgram = new WeakMap<object, Map<string, ExpressDependency>>();

// Whether the nearest package.json that lists express declares it, and the Express major that
// resolves to, cached per program and folder.
function expressDependency(program: ProgramAdapter, fileName: string): ExpressDependency {
  const cacheKey = program ?? expressDependenciesByProgram;
  let dependencies = expressDependenciesByProgram.get(cacheKey);
  if (!dependencies) {
    dependencies = new Map();
    expressDependenciesByProgram.set(cacheKey, dependencies);
  }
  const start = path.dirname(fileName);
  const known = dependencies.get(start);
  if (known) return known;
  let dependency: ExpressDependency = { declared: false };
  for (let directory = start; ; directory = path.dirname(directory)) {
    const range = expressRange(readManifest(directory));
    if (range !== undefined) {
      dependency = { declared: true, major: majorOf(range) ?? installedExpressMajor(directory) };
      break;
    }
    if (path.dirname(directory) === directory || isTempRoot(directory)) break;
  }
  dependencies.set(start, dependency);
  return dependency;
}

const ASYNC_ERROR_PATCH = 'express-async-errors';
const asyncErrorPackagePrograms = new WeakMap<ProgramAdapter, boolean>();

function importsAsyncPatch(source: SourceFile, checker: CheckerAdapter): boolean {
  if (!source.text.includes(ASYNC_ERROR_PATCH)) return false;
  return source.statements.some((statement) => {
    if (ts.isImportDeclaration(statement)) {
      const clause = statement.importClause;
      if (clause?.isTypeOnly) return false;
      if (clause && !clause.name && clause.namedBindings && ts.isNamedImports(clause.namedBindings)) {
        const names = clause.namedBindings.elements;
        if (names.length && names.every((name) => name.isTypeOnly)) return false;
      }
      return ts.isStringLiteral(statement.moduleSpecifier) && statement.moduleSpecifier.text === ASYNC_ERROR_PATCH;
    }
    if (ts.isExpressionStatement(statement))
      return resolveRequiredModule(statement.expression, checker)?.module === ASYNC_ERROR_PATCH;
    return (
      ts.isVariableStatement(statement) &&
      statement.declarationList.declarations.some(
        ({ initializer }) => initializer && resolveRequiredModule(initializer, checker)?.module === ASYNC_ERROR_PATCH,
      )
    );
  });
}

// express-async-errors patches Express globally, so one import anywhere covers every handler.
function programPatchesAsyncErrors(program: ProgramAdapter, sourceFile: SourceFile): boolean {
  const files = program?.getSourceFiles?.() ?? program?.getToolingSourceFiles?.();
  if (!files) return importsAsyncPatch(sourceFile, program.getTypeChecker());
  const known = asyncErrorPackagePrograms.get(program);
  if (known !== undefined) return known;
  const patched = files.some(
    (source) =>
      !source.isDeclarationFile &&
      !normalizeSlashes(source.fileName).includes('/node_modules/') &&
      importsAsyncPatch(source, program.getTypeChecker()),
  );
  asyncErrorPackagePrograms.set(program, patched);
  return patched;
}

export { expressDependency, programPatchesAsyncErrors };
