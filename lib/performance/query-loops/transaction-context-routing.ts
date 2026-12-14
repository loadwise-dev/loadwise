import path from 'node:path';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  referencesOf,
  resolveImportedBinding,
} from '../../shared/analysis/ast-semantics.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isTypeOnlyReference } from '../../shared/analysis/ast-const-references.js';
import type {
  CallExpression,
  ExportDeclaration,
  Expression,
  Identifier,
  ImportDeclaration,
  Node,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter, SymbolAdapter } from '../../shared/types.js';

const MONGOOSE_SETTING = 'transactionAsyncLocalStorage';
const RELATIVE_EXTENSIONS = ['', '.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];
const sourceExtensions = new Map([
  ['.js', ['.ts', '.tsx']],
  ['.mjs', ['.mts']],
  ['.cjs', ['.cts']],
]);

const routedPrograms = new WeakMap<ProgramAdapter, Map<SourceFile, Map<string, boolean>>>();
const typeormDialects = new WeakMap<ProgramAdapter, TypeormDialect>();

type MongooseSetting = 'enabled' | 'disabled' | 'unknown';

function booleanSetting(node: Expression | undefined, checker: CheckerAdapter): MongooseSetting {
  let value = node && ts.skipOuterExpressions(node);
  const seen = new Set<Expression>();
  while (value && ts.isIdentifier(value)) {
    if (seen.has(value)) return 'unknown';
    seen.add(value);
    value = constInitializer(value, checker);
  }
  if (value?.kind === ts.SyntaxKind.TrueKeyword) return 'enabled';
  return value?.kind === ts.SyntaxKind.FalseKeyword ? 'disabled' : 'unknown';
}

// `Sequelize.useCLS(namespace)`.
function enablesSequelizeCls(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.length) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'useCLS') return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  const binding = importedMember(receiver, checker) ?? resolveImportedBinding(receiver, checker);
  return (
    binding?.module === 'sequelize' &&
    (binding.exported === 'Sequelize' || binding.exported === 'default' || binding.exported === '*')
  );
}

// The singleton setter accepts a setting name or an object of settings.
function mongooseSetting(node: Node, checker: CheckerAdapter): MongooseSetting | undefined {
  if (!ts.isCallExpression(node)) return;
  const setter = importedMember(node.expression, checker);
  if (setter?.module !== 'mongoose' || setter.exported !== 'set') return;
  const [setting, value] = node.arguments;
  if (!setting) return;
  const key = ts.skipOuterExpressions(setting);
  if (ts.isObjectLiteralExpression(key)) {
    const option = effectiveProperty(key, MONGOOSE_SETTING, { guardSpreadGetters: true });
    if (!option) return;
    return option !== 'unknown' && ts.isShorthandPropertyAssignment(option)
      ? booleanSetting(option.name, checker)
      : booleanSetting(
          option !== 'unknown' && ts.isPropertyAssignment(option) ? option.initializer : undefined,
          checker,
        );
  }
  if (!ts.isStringLiteralLike(key)) {
    // A computed name this call resolves to could be the setting: do not let it preserve an enabled value.
    return value ? 'unknown' : undefined;
  }
  if (key.text !== MONGOOSE_SETTING || !value) return;
  return booleanSetting(value, checker);
}

// Whether a call runs while its module loads: a bare statement, a `void` or parenthesised call, or a
// top-level variable initializer. A conditional branch, loop or function body may not run at load, so
// it cannot prove routing; an identical-looking expression inside one is ignored.
function runsWhileModuleLoads(node: Node, file: SourceFile): boolean {
  let current: Node = node;
  for (;;) {
    const parent: Node | undefined = current.parent;
    if (!parent) return false;
    if (ts.isParenthesizedExpression(parent) || ts.isVoidExpression(parent)) {
      current = parent;
      continue;
    }
    if (ts.isVariableDeclaration(parent) && parent.initializer === current) {
      const statement = parent.parent.parent;
      return ts.isVariableStatement(statement) && statement.parent === file;
    }
    return ts.isExpressionStatement(parent) && parent.parent === file;
  }
}

function fileMongooseSetting(file: SourceFile, checker: CheckerAdapter): MongooseSetting | undefined {
  if (file.isDeclarationFile || !file.text.includes(MONGOOSE_SETTING)) return;
  let effective: MongooseSetting | undefined;
  let mayDisable = false;
  (function visit(node: Node): void {
    const state = mongooseSetting(node, checker);
    if (state !== undefined) {
      if (runsWhileModuleLoads(node, file)) effective = state;
      else if (state !== 'enabled') mayDisable = true;
    }
    ts.forEachChild(node, visit);
  })(file);
  return mayDisable ? 'unknown' : effective;
}

function enablesSequelizeRouting(file: SourceFile, checker: CheckerAdapter): boolean {
  if (file.isDeclarationFile || !file.text.includes('useCLS')) return false;
  return file.statements.some((statement) => {
    let enabled = false;
    (function visit(node: Node): void {
      if (enabled) return;
      if (ts.isCallExpression(node) && enablesSequelizeCls(node, checker) && runsWhileModuleLoads(node, file)) {
        enabled = true;
        return;
      }
      ts.forEachChild(node, visit);
    })(statement);
    return enabled;
  });
}

function resolveModuleFile(
  specifier: Expression,
  fromFile: SourceFile,
  checker: CheckerAdapter,
  filesByPath: ReadonlyMap<string, SourceFile>,
): SourceFile | undefined {
  const resolved = checker.getSymbolAtLocation(specifier)?.declarations?.[0]?.getSourceFile();
  if (resolved && filesByPath.has(resolved.fileName.replaceAll('\\', '/'))) return resolved;
  if (!ts.isStringLiteral(specifier) || (!specifier.text.startsWith('./') && !specifier.text.startsWith('../'))) return;
  const baseDir = path.posix.dirname(fromFile.fileName.replaceAll('\\', '/'));
  const target = path.posix.normalize(path.posix.join(baseDir, specifier.text));
  const extension = path.posix.extname(target);
  const replacements = sourceExtensions.get(extension);
  if (replacements) {
    const stem = target.slice(0, -extension.length);
    for (const replacement of replacements) {
      const source = filesByPath.get(stem + replacement);
      if (source) return source;
    }
    return filesByPath.get(target);
  }
  for (const ext of RELATIVE_EXTENSIONS) {
    const direct = filesByPath.get(`${target}${ext}`);
    if (direct) return direct;
  }
  for (const ext of ['.ts', '.tsx', '.js', '.jsx']) {
    const index = filesByPath.get(`${target}/index${ext}`);
    if (index) return index;
  }
}

// A top-level statement or awaited dynamic import: module loading that runs at startup. A require or
// import inside a function or a conditional branch does not prove the setup module loads.
function executesOnStartup(call: CallExpression): boolean {
  let node: Node = call;
  for (;;) {
    const parent: Node | undefined = node.parent;
    if (!parent) return false;
    if (ts.isSourceFile(parent)) return true;
    if (
      !ts.isParenthesizedExpression(parent) &&
      !ts.isExpressionStatement(parent) &&
      !ts.isVariableDeclaration(parent) &&
      !ts.isVariableDeclarationList(parent) &&
      !ts.isVariableStatement(parent) &&
      !ts.isAwaitExpression(parent) &&
      !ts.isVoidExpression(parent)
    )
      return false;
    node = parent;
  }
}

// The symbol an import or export specifier aliases, or the symbol itself for a plain declaration.
function aliasedSymbol(name: Identifier, checker: CheckerAdapter): SymbolAdapter | undefined {
  const symbol = checker.getSymbolAtLocation(name);
  if (!symbol) return;
  return symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
}

// Whether TypeScript emits a runtime load for the named binding. With verbatimModuleSyntax off, a
// binding that only names a type, or a value used only in type positions, is erased.
function importRunsCode(name: Identifier, checker: CheckerAdapter): boolean {
  const target = aliasedSymbol(name, checker);
  if (!target || !(target.flags & ts.SymbolFlags.Value)) return false;
  return referencesOf(name, name.getSourceFile(), checker).some((reference) => !isTypeOnlyReference(reference));
}

// A re-export keeps the module load when it re-exports a value; a type-only re-export is erased.
function exportRunsCode(name: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(name)) return false;
  const target = aliasedSymbol(name, checker);
  return !!target && !!(target.flags & ts.SymbolFlags.Value);
}

// Whether an import declaration loads its module at runtime: side-effect and namespace loads do, and
// so do named or default bindings TypeScript does not erase.
function importRuns(statement: ImportDeclaration, checker: CheckerAdapter): boolean {
  const clause = statement.importClause;
  if (!clause) return true;
  if (clause.isTypeOnly) return false;
  if (clause.name && importRunsCode(clause.name, checker)) return true;
  const bindings = clause.namedBindings;
  if (!bindings) return false;
  if (ts.isNamespaceImport(bindings)) return importRunsCode(bindings.name, checker);
  return bindings.elements.some((element) => !element.isTypeOnly && importRunsCode(element.name, checker));
}

function exportRuns(statement: ExportDeclaration, checker: CheckerAdapter): boolean {
  if (statement.isTypeOnly) return false;
  const clause = statement.exportClause;
  if (!clause) return true;
  if (ts.isNamespaceExport(clause)) return true;
  return clause.elements.some((element) => !element.isTypeOnly && exportRunsCode(element.name, checker));
}

// `runtime` keeps only the module loads TypeScript emits; `all` counts every import declaration, so a
// module reached only through erased imports is still not mistaken for an entry that nothing imports.
interface FileImports {
  readonly runtime: readonly SourceFile[];
  readonly all: readonly SourceFile[];
}

// Both edge kinds come from one walk of the file.
function directImports(
  file: SourceFile,
  checker: CheckerAdapter,
  filesByPath: ReadonlyMap<string, SourceFile>,
): FileImports {
  const runtime: SourceFile[] = [];
  const all: SourceFile[] = [];
  const add = (specifier: Expression, runs: boolean) => {
    const target = resolveModuleFile(specifier, file, checker, filesByPath);
    if (!target || target === file) return;
    all.push(target);
    if (runs) runtime.push(target);
  };
  for (const statement of file.statements) {
    if (ts.isImportDeclaration(statement)) {
      add(statement.moduleSpecifier, importRuns(statement, checker));
    } else if (ts.isExportDeclaration(statement) && statement.moduleSpecifier) {
      add(statement.moduleSpecifier, exportRuns(statement, checker));
    }
  }
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.ImportKeyword) {
      if (node.arguments.length === 1 && ts.isStringLiteral(node.arguments[0]) && executesOnStartup(node))
        add(node.arguments[0], true);
      return;
    }
    if (
      ts.isCallExpression(node) &&
      isUnshadowedGlobal(node.expression, 'require', checker) &&
      node.arguments.length === 1 &&
      ts.isStringLiteral(node.arguments[0]) &&
      executesOnStartup(node)
    ) {
      add(node.arguments[0], true);
    }
    ts.forEachChild(node, visit);
  })(file);
  return { runtime, all };
}

interface ImportGraph {
  readonly files: readonly SourceFile[];
  readonly edges: ReadonlyMap<SourceFile, readonly SourceFile[]>;
  readonly importers: ReadonlyMap<SourceFile, readonly SourceFile[]>;
  readonly entries: readonly SourceFile[];
  readonly entryPaths: Map<SourceFile, ReadonlySet<SourceFile>>;
}

const importGraphs = new WeakMap<ProgramAdapter, ImportGraph>();

function buildImportGraph(files: readonly SourceFile[], checker: CheckerAdapter): ImportGraph {
  const filesByPath = new Map(files.map((file) => [file.fileName.replaceAll('\\', '/'), file]));
  const imports = new Map(files.map((file) => [file, directImports(file, checker, filesByPath)]));
  const edges = new Map([...imports].map(([file, found]) => [file, found.runtime]));
  const importers = new Map<SourceFile, SourceFile[]>(files.map((file) => [file, []]));
  for (const [file, targets] of edges) for (const target of targets) importers.get(target)?.push(file);
  const anyImporter = new Map<SourceFile, boolean>(files.map((file) => [file, false]));
  for (const found of imports.values()) for (const target of found.all) anyImporter.set(target, true);
  const entries = files.filter((file) => !anyImporter.get(file));
  return { files, edges, importers, entries, entryPaths: new Map() };
}

function importGraphFor(program: ProgramAdapter, checker: CheckerAdapter, sourceFile: SourceFile): ImportGraph {
  const cached = importGraphs.get(program);
  const files =
    cached?.files ??
    (program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? []).filter((file) => !file.isDeclarationFile);
  if (files.includes(sourceFile)) {
    if (cached) return cached;
    const graph = buildImportGraph(files, checker);
    importGraphs.set(program, graph);
    return graph;
  }
  return buildImportGraph([...files, sourceFile], checker);
}

// Every module reachable from `starts` through runtime module loading edges.
function reachableFiles(
  starts: Iterable<SourceFile>,
  edges: ReadonlyMap<SourceFile, readonly SourceFile[]>,
): Set<SourceFile> {
  const visited = new Set<SourceFile>(starts);
  const queue = [...visited];
  for (let index = 0; index < queue.length; index++) {
    for (const next of edges.get(queue[index]) ?? []) {
      if (visited.has(next)) continue;
      visited.add(next);
      queue.push(next);
    }
  }
  return visited;
}

// The modules an entry loads at startup, computed once per program.
function entryPath(graph: ImportGraph, entry: SourceFile): ReadonlySet<SourceFile> {
  const known = graph.entryPaths.get(entry);
  if (known) return known;
  const loaded = reachableFiles([entry], graph.edges);
  graph.entryPaths.set(entry, loaded);
  return loaded;
}

// The modules each non-test startup path loads.
interface StartupPaths {
  readonly entryLoads: readonly (readonly SourceFile[])[];
}

// A test entry imports the module instead of starting the application, so it adds no runtime path.
// Without a non-test entry no startup path is proven at all.
function startupPathsFor(sourceFile: SourceFile, graph: ImportGraph): StartupPaths {
  const importers = reachableFiles([sourceFile], graph.importers);
  const entries = graph.entries.filter(
    (entry) => importers.has(entry) && classifyExecutionContext(entry).runtime !== 'test-fixture',
  );
  return { entryLoads: entries.map((entry) => [...entryPath(graph, entry)]) };
}

// The effective Mongoose setting over the modules one startup path loads. Module order is unknown when
// separate files set different values, so only one proven enabled value with no disable counts.
function mongooseRoutingIn(files: readonly SourceFile[], checker: CheckerAdapter): boolean {
  const settings = files.map((file) => fileMongooseSetting(file, checker));
  return settings.includes('enabled') && !settings.some((state) => state === 'disabled' || state === 'unknown');
}

/** Whether the project's observable settings establish automatic transaction binding. */
function isContextRouted(library: string, context: PerformanceRuleContext, sourceFile: SourceFile): boolean {
  if (library !== 'Mongoose' && library !== 'Sequelize') return false;
  let byFile = routedPrograms.get(context.program);
  if (!byFile) routedPrograms.set(context.program, (byFile = new Map()));
  let cache = byFile.get(sourceFile);
  if (!cache) byFile.set(sourceFile, (cache = new Map()));
  const cached = cache.get(library);
  if (cached !== undefined) return cached;

  // One import graph per program: startup reachability is then a single traversal per source file
  // and one cached traversal per entry, rather than a graph rebuild for every candidate.
  const graph = importGraphFor(context.program, context.checker, sourceFile);
  const { entryLoads } = startupPathsFor(sourceFile, graph);
  // Each entry evaluates its own startup closure: a worker that loads a later module disabling the
  // setting runs without routing even when a shared module enabled it, and two entries that enable it
  // in their own setup modules still route on every path.
  const routed =
    entryLoads.length > 0 &&
    entryLoads.every((files) =>
      library === 'Mongoose'
        ? mongooseRoutingIn(files, context.checker)
        : files.some((file) => enablesSequelizeRouting(file, context.checker)),
    );
  cache.set(library, routed);
  return routed;
}

function typeormDriverType(node: Node, checker: CheckerAdapter): string | undefined {
  if ((!ts.isNewExpression(node) && !ts.isCallExpression(node)) || !node.arguments?.length) return;
  const callee = ts.skipOuterExpressions(node.expression);
  const binding = importedMember(callee, checker) ?? resolveImportedBinding(callee, checker);
  if (binding?.module !== 'typeorm' || (binding.exported !== 'DataSource' && binding.exported !== 'createConnection'))
    return;
  const options = ts.skipOuterExpressions(node.arguments[0]);
  if (!ts.isObjectLiteralExpression(options)) return;
  const typeProp = effectiveProperty(options, 'type', { guardSpreadGetters: true });
  if (!typeProp || typeProp === 'unknown' || !ts.isPropertyAssignment(typeProp)) return;
  const value = ts.skipOuterExpressions(typeProp.initializer);
  return ts.isStringLiteralLike(value) ? value.text : undefined;
}

/** The SQL comment and quoting rules of the TypeORM driver the analyzed query runs on. */
type TypeormDialect = 'mysql' | 'other' | 'unknown';

// A mixed-driver or undeclared project cannot say which rules parse a query, and the difference
// decides writes: MySQL reads `#` as a line comment while other dialects read an operator.
function typeormDriverDialect(
  program: ProgramAdapter,
  checker: CheckerAdapter,
  sourceFile: SourceFile,
): TypeormDialect {
  const cached = typeormDialects.get(program);
  if (cached !== undefined) return cached;
  const programFiles = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const files = programFiles.includes(sourceFile) ? programFiles : [...programFiles, sourceFile];
  let hasMysql = false;
  let hasNonMysql = false;
  for (const file of files) {
    if (file.isDeclarationFile || (!file.text.includes('DataSource') && !file.text.includes('createConnection')))
      continue;
    (function visit(node: Node): void {
      const driver = typeormDriverType(node, checker);
      if (driver === 'mysql' || driver === 'mariadb') hasMysql = true;
      else if (driver !== undefined) hasNonMysql = true;
      ts.forEachChild(node, visit);
    })(file);
  }
  const dialect: TypeormDialect = hasMysql && !hasNonMysql ? 'mysql' : hasNonMysql && !hasMysql ? 'other' : 'unknown';
  typeormDialects.set(program, dialect);
  return dialect;
}

// `new mongoose.Mongoose()` creates an instance with its own settings, and the package default's
// setting does not route another instance's models or transactions.
function unwrapMongooseValue(node: Expression): Expression {
  let value = ts.skipOuterExpressions(node);
  while (ts.isAwaitExpression(value)) value = ts.skipOuterExpressions(value.expression);
  return value;
}

function isMongooseConstructor(expression: Expression, checker: CheckerAdapter): boolean {
  const binding = importedMember(expression, checker) ?? resolveImportedBinding(expression, checker);
  return binding?.module === 'mongoose' && binding.exported === 'Mongoose';
}

// The instance behind a chain step: `custom.model(...)` and `custom.connection` are the instance's.
function mongooseChainReceiver(value: Expression, checker: CheckerAdapter, depth: number): boolean {
  if (ts.isCallExpression(value)) {
    const callee = ts.skipOuterExpressions(value.expression);
    return ts.isPropertyAccessExpression(callee) && separateMongooseInstance(callee.expression, checker, depth + 1);
  }
  if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))
    return separateMongooseInstance(value.expression, checker, depth + 1);
  return false;
}

function separateMongooseAlias(identifier: Identifier, checker: CheckerAdapter, depth: number): boolean {
  const symbol = checker.getSymbolAtLocation(identifier);
  const aliased = symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : undefined;
  return (aliased?.declarations ?? []).some(
    (target) =>
      !target.getSourceFile().isDeclarationFile &&
      ts.isVariableDeclaration(target) &&
      !!target.initializer &&
      separateMongooseInstance(target.initializer, checker, depth + 1),
  );
}

function separateMongooseDeclaration(
  identifier: Identifier,
  declaration: Node,
  checker: CheckerAdapter,
  depth: number,
): boolean {
  if (declaration.getSourceFile().isDeclarationFile) return false;
  if (ts.isVariableDeclaration(declaration))
    return !!declaration.initializer && separateMongooseInstance(declaration.initializer, checker, depth + 1);
  if (!ts.isImportSpecifier(declaration) && !ts.isImportClause(declaration) && !ts.isNamespaceImport(declaration))
    return false;
  return separateMongooseAlias(identifier, checker, depth);
}

function separateMongooseInstance(node: Expression, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > 4) return false;
  const value = unwrapMongooseValue(node);
  if (ts.isNewExpression(value)) return isMongooseConstructor(value.expression, checker);
  if (ts.isCallExpression(value) || ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))
    return mongooseChainReceiver(value, checker, depth);
  if (!ts.isIdentifier(value)) return false;
  return (checker.getSymbolAtLocation(value)?.declarations ?? []).some((declaration) =>
    separateMongooseDeclaration(value, declaration, checker, depth),
  );
}

/** Whether the write or the transaction it sits in provably belongs to a non-default Mongoose instance. */
function usesSeparateMongooseInstance(expressions: readonly Expression[], checker: CheckerAdapter): boolean {
  return expressions.some((expression) => separateMongooseInstance(expression, checker));
}

export { isContextRouted, typeormDriverDialect, usesSeparateMongooseInstance };
export type { TypeormDialect };
