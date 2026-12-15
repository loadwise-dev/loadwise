import path from 'node:path';
import bundled from 'typescript';
import { isRecord } from '../../shared/system/is-record.js';
import { realTarget } from '../../shared/system/real-target.js';
import { isPathInside } from '../../shared/system/path-inside.js';
import type { CompilerOptions, ExportDeclaration, ImportDeclaration, SourceFile, StringLiteral } from 'typescript';
import { ts } from '../../shared/analysis/compiler.js';

const defaultSubpathPackages = new Set(['lodash', 'lodash-es', '@mui/icons-material']);

function packageDirectory(filename: string, name: string): string | undefined {
  for (let directory = path.dirname(filename); ; directory = path.dirname(directory)) {
    const text = bundled.sys.readFile(path.join(directory, 'package.json'));
    if (text) {
      let manifest: unknown;
      try {
        manifest = JSON.parse(text);
      } catch {
        return;
      }
      if (isRecord(manifest) && typeof manifest.name === 'string')
        return manifest.name === name && manifest.sideEffects === false ? directory : undefined;
    }
    if (path.dirname(directory) === directory) return;
  }
}

function inPackage(root: string, file: string): boolean {
  return isPathInside(realTarget(root), realTarget(file));
}

// Every reported import proves its subpaths again, so an unchanged barrel is parsed once. The key is the text, not a
// timestamp, so a package rewritten within the clock's resolution between editor refreshes is still parsed again.
const maxParsedSources = 64;
const parsedSources = new Map<string, { text: string; source: SourceFile | undefined }>();

function readSource(filename: string): SourceFile | undefined {
  const text = bundled.sys.readFile(filename);
  if (text === undefined) return;
  const cached = parsedSources.get(filename);
  if (cached?.text === text) return cached.source;
  const parsed = bundled.createSourceFile(filename, text, bundled.ScriptTarget.Latest, true);
  const failed =
    'parseDiagnostics' in parsed && Array.isArray(parsed.parseDiagnostics) && parsed.parseDiagnostics.length > 0;
  const source = failed ? undefined : parsed;
  parsedSources.set(filename, { text, source });
  if (parsedSources.size > maxParsedSources) {
    const oldest = parsedSources.keys().next().value;
    if (oldest !== undefined) parsedSources.delete(oldest);
  }
  return source;
}

function hasExport(source: SourceFile, name: string): boolean {
  return source.statements.some((statement) => {
    if (bundled.isExportAssignment(statement)) return !statement.isExportEquals && name === 'default';
    if (bundled.isExportDeclaration(statement))
      return Boolean(
        statement.exportClause &&
        bundled.isNamedExports(statement.exportClause) &&
        statement.exportClause.elements.some((element) => element.name.text === name),
      );
    if (!bundled.canHaveModifiers(statement)) return false;
    const modifiers = bundled.getModifiers(statement);
    if (!modifiers?.some((modifier) => modifier.kind === bundled.SyntaxKind.ExportKeyword)) return false;
    if (modifiers.some((modifier) => modifier.kind === bundled.SyntaxKind.DefaultKeyword)) return name === 'default';
    if (bundled.isVariableStatement(statement))
      return statement.declarationList.declarations.some(
        (declaration) => bundled.isIdentifier(declaration.name) && declaration.name.text === name,
      );
    return (
      (bundled.isFunctionDeclaration(statement) || bundled.isClassDeclaration(statement)) &&
      statement.name?.text === name
    );
  });
}

interface BarrelSubpathContext {
  root: string;
  name: string;
  importSpecifier: StringLiteral;
  typeBarrel: SourceFile;
  reexports: readonly ExportDeclaration[];
  resolve: (specifier: string, usage: StringLiteral, runtime: boolean) => string | undefined;
}

function explicitlyExportsName(entry: ExportDeclaration, name: string): boolean {
  const clause = entry.exportClause;
  if (!clause || entry.isTypeOnly) return false;
  if (bundled.isNamespaceExport(clause)) return clause.name.text === name;
  return clause.elements.some((element) => !element.isTypeOnly && element.name.text === name);
}

function effectiveRuntimeExport(
  reexports: readonly ExportDeclaration[],
  imported: string,
  expectedExport: string,
): ExportDeclaration | undefined {
  const explicit = reexports.filter((entry) => explicitlyExportsName(entry, imported));
  if (explicit.length) {
    const [entry] = explicit;
    const clause = entry.exportClause;
    if (explicit.length !== 1 || !clause || !bundled.isNamedExports(clause)) return;
    if (
      clause.elements.some(
        (element) =>
          !element.isTypeOnly &&
          element.name.text === imported &&
          (element.propertyName ?? element.name).text === expectedExport,
      )
    )
      return entry;
    return;
  }
  if (expectedExport !== imported) return;
  // More than one star can supply an ambiguous binding. Direct named exports take precedence over all stars.
  const stars = reexports.filter((entry) => !entry.isTypeOnly && !entry.exportClause);
  if (stars.length === 1) return stars[0];
}

function runtimeTargetForExport(
  { reexports, resolve }: BarrelSubpathContext,
  imported: string,
  expectedExport: string,
): string | undefined {
  const entry = effectiveRuntimeExport(reexports, imported, expectedExport);
  if (!entry?.moduleSpecifier || entry.attributes || !bundled.isStringLiteral(entry.moduleSpecifier)) return;
  const target = resolve(entry.moduleSpecifier.text, entry.moduleSpecifier, true);
  if (target) return realTarget(target);
}

function verifiedSubpath(context: BarrelSubpathContext, imported: string): string | undefined {
  const { root, name, importSpecifier, typeBarrel, resolve } = context;
  const expectedExport = defaultSubpathPackages.has(name) ? 'default' : imported;
  const runtimeTarget = runtimeTargetForExport(context, imported, expectedExport);
  if (!runtimeTarget) return;
  for (const candidate of [`${name}/${imported}`, `${name}/${imported}.js`]) {
    const typePath = resolve(candidate, importSpecifier, false);
    const runtimePath = resolve(candidate, importSpecifier, true);
    if (!typePath || !runtimePath || !inPackage(root, typePath) || !inPackage(root, runtimePath)) continue;
    if (realTarget(runtimePath) !== runtimeTarget) continue;
    const runtimeSource = readSource(runtimePath);
    const typeSource = typePath === runtimePath ? runtimeSource : readSource(typePath);
    if (
      !runtimeSource ||
      !typeSource ||
      !hasExport(runtimeSource, expectedExport) ||
      !hasExport(typeSource, expectedExport)
    )
      continue;
    // Only a direct named re-export proves that the public declarations share a binding.
    const sameDeclaration = typeBarrel.statements.some((entry) => {
      if (
        !bundled.isExportDeclaration(entry) ||
        entry.isTypeOnly ||
        entry.attributes ||
        !entry.moduleSpecifier ||
        !bundled.isStringLiteral(entry.moduleSpecifier) ||
        !entry.exportClause ||
        !bundled.isNamedExports(entry.exportClause)
      )
        return false;
      const exportsBinding = entry.exportClause.elements.some(
        (element) =>
          !element.isTypeOnly &&
          element.name.text === imported &&
          (element.propertyName ?? element.name).text === expectedExport,
      );
      return exportsBinding && resolve(entry.moduleSpecifier.text, entry.moduleSpecifier, false) === typePath;
    });
    if (sameDeclaration) return candidate;
  }
}

function proveBarrelSubpaths(
  declaration: ImportDeclaration,
  options: CompilerOptions,
): Record<string, string> | undefined {
  if (!ts.isStringLiteral(declaration.moduleSpecifier) || declaration.attributes) return;
  const importSpecifier = declaration.moduleSpecifier;
  const name = importSpecifier.text;
  if (!defaultSubpathPackages.has(name) && name !== 'date-fns') return;
  const clause = declaration.importClause;
  const bindings = clause?.namedBindings;
  if (!bindings || !ts.isNamedImports(bindings) || clause.name || clause.isTypeOnly) return;
  const file = declaration.getSourceFile().fileName;
  const runtimeOptions = { ...options, allowJs: true, noDtsResolution: true };
  const canonicalName = (filename: string) =>
    bundled.sys.useCaseSensitiveFileNames ? filename : filename.toLowerCase();
  const directory = path.dirname(file);
  // A new proof reads the current package inventory, even when the editor reuses its program.
  const runtimeCache = bundled.createModuleResolutionCache(directory, canonicalName, runtimeOptions);
  const typeCache = bundled.createModuleResolutionCache(directory, canonicalName, options);
  function resolve(specifier: string, usage: StringLiteral, runtime: boolean) {
    const source = usage.getSourceFile();
    const containing = source.fileName;
    const settings = runtime ? runtimeOptions : options;
    const cache = runtime ? runtimeCache : typeCache;
    const impliedNodeFormat = bundled.getImpliedNodeFormatForFile(
      containing,
      cache.getPackageJsonInfoCache(),
      bundled.sys,
      settings,
    );
    const file: SourceFile = Object.assign(Object.create(source), { impliedNodeFormat });
    const mode = bundled.getModeForUsageLocation(file, usage, settings);
    const resolveMode = (resolutionMode: typeof mode) =>
      bundled.resolveModuleName(specifier, containing, settings, bundled.sys, cache, undefined, resolutionMode)
        .resolvedModule?.resolvedFileName;
    const resolved = resolveMode(mode);
    // Standalone parses lack the compiler program's package scope. Do not rely on a differing
    // conditional target when that missing context could change the selected branch.
    if (
      mode !== undefined &&
      impliedNodeFormat !== undefined &&
      mode !== impliedNodeFormat &&
      Reflect.get(source, 'packageJsonScope') === undefined &&
      resolveMode(impliedNodeFormat) !== resolved
    )
      return;
    return resolved;
  }
  try {
    const runtime = resolve(name, importSpecifier, true);
    if (!runtime) return;
    const root = packageDirectory(runtime, name);
    const barrel = root && inPackage(root, runtime) && readSource(runtime);
    if (!root || !barrel) return;
    const typeBarrelPath = resolve(name, importSpecifier, false);
    const typeBarrel = typeBarrelPath && inPackage(root, typeBarrelPath) && readSource(typeBarrelPath);
    if (!typeBarrel) return;
    // An explicit package declaration of side-effect freedom is necessary. Still reject visible
    // initialization in the barrel itself and require that its re-export points at the same file.
    const reexports = barrel.statements.filter(bundled.isExportDeclaration);
    if (reexports.length !== barrel.statements.length) return;
    const context = { root, name, importSpecifier, typeBarrel, reexports, resolve };
    const destinations: [string, string][] = [];
    for (const binding of bindings.elements) {
      if (binding.isTypeOnly) continue;
      const imported = binding.propertyName ?? binding.name;
      if (!ts.isIdentifier(imported)) return;
      const subpath = verifiedSubpath(context, imported.text);
      if (!subpath) return;
      destinations.push([imported.text, subpath]);
    }
    if (destinations.length) return Object.fromEntries(destinations);
  } catch {
    // Missing manifests, paths or source leave the finding as a manual edit.
  }
}

export { defaultSubpathPackages, proveBarrelSubpaths, readSource };
