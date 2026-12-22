import path from 'node:path';
import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { noteUnreadable } from '../../shared/reporting/coverage-notes.js';
import { schemaInventory } from '../schema/context.js';
import { findProjectRoot } from '../../shared/nearest-project-root.js';
import type {
  CallExpression,
  ExportDeclaration,
  Expression,
  FunctionDeclaration,
  Identifier,
  ImportDeclaration,
  Node,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, Finding, ProgramAdapter } from '../../shared/types.js';
import { parseJsonFile } from '../../shared/system/read-json.js';

/** What the tooling check reads from package.json. */
interface PackageManifest {
  private?: boolean;
  exports?: unknown;
  scripts?: Record<string, unknown>;
}

type NamedFunction = FunctionDeclaration & { name: Identifier };

/**
 * Per project: schema-mode flags of each package, each folder's project root, and the verdict per
 * function.
 */
interface SchemaToolingState {
  packageModes: Map<string, Set<string>>;
  rootByDirectory: Map<string, string>;
  entryUses: Map<Node, boolean>;
}

interface ToolingUseInput {
  owner: NamedFunction;
  root: string;
  modes: ReadonlySet<string>;
  program: ProgramAdapter;
  checker: CheckerAdapter;
  state: SchemaToolingState;
}

const schemaFlag = /^GENERATE_(?:[A-Z0-9]+_)*SCHEMA$/;
const schemaModeInScript = /(?:^|\s)(GENERATE_(?:[A-Z0-9]+_)*SCHEMA)=(?:true|'true'|"true")(?=\s|$)/g;
const dynamicModuleAccess = /\b(?:require|import)\s*\(/;
const fullProjects = new WeakMap<ProgramAdapter, SchemaToolingState>();

// A partial file list or one member of a project-reference graph cannot prove that all uses are
// tooling calls.
function enableSchemaTooling(program: ProgramAdapter): void {
  fullProjects.set(program, { packageModes: new Map(), rootByDirectory: new Map(), entryUses: new Map() });
}

function rootFor(source: SourceFile, state: SchemaToolingState): string {
  const directory = path.dirname(source.fileName);
  const known = state.rootByDirectory.get(directory);
  if (known !== undefined) return known;
  const root = findProjectRoot(directory);
  state.rootByDirectory.set(directory, root);
  return root;
}

function configuredModes(root: string, state: SchemaToolingState): ReadonlySet<string> {
  const known = state.packageModes.get(root);
  if (known) return known;
  const modes = new Set<string>();
  try {
    const manifest: PackageManifest = parseJsonFile(path.join(root, 'package.json'));
    if (manifest.private === true && manifest.exports == null) {
      for (const script of Object.values(manifest.scripts ?? {})) {
        if (typeof script !== 'string') continue;
        for (const [, flag] of script.matchAll(schemaModeInScript)) modes.add(flag);
      }
    }
  } catch (error) {
    // A package without a readable tooling declaration keeps normal advisories; only a missing file
    // is expected.
    noteUnreadable({
      error,
      location: path.join(root, 'package.json'),
      consequence: 'kept normal advisories for that package',
    });
  }
  state.packageModes.set(root, modes);
  return modes;
}

function envMode(condition: Expression, checker: CheckerAdapter): { flag: string; negative: boolean } | undefined {
  const test = unwrap(condition);
  const negative = ts.isPrefixUnaryExpression(test) && test.operator === ts.SyntaxKind.ExclamationToken;
  const access = negative ? unwrap(test.operand) : test;
  if (!ts.isPropertyAccessExpression(access) || access.questionDotToken || !schemaFlag.test(access.name.text)) return;
  const env = access.expression;
  if (
    !ts.isPropertyAccessExpression(env) ||
    env.questionDotToken ||
    env.name.text !== 'env' ||
    !ts.isIdentifier(env.expression) ||
    env.expression.text !== 'process'
  )
    return;
  const declarations = checker.getSymbolAtLocation(env.expression)?.declarations ?? [];
  if (declarations.some((declaration: Node) => !declaration.getSourceFile().isDeclarationFile)) return;
  return { flag: access.name.text, negative };
}

function branchCallee(branch: Statement): Identifier | undefined {
  if (ts.isBlock(branch)) {
    if (branch.statements.length !== 1) return;
    branch = branch.statements[0];
  }
  if (!ts.isExpressionStatement(branch)) return;
  let call = unwrap(branch.expression);
  if (ts.isAwaitExpression(call) || ts.isVoidExpression(call)) call = unwrap(call.expression);
  if (ts.isCallExpression(call) && !call.questionDotToken && ts.isIdentifier(call.expression)) return call.expression;
}

function resolveDeclaration(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const parent = identifier.parent;
  let symbol =
    ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
      ? checker.getShorthandAssignmentValueSymbol(parent)
      : checker.getSymbolAtLocation(identifier);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  return symbol?.valueDeclaration;
}

function isDynamicModuleCall(node: Node): node is CallExpression {
  if (!ts.isCallExpression(node)) return false;
  const callee = unwrap(node.expression);
  return callee.kind === ts.SyntaxKind.ImportKeyword || (ts.isIdentifier(callee) && callee.text === 'require');
}

function accessesModuleDynamically(source: SourceFile): boolean {
  if (!dynamicModuleAccess.test(source.text)) return false;
  function find(node: Node): true | undefined {
    if (isDynamicModuleCall(node)) return true;
    return ts.forEachChild(node, find);
  }
  return ts.forEachChild(source, find) === true;
}

// Files a dynamic require/import() reaches; `*` when the specifier cannot be resolved statically.
// A bare package specifier (e.g. 'node:path') cannot reach a project file.
function dynamicModuleTargets(source: SourceFile, checker: CheckerAdapter): Set<string> {
  const targets = new Set<string>();
  if (!dynamicModuleAccess.test(source.text)) return targets;
  function find(node: Node): void {
    if (isDynamicModuleCall(node)) {
      const [specifier] = node.arguments;
      if (specifier && ts.isStringLiteralLike(specifier)) {
        const target = checker.getSymbolAtLocation(specifier)?.declarations?.find(ts.isSourceFile);
        if (target) targets.add(target.fileName);
        else if (/^[./]/.test(specifier.text)) targets.add(anyExport);
      } else targets.add(anyExport);
    }
    ts.forEachChild(node, find);
  }
  find(source);
  return targets;
}

function usesOnlyKnownCalls(
  owner: NamedFunction,
  calls: ReadonlySet<Identifier>,
  source: SourceFile,
  checker: CheckerAdapter,
): boolean {
  const ownerSource = owner.getSourceFile();
  const names = new Set<string>([owner.name.text]);
  const bindings = new Set<Node>([owner.name, ...calls]);
  for (const statement of source.statements) {
    if (!(ts.isImportDeclaration(statement) || ts.isExportDeclaration(statement)) || !statement.moduleSpecifier)
      continue;
    const referencesOwner = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations?.includes(ownerSource);
    if (!referencesOwner) continue;
    if (ts.isExportDeclaration(statement)) return false;
    const defaultName = statement.importClause?.name;
    if (defaultName && resolveDeclaration(defaultName, checker) === owner) return false;
    const named = statement.importClause?.namedBindings;
    if (!named) continue;
    if (!ts.isNamedImports(named)) return false;
    for (const specifier of named.elements) {
      if (specifier.isTypeOnly || resolveDeclaration(specifier.name, checker) !== owner) continue;
      names.add(specifier.name.text);
      bindings.add(specifier.name);
      if (specifier.propertyName) bindings.add(specifier.propertyName);
    }
  }

  function escape(node: Node): true | undefined {
    if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference)) return true;
    if (
      ts.isIdentifier(node) &&
      names.has(node.text) &&
      !bindings.has(node) &&
      resolveDeclaration(node, checker) === owner
    )
      return true;
    return ts.forEachChild(node, escape);
  }
  return !ts.forEachChild(source, escape);
}

function findToolingUse({ owner, root, modes, program, checker, state }: ToolingUseInput): boolean {
  const allFiles = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const files = allFiles.filter(
    (source) => !source.isDeclarationFile && !/[/\\]node_modules[/\\]/.test(source.fileName),
  );
  const calls = new Set<Identifier>();
  for (const source of files) {
    if (!source.text.includes('GENERATE_') || rootFor(source, state) !== root) continue;
    const entryStatements = source.statements.filter(
      (statement: Statement) =>
        !ts.isImportDeclaration(statement) &&
        !ts.isFunctionDeclaration(statement) &&
        !ts.isTypeAliasDeclaration(statement) &&
        !ts.isInterfaceDeclaration(statement),
    );
    if (entryStatements.length !== 1) continue;
    const [entry] = entryStatements;
    if (!ts.isIfStatement(entry) || !entry.elseStatement) continue;
    const mode = envMode(entry.expression, checker);
    if (!mode || !modes.has(mode.flag)) continue;
    const tooling = branchCallee(mode.negative ? entry.elseStatement : entry.thenStatement);
    const runtime = branchCallee(mode.negative ? entry.thenStatement : entry.elseStatement);
    if (tooling && runtime && resolveDeclaration(tooling, checker) === owner) calls.add(tooling);
  }
  return (
    calls.size > 0 &&
    files.every((source) => !accessesModuleDynamically(source) && usesOnlyKnownCalls(owner, calls, source, checker))
  );
}

function isNamedFunction(node: Node): node is NamedFunction {
  return ts.isFunctionDeclaration(node) && node.name !== undefined;
}

function runsOnlyInSchemaTooling(owner: Node, program: ProgramAdapter, checker: CheckerAdapter): boolean {
  const state = fullProjects.get(program);
  if (!state || !isNamedFunction(owner) || !ts.isSourceFile(owner.parent)) return false;
  const known = state.entryUses.get(owner);
  if (known !== undefined) return known;
  const root = rootFor(owner.parent, state);
  const modes = configuredModes(root, state);
  const result = modes.size > 0 && findToolingUse({ owner, root, modes, program, checker, state });
  state.entryUses.set(owner, result);
  const toolingFunctionsByFile = schemaInventory()?.toolingFunctions;
  if (result && toolingFunctionsByFile) {
    const names = toolingFunctionsByFile.get(owner.parent.fileName) ?? new Set<string>();
    names.add(owner.name.text);
    toolingFunctionsByFile.set(owner.parent.fileName, names);
  }
  return result;
}

const schemaToolingReason = 'Only called from the project’s configured schema-generation branch; assess tooling time.';

/** Per file: how many programs reference each exported name; `*` stands for any name. */
type ProgramUses = Map<string, Map<string, number>>;

const anyExport = '*';

function importedNames(statement: Statement): string[] {
  if (ts.isImportDeclaration(statement)) {
    const clause = statement.importClause;
    if (clause?.isTypeOnly) return [];
    const named = clause?.namedBindings;
    if (clause?.name || (named && !ts.isNamedImports(named))) return [anyExport];
    return named
      ? named.elements
          .filter((element) => !element.isTypeOnly)
          .map((element) => (element.propertyName ?? element.name).text)
      : [];
  }
  if (!ts.isExportDeclaration(statement) || statement.isTypeOnly) return [];
  const exports = statement.exportClause;
  if (!exports || !ts.isNamedExports(exports)) return [anyExport];
  return exports.elements
    .filter((element) => !element.isTypeOnly)
    .map((element) => (element.propertyName ?? element.name).text);
}

function namesUsedPerFile(
  files: readonly SourceFile[],
  checker: CheckerAdapter,
  resolveKey: (file: string) => string,
): Map<string, Set<string>> {
  const used = new Map<string, Set<string>>();
  const addUse = (file: string, name: string) => {
    const names = used.get(file) ?? new Set<string>();
    names.add(name);
    used.set(file, names);
  };
  const addDynamicUses = (source: SourceFile) => {
    for (const target of dynamicModuleTargets(source, checker)) {
      for (const file of target === anyExport ? files.map((other) => other.fileName) : [target])
        addUse(resolveKey(file), anyExport);
    }
  };
  files.forEach(addDynamicUses);
  const references = files.flatMap((source) => source.statements.filter(isModuleReference));
  const specifiers = references.map((statement) => statement.moduleSpecifier);
  // One compiler request resolves every specifier instead of one round trip per statement.
  const symbols =
    checker.getSymbolsAtLocations && specifiers.length
      ? checker.getSymbolsAtLocations(specifiers)
      : specifiers.map((specifier) => checker.getSymbolAtLocation(specifier));
  references.forEach((statement, index) => {
    const target = symbols[index]?.declarations?.find(ts.isSourceFile);
    if (!target) return;
    for (const name of importedNames(statement)) addUse(resolveKey(target.fileName), name);
  });
  return used;
}

type ModuleReference = (ImportDeclaration | ExportDeclaration) & { moduleSpecifier: Expression };

function isModuleReference(statement: Statement): statement is ModuleReference {
  return (ts.isImportDeclaration(statement) || ts.isExportDeclaration(statement)) && !!statement.moduleSpecifier;
}

/**
 * Whether a scan can mark schema-tooling findings: only the performance analyzer reports them, so other
 * checkers skip the per-program import inventory.
 */
function analyzesSchemaTooling(analyzers: readonly { pillar: string }[] | undefined): boolean {
  return !analyzers || analyzers.some(({ pillar }) => pillar === 'performance');
}

/**
 * For programs created one by one while configs are visited: records each program's imports and enables
 * schema tooling while no project reference has been seen, then clears the reason from shared files.
 */
function schemaToolingTracker(tracks: boolean, resolveKey: (file: string) => string) {
  const programsForFile: ProgramUses = new Map();
  let enabled = false;
  // Decided in scan order, so a program scanned on a worker thread is recorded as the serial scan would record it.
  function plan(usesReferences: boolean): { recordsFiles: boolean; enables: boolean } {
    if (!tracks) return { recordsFiles: false, enables: false };
    // References never turn off again, so once they arrive with no program enabled, none will be.
    const recordsFiles = !usesReferences || enabled;
    if (!usesReferences) enabled = true;
    return { recordsFiles, enables: !usesReferences };
  }
  return {
    plan,
    record(program: ProgramAdapter, usesReferences: boolean): void {
      const { recordsFiles, enables } = plan(usesReferences);
      if (recordsFiles) recordProgramFiles(program, programsForFile, resolveKey);
      if (enables) enableSchemaTooling(program);
    },
    /** Adds the uses a worker thread recorded for one program. */
    addUses(uses: Iterable<readonly [string, Iterable<readonly [string, number]>]>): void {
      for (const [file, names] of uses) {
        const counts = programsForFile.get(file) ?? new Map<string, number>();
        for (const [name, count] of names) counts.set(name, (counts.get(name) ?? 0) + count);
        programsForFile.set(file, counts);
      }
    },
    clear: (findings: Iterable<Finding>) => clearMultiProgramSchemaToolingReason(findings, programsForFile, resolveKey),
  };
}

function recordProgramFiles(
  program: ProgramAdapter,
  programsForFile: ProgramUses,
  resolveKey: (file: string) => string,
): void {
  const allFiles = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const files = allFiles.filter(
    (source) => !source.isDeclarationFile && !/[/\\]node_modules[/\\]/.test(source.fileName),
  );
  const used = namesUsedPerFile(files, program.getTypeChecker(), resolveKey);
  for (const [file, names] of used) {
    const counts = programsForFile.get(file) ?? new Map<string, number>();
    for (const name of names.has(anyExport) ? [anyExport] : names) counts.set(name, (counts.get(name) ?? 0) + 1);
    programsForFile.set(file, counts);
  }
}

// A file shared with another program is only a tooling-only use when no other program references
// the same generator; a program that reads other exports of the file does not call it.
function clearMultiProgramSchemaToolingReason(
  findings: Iterable<Finding>,
  programsForFile: ProgramUses,
  resolveKey: (file: string) => string,
): void {
  const toolingFunctions = new Map<string, Set<string>>();
  for (const [file, names] of schemaInventory()?.toolingFunctions ?? []) toolingFunctions.set(resolveKey(file), names);
  for (const finding of findings) {
    if (finding.contextualReason !== schemaToolingReason || !finding.file) continue;
    const key = resolveKey(finding.file);
    const counts = programsForFile.get(key);
    const wildcard = counts?.get(anyExport) ?? 0;
    const shared = [...(toolingFunctions.get(key) ?? [])].some((name) => (counts?.get(name) ?? 0) + wildcard > 1);
    if (shared || !toolingFunctions.has(key)) delete finding.contextualReason;
  }
}

export {
  analyzesSchemaTooling,
  clearMultiProgramSchemaToolingReason,
  enableSchemaTooling,
  recordProgramFiles,
  runsOnlyInSchemaTooling,
  schemaToolingReason,
  schemaToolingTracker,
};
