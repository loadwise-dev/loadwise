// Ties the functions `security.models` declares to the code that uses them. A use matches through
// the type checker: the import it came from, the file that import resolves to, or the declaration
// its symbol leads to, so aliases, namespace imports and re-exports all reach the same declaration.
// A name alone never matches.
import path from 'node:path';
import { ts } from '../shared/analysis/compiler.js';
import { importedMember } from '../shared/analysis/ast-semantics.js';
import { declaredTypeImport, moduleName, stripExpression } from './bindings.js';
import { isProjectSource } from './taint/summaries.js';
import { isProjectPath, modelGroups } from '../shared/project-models.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import type { Expression, Node, SourceFile, SyntaxKind } from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SinkKind } from '../shared/types.js';
import type { ModelGroup, ModelTarget, SecurityModels, ValidatorResult } from '../shared/project-models.js';

/** A declaration of any group; `kinds`, `argument` and `safeWhen` exist only where the group has them. */
interface DeclaredTarget extends ModelTarget {
  kinds?: readonly SinkKind[];
  argument?: number;
  safeWhen?: ValidatorResult;
}

interface DeclaredModel {
  group: ModelGroup;
  target: DeclaredTarget;
  /** `module#export` or `module#export.method`, as the config names it. */
  name: string;
  /** Where the config declares it, such as `security.models.sanitizers[0]`. */
  configPath: string;
}

interface ProjectModels {
  has(group: ModelGroup): boolean;
  /** The declarations of `group` that `reference`, a callee or a passed value, stands for. */
  declaredAt(reference: Expression, group: ModelGroup): readonly DeclaredModel[];
  /** Text one of which a file must contain to use a declaration of `group`. */
  needles(group: ModelGroup): readonly string[];
}

// Barrels re-exporting barrels deeper than this are not followed; the declaration can name the
// defining file instead.
const maxReExportDepth = 4;
const sourceExtension = /(?:\.d)?\.[cm]?[jt]sx?$/;
const installedPackage = /[/\\]node_modules[/\\]((?:@[^/\\]+[/\\])?[^/\\]+)/g;
const noModels: readonly DeclaredModel[] = [];

// A project file by its path without extension or `/index`, so `./src/urls`, `./src/urls.ts` and
// `./src/urls/index.ts` name the same module.
function projectModuleKey(fileName: string): string {
  const modulePath = normalizeSlashes(path.resolve(fileName))
    .replace(sourceExtension, '')
    .replace(/\/index$/, '');
  return 'file:' + (process.platform === 'win32' ? modulePath.toLowerCase() : modulePath);
}

// Where a declaration lives: its package when installed, otherwise its project file.
function homeOf(sourceFile: SourceFile): string {
  const packages = [...sourceFile.fileName.matchAll(installedPackage)];
  const innermost = packages.at(-1)?.[1];
  return innermost ? moduleName(normalizeSlashes(innermost)) : projectModuleKey(sourceFile.fileName);
}

function identityKey(home: string, name: string, member?: string): string {
  return JSON.stringify([home, name, member ?? null]);
}

function hasModifier(node: Node, kind: SyntaxKind): boolean {
  return ts.canHaveModifiers(node) && (ts.getModifiers(node) ?? []).some((modifier) => modifier.kind === kind);
}

function staticName(name: Node | undefined): string | undefined {
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

// The class, interface, type alias or `const` object a member belongs to.
function ownerName(owner: Node): string | undefined {
  if (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner)) return owner.name?.text;
  if (ts.isTypeLiteralNode(owner)) return ts.isTypeAliasDeclaration(owner.parent) ? owner.parent.name.text : undefined;
  if (!ts.isObjectLiteralExpression(owner) && !ts.isClassExpression(owner)) return;
  let value: Node = owner;
  while (ts.isOuterExpression(value.parent)) value = value.parent;
  const variable = value.parent;
  return ts.isVariableDeclaration(variable) && variable.initializer === value ? staticName(variable.name) : undefined;
}

function memberNameOf(declaration: Node): string | undefined {
  if (
    ts.isMethodDeclaration(declaration) ||
    ts.isMethodSignature(declaration) ||
    ts.isPropertyDeclaration(declaration) ||
    ts.isPropertySignature(declaration) ||
    ts.isPropertyAssignment(declaration) ||
    ts.isShorthandPropertyAssignment(declaration)
  )
    return staticName(declaration.name);
}

// Whether `statement` is one its module exports under `name`. A same-named function, class or
// variable inside another function, or one the module keeps to itself, is not the declared export.
// A top-level declaration in a declaration file counts as exported: an `export =` file and an ambient
// module export what they declare, and such a file has no function bodies to shadow a name in.
function exportedAs(statement: Node, name: string): boolean {
  const container = statement.parent;
  if (!ts.isSourceFile(container) && !ts.isModuleBlock(container)) return false;
  if (statement.getSourceFile().isDeclarationFile) return true;
  const isDefault = hasModifier(statement, ts.SyntaxKind.DefaultKeyword);
  if (hasModifier(statement, ts.SyntaxKind.ExportKeyword) && isDefault === (name === 'default')) return true;
  return ts.isSourceFile(container) && name !== 'default' && listedExport(container, name);
}

// `export { check }` in the declaring file, under the same name.
function listedExport(file: SourceFile, name: string): boolean {
  return file.statements.some(
    (statement) =>
      ts.isExportDeclaration(statement) &&
      !statement.moduleSpecifier &&
      !statement.isTypeOnly &&
      !!statement.exportClause &&
      ts.isNamedExports(statement.exportClause) &&
      statement.exportClause.elements.some(
        (element) => element.name.text === name && (element.propertyName ?? element.name).text === name,
      ),
  );
}

// The statement that declares an owner `ownerName` names: the class or interface, the type alias, or
// the variable statement of a `const` object.
function ownerStatement(owner: Node): Node | undefined {
  if (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner)) return owner;
  if (ts.isTypeLiteralNode(owner)) return owner.parent;
  const variable = ts.findAncestor(owner, ts.isVariableDeclaration);
  return variable && ts.isVariableDeclarationList(variable.parent) ? variable.parent.parent : undefined;
}

// The names a declaration can be declared under: `[export]` or `[owner, method]`.
function declaredNames(declaration: Node): [name: string, member?: string][] {
  if (ts.isExportAssignment(declaration))
    return ts.isSourceFile(declaration.parent) || ts.isModuleBlock(declaration.parent) ? [['default']] : [];
  if (ts.isFunctionDeclaration(declaration) || ts.isClassDeclaration(declaration)) {
    const names: [string][] = [];
    if (declaration.name && exportedAs(declaration, declaration.name.text)) names.push([declaration.name.text]);
    if (hasModifier(declaration, ts.SyntaxKind.DefaultKeyword) && exportedAs(declaration, 'default'))
      names.push(['default']);
    return names;
  }
  if (ts.isVariableDeclaration(declaration)) {
    const name = staticName(declaration.name);
    const statement = ts.isVariableDeclarationList(declaration.parent) ? declaration.parent.parent : undefined;
    return name && statement && exportedAs(statement, name) ? [[name]] : [];
  }
  const member = memberNameOf(declaration);
  const owner = member && ownerName(declaration.parent);
  const statement = owner && ownerStatement(declaration.parent);
  return member && owner && statement && exportedAs(statement, owner) ? [[owner, member]] : [];
}

interface ImportSite {
  specifier: Expression;
  exported: string;
}

// `check` in `import { check } from './urls'`, `urls.check` after `import * as urls`, or a default
// import: the module specifier node and the export the reference stands for.
function importSite(reference: Expression, checker: CheckerAdapter): ImportSite | undefined {
  const root = ts.isPropertyAccessExpression(reference) ? stripExpression(reference.expression) : reference;
  if (!ts.isIdentifier(root)) return;
  const declaration = checker.getSymbolAtLocation(root)?.declarations?.[0];
  if (!declaration) return;
  if (ts.isNamespaceImport(declaration)) {
    const clause = declaration.parent;
    if (!ts.isPropertyAccessExpression(reference) || clause.isTypeOnly) return;
    return { specifier: clause.parent.moduleSpecifier, exported: reference.name.text };
  }
  if (ts.isPropertyAccessExpression(reference)) return;
  if (ts.isImportSpecifier(declaration)) {
    const clause = declaration.parent.parent;
    if (declaration.isTypeOnly || clause.isTypeOnly) return;
    return {
      specifier: clause.parent.moduleSpecifier,
      exported: (declaration.propertyName ?? declaration.name).text,
    };
  }
  if (ts.isImportClause(declaration) && !declaration.isTypeOnly)
    return { specifier: declaration.parent.moduleSpecifier, exported: 'default' };
}

// The file a module specifier resolves to: the checker gives the module's symbol, whose declaration
// is the source file. Undefined for a package that is not installed.
function resolvedModule(specifier: Expression, checker: CheckerAdapter): SourceFile | undefined {
  const declaration = checker.getSymbolAtLocation(specifier)?.declarations?.[0];
  return declaration && ts.isSourceFile(declaration) ? declaration : undefined;
}

function exportsLocally(file: SourceFile, exported: string): boolean {
  return file.statements.some((statement) => {
    if (ts.isExportDeclaration(statement))
      return (
        !statement.moduleSpecifier &&
        !!statement.exportClause &&
        ts.isNamedExports(statement.exportClause) &&
        statement.exportClause.elements.some((element) => element.name.text === exported)
      );
    if (!hasModifier(statement, ts.SyntaxKind.ExportKeyword)) return false;
    if (ts.isVariableStatement(statement))
      return statement.declarationList.declarations.some((declaration) => staticName(declaration.name) === exported);
    return (
      (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) && statement.name?.text === exported
    );
  });
}

// A declaration may name a barrel: `export { check } from './urls'` and `export * from './urls'`
// lead to the file that defines the export, which is where a use's symbol resolves to.
function reExportedFrom(
  file: SourceFile,
  exported: string,
  checker: CheckerAdapter,
  depth = 0,
): [home: string, name: string][] {
  if (depth >= maxReExportDepth) return [];
  const named: [string, string][] = [];
  const starred: [string, string][][] = [];
  for (const statement of file.statements) {
    if (!ts.isExportDeclaration(statement) || !statement.moduleSpecifier || statement.isTypeOnly) continue;
    const clause = statement.exportClause;
    const element =
      clause && ts.isNamedExports(clause)
        ? clause.elements.find((candidate) => candidate.name.text === exported && !candidate.isTypeOnly)
        : undefined;
    // `export * as group from` exports a namespace, not the names inside it.
    if (clause && !element) continue;
    const original = element ? (element.propertyName ?? element.name).text : exported;
    if (!element && exported === 'default') continue;
    const target = resolvedModule(statement.moduleSpecifier, checker);
    if (!target) continue;
    const origins: [string, string][] = element || exportsLocally(target, original) ? [[homeOf(target), original]] : [];
    origins.push(...reExportedFrom(target, original, checker, depth + 1));
    if (element) named.push(...origins);
    else if (origins.length) starred.push(origins);
  }
  // An export the file names itself, declared there or re-exported by name, hides `export *`; a name
  // two `export *` statements both provide is ambiguous, and the module exports neither.
  if (named.length || exportsLocally(file, exported)) return named;
  return starred.length === 1 ? starred[0] : [];
}

function projectSources(program: ProgramAdapter): readonly SourceFile[] {
  return (program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []).filter(isProjectSource);
}

// `./src/urls/index.ts` -> `urls`: the part of a module path an import of it always spells.
function moduleBaseName(module: string): string {
  const segments = module.replace(sourceExtension, '').split('/');
  if (segments.at(-1) === 'index') segments.pop();
  return segments.at(-1) ?? module;
}

function describe(target: ModelTarget): string {
  return `${target.module}#${target.export}${target.method ? '.' + target.method : ''}`;
}

function createProjectModels(program: ProgramAdapter, declared: SecurityModels, root: string): ProjectModels {
  const checker = program.getTypeChecker();
  const entries = new Map<ModelGroup, DeclaredModel[]>();
  for (const group of modelGroups) {
    const targets: readonly DeclaredTarget[] = declared[group] ?? [];
    const models = targets.map((target, index) => ({
      group,
      target,
      name: describe(target),
      configPath: `security.models.${group}[${index}]`,
    }));
    if (models.length) entries.set(group, models);
  }

  let sourcesByModule: Map<string, SourceFile> | undefined;
  function projectFile(moduleKey: string): SourceFile | undefined {
    if (!sourcesByModule) {
      sourcesByModule = new Map();
      for (const source of projectSources(program)) sourcesByModule.set(projectModuleKey(source.fileName), source);
    }
    return sourcesByModule.get(moduleKey);
  }

  // Built on first use: following a barrel's re-exports needs the program's files.
  const indexes = new Map<ModelGroup, Map<string, DeclaredModel[]>>();
  function indexOf(group: ModelGroup): Map<string, DeclaredModel[]> | undefined {
    const models = entries.get(group);
    if (!models) return;
    let index = indexes.get(group);
    if (index) return index;
    index = new Map();
    for (const model of models) {
      const { module, export: exported, method } = model.target;
      const home = isProjectPath(module) ? projectModuleKey(path.resolve(root, module)) : moduleName(module);
      const barrel = isProjectPath(module) ? projectFile(home) : undefined;
      const homes: [string, string][] = [[home, exported]];
      if (barrel) homes.push(...reExportedFrom(barrel, exported, checker));
      for (const [origin, name] of homes) {
        const key = identityKey(origin, name, method);
        index.set(key, [...(index.get(key) ?? []), model]);
      }
    }
    indexes.set(group, index);
    return index;
  }

  // The identities of the declaration a symbol leads to, through import aliases and re-exports.
  function declarationKeys(name: Node): string[] {
    const symbol = checker.getSymbolAtLocation(name);
    const target = symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
    return (target?.declarations ?? []).flatMap((declaration) => {
      const home = homeOf(declaration.getSourceFile());
      return declaredNames(declaration).map(([declaredName, member]) => identityKey(home, declaredName, member));
    });
  }

  // The identities of an imported value: the specifier as written, and the file it resolves to.
  function importKeys(reference: Expression, member?: string): string[] {
    const keys: string[] = [];
    const written = importedMember(reference, checker);
    if (written?.exported) keys.push(identityKey(written.module, written.exported, member));
    const site = importSite(reference, checker);
    const file = site && resolvedModule(site.specifier, checker);
    if (site && file) keys.push(identityKey(homeOf(file), site.exported, member));
    return keys;
  }

  const keysByReference = new WeakMap<Node, string[]>();
  function keysOf(reference: Expression): string[] {
    const cached = keysByReference.get(reference);
    if (cached) return cached;
    const keys: string[] = [];
    if (ts.isIdentifier(reference)) keys.push(...importKeys(reference), ...declarationKeys(reference));
    if (ts.isPropertyAccessExpression(reference)) {
      const owner = stripExpression(reference.expression);
      const method = reference.name.text;
      keys.push(...importKeys(reference), ...declarationKeys(reference.name));
      // `Policy.allows(...)` on an imported class or object, and `this.policy.allows(...)` on a value
      // whose declared type is imported.
      if (ts.isIdentifier(owner)) keys.push(...importKeys(owner, method));
      const ownerType = declaredTypeImport(owner, checker);
      if (ownerType?.exported) keys.push(identityKey(ownerType.module, ownerType.exported, method));
    }
    keysByReference.set(reference, keys);
    return keys;
  }

  return {
    has: (group) => entries.has(group),
    declaredAt(reference, group) {
      const index = indexOf(group);
      if (!index) return noModels;
      const value = stripExpression(reference);
      if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return noModels;
      const matched = new Set<DeclaredModel>();
      for (const key of keysOf(value)) for (const model of index.get(key) ?? []) matched.add(model);
      return matched.size ? [...matched] : noModels;
    },
    needles(group) {
      return (entries.get(group) ?? []).map(({ target }) => {
        if (target.method) return target.method;
        // A default import is named by the importer, so only the module's own name is sure to appear.
        return target.export === 'default' ? moduleBaseName(target.module) : target.export;
      });
    },
  };
}

export { createProjectModels, projectSources };
export type { DeclaredModel, ProjectModels };
