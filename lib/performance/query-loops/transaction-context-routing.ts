import path from 'node:path';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  resolveImportedBinding,
} from '../../shared/analysis/ast-semantics.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { ts } from '../engine/compiler.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const MONGOOSE_SETTING = 'transactionAsyncLocalStorage';
const RELATIVE_EXTENSIONS = ['', '.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];

const routedPrograms = new WeakMap<ProgramAdapter, Map<SourceFile, Map<string, boolean>>>();
const mysqlTypeormPrograms = new WeakMap<ProgramAdapter, boolean>();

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
  const [setting, value] = node.arguments;
  if (!setting) return;
  const key = ts.skipOuterExpressions(setting);
  let state: MongooseSetting;
  if (ts.isObjectLiteralExpression(key)) {
    const option = effectiveProperty(key, MONGOOSE_SETTING, { guardSpreadGetters: true });
    if (!option) return;
    state =
      option !== 'unknown' && ts.isShorthandPropertyAssignment(option)
        ? booleanSetting(option.name, checker)
        : booleanSetting(
            option !== 'unknown' && ts.isPropertyAssignment(option) ? option.initializer : undefined,
            checker,
          );
  } else {
    if (!ts.isStringLiteralLike(key) || key.text !== MONGOOSE_SETTING || !value) return;
    state = booleanSetting(value, checker);
  }
  const setter = importedMember(node.expression, checker);
  if (setter?.module === 'mongoose' && setter.exported === 'set') return state;
}

function fileMongooseSetting(file: SourceFile, checker: CheckerAdapter): MongooseSetting | undefined {
  if (file.isDeclarationFile || !file.text.includes(MONGOOSE_SETTING)) return;
  let effective: MongooseSetting | undefined;
  let mayDisable = false;
  (function visit(node: Node): void {
    const state = mongooseSetting(node, checker);
    if (state !== undefined) {
      const parent = node.parent;
      if (ts.isExpressionStatement(parent) && parent.parent === file) effective = state;
      else if (state !== 'enabled') mayDisable = true;
    }
    ts.forEachChild(node, visit);
  })(file);
  return mayDisable ? 'unknown' : effective;
}

function enablesSequelizeRouting(file: SourceFile, checker: CheckerAdapter): boolean {
  if (file.isDeclarationFile || !file.text.includes('useCLS')) return false;
  return file.statements.some(
    (statement) =>
      ts.isExpressionStatement(statement) &&
      enablesSequelizeCls(ts.skipOuterExpressions(statement.expression), checker),
  );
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
  for (const ext of RELATIVE_EXTENSIONS) {
    const direct = filesByPath.get(`${target}${ext}`);
    if (direct) return direct;
  }
  for (const ext of ['.ts', '.tsx', '.js', '.jsx']) {
    const index = filesByPath.get(`${target}/index${ext}`);
    if (index) return index;
  }
}

// A module load runs on startup only when it is part of an unconditional top-level statement: a
// require inside a function or a conditional branch does not prove the setup module loads.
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
      !ts.isVariableStatement(parent)
    )
      return false;
    node = parent;
  }
}

function directImports(
  file: SourceFile,
  checker: CheckerAdapter,
  filesByPath: ReadonlyMap<string, SourceFile>,
): SourceFile[] {
  const imported: SourceFile[] = [];
  const add = (specifier: Expression) => {
    const target = resolveModuleFile(specifier, file, checker, filesByPath);
    if (target && target !== file) imported.push(target);
  };
  for (const statement of file.statements) {
    if (ts.isImportDeclaration(statement) && !statement.importClause?.isTypeOnly) add(statement.moduleSpecifier);
    else if (ts.isExportDeclaration(statement) && !statement.isTypeOnly && statement.moduleSpecifier)
      add(statement.moduleSpecifier);
  }
  (function visit(node: Node): void {
    if (
      ts.isCallExpression(node) &&
      isUnshadowedGlobal(node.expression, 'require', checker) &&
      node.arguments.length === 1 &&
      ts.isStringLiteral(node.arguments[0]) &&
      executesOnStartup(node)
    ) {
      add(node.arguments[0]);
    }
    ts.forEachChild(node, visit);
  })(file);
  return imported;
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
  const edges = new Map(files.map((file) => [file, directImports(file, checker, filesByPath)]));
  const importers = new Map<SourceFile, SourceFile[]>(files.map((file) => [file, []]));
  for (const [file, targets] of edges) for (const target of targets) importers.get(target)?.push(file);
  const entries = files.filter((file) => importers.get(file)?.length === 0);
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

// Modules that load whenever `sourceFile` loads and, for a shared module, on the startup path of every
// non-test entry that loads it. Setup loaded on only some of those paths cannot prove routing for a
// transaction that can run under any of them.
function startupFilesFor(sourceFile: SourceFile, graph: ImportGraph): SourceFile[] {
  const importers = reachableFiles([sourceFile], graph.importers);
  // A test entry imports the module instead of starting the application, so it adds no runtime path.
  const entries = graph.entries.filter(
    (entry) => importers.has(entry) && classifyExecutionContext(entry).runtime !== 'test-fixture',
  );
  if (entries.length === 0) return [...reachableFiles(importers, graph.edges)];
  let common: Set<SourceFile> | undefined;
  for (const entry of entries) {
    const loaded = entryPath(graph, entry);
    if (common === undefined) {
      common = new Set(loaded);
      continue;
    }
    for (const file of common) if (!loaded.has(file)) common.delete(file);
    if (common.size <= 1) break;
  }
  return [...(common ?? [])];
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
  const files = startupFilesFor(sourceFile, graph);
  let routed: boolean;
  if (library === 'Mongoose') {
    const settings = files.map((file) => fileMongooseSetting(file, context.checker));
    // Module startup order is unknown when separate files set different values.
    routed = settings.includes('enabled') && !settings.some((state) => state === 'disabled' || state === 'unknown');
  } else {
    routed = files.some((file) => enablesSequelizeRouting(file, context.checker));
  }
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

/** Whether the project's TypeORM configuration is known to use a MySQL or MariaDB driver. */
function isMysqlTypeormDriver(program: ProgramAdapter, checker: CheckerAdapter, sourceFile: SourceFile): boolean {
  const cached = mysqlTypeormPrograms.get(program);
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
  const result = hasMysql && !hasNonMysql;
  mysqlTypeormPrograms.set(program, result);
  return result;
}

export { isContextRouted, isMysqlTypeormDriver };
