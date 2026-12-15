import path from 'node:path';
import ts from 'typescript';
import { parse } from 'yaml';
import { introducesBinding } from '../architecture/architecture.js';
import { fileMatchImports } from '../unused/module-usage-file-match.js';
import { resolvedPath } from '../unused/module-usage-dynamic.js';
import { createWorkspaceResolver } from '../unused/unused-modules.js';
import { compilerRoots, readInside } from './exercise-compiler-context.js';
import { manifestFor, variantPattern } from './exercise-snapshot.js';
import { walkNodes } from './walk.js';
import { realDirectory } from '../../shared/project-root.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { fileKey } from '../../shared/system/file-key.js';
import { isRecord } from '../../shared/system/is-record.js';
import type {
  CallExpression,
  Expression,
  ForOfStatement,
  Identifier,
  Node,
  SignatureDeclaration,
  SourceFile,
} from 'typescript';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { EntryPoints } from '../types/entry-points.js';
import type { DeclarationUsage, DynamicLoadSite, ModuleUsage } from '../types/module-usage.js';
import type { SourceFacts } from '../types/source-facts.js';

const filesystemModules = new Set(['fs', 'node:fs']);
const utf8Encodings = new Set(['utf8', 'utf-8']);
const quotedExplanation = /^([ ]+)explanation:[ ]*"(?:\\[^\r\n]|[^"\\])*"(?=[ \t]*(?:#.*)?\r?$)/gm;
const plainContinuation = /(\r?\n)([A-Za-z][^\r\n]*)/g;

interface ExerciseEvidence {
  readonly root: string;
  readonly inventory: readonly string[];
  readonly sourceFiles: readonly string[];
  readonly facts: ReadonlyMap<string, SourceFacts>;
  readonly usages: readonly ModuleUsage[];
  readonly declarations: readonly DeclarationUsage[];
  readonly entryPoints: EntryPoints;
  readonly skipped: readonly SkippedFile[];
}

function memberCall(expression: Expression, owner: Identifier, method: string): CallExpression | undefined {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return;
  const { expression: receiver, name } = expression.expression;
  if (ts.isIdentifier(receiver) && receiver.text === owner.text && name.text === method) return expression;
}

function nodeImport(
  source: SourceFile,
  module: string,
  exported?: string,
  allowNamespace = false,
): Identifier | undefined {
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    if (statement.moduleSpecifier.text !== module || !clause || clause.isTypeOnly) continue;
    if (!exported && clause.name) return clause.name;
    if (allowNamespace && clause.namedBindings && ts.isNamespaceImport(clause.namedBindings))
      return clause.namedBindings.name;
    if (!clause.namedBindings || !ts.isNamedImports(clause.namedBindings)) continue;
    const named = clause.namedBindings.elements.find(
      (item) => !item.isTypeOnly && (item.propertyName ?? item.name).text === exported,
    );
    if (named) return named.name;
  }
}

function isUtf8(encoding: Expression): boolean {
  return ts.isStringLiteralLike(encoding) && utf8Encodings.has(encoding.text.toLowerCase());
}

function readsText(call: CallExpression, fsBinding: Identifier): CallExpression | undefined {
  const direct = memberCall(call, fsBinding, 'readFileSync');
  if (direct?.arguments.length === 2 && isUtf8(direct.arguments[1])) return direct;
  if (call.arguments.length && !(call.arguments.length === 1 && isUtf8(call.arguments[0]))) return;
  const receiver = memberCallReceiver(call, 'toString');
  const buffer = receiver && memberCall(receiver, fsBinding, 'readFileSync');
  if (buffer?.arguments.length === 1) return buffer;
}

function collectsAsText(call: CallExpression, fsBinding: Identifier, item: Identifier, directory: string): boolean {
  const filesystemRead = readsText(call, fsBinding);
  if (!filesystemRead) return false;
  const file = filesystemRead.arguments[0];
  if (!ts.isTemplateExpression(file) || file.head.text || file.templateSpans.length !== 2) return false;
  const [folder, name] = file.templateSpans;
  const location = resolvedPath(folder.expression);
  return (
    ts.isStringLiteralLike(location) &&
    location.text.replace(/^\.\//, '').replace(/\/$/, '') === directory &&
    folder.literal.text === '/' &&
    ts.isIdentifier(name.expression) &&
    name.expression.text === item.text &&
    !name.literal.text
  );
}

function memberCallReceiver(call: CallExpression, method: string): Expression | undefined {
  return ts.isPropertyAccessExpression(call.expression) && call.expression.name.text === method
    ? call.expression.expression
    : undefined;
}

function enumeratesFolder(loop: ForOfStatement, fsBinding: Identifier, directory: string): boolean {
  const enumeration = memberCall(resolvedPath(loop.expression), fsBinding, 'readdirSync');
  if (!enumeration || enumeration.arguments.length !== 1) return false;
  const location = resolvedPath(enumeration.arguments[0]);
  return ts.isStringLiteralLike(location) && location.text.replace(/^\.\//, '').replace(/\/$/, '') === directory;
}

function loopItem(loop: ForOfStatement): Identifier | undefined {
  const initializer = loop.initializer;
  if (!ts.isVariableDeclarationList(initializer)) return;
  if (initializer.declarations.length !== 1) return;
  const [declaration] = initializer.declarations;
  if (isConstDeclaration(declaration) && ts.isIdentifier(declaration.name)) return declaration.name;
}

function filesystemImport(source: SourceFile): Identifier | undefined {
  for (const module of filesystemModules) {
    const binding = nodeImport(source, module, undefined, true);
    if (binding) return binding;
  }
}

function enclosingReader(loop: ForOfStatement): SignatureDeclaration | undefined {
  for (let owner: Node = loop.parent; owner; owner = owner.parent) {
    if (ts.isFunctionLike(owner)) return owner;
  }
}

function readerName(owner: SignatureDeclaration): string | undefined {
  if (ts.isFunctionDeclaration(owner) && ts.isSourceFile(owner.parent)) {
    if (ts.getModifiers(owner)?.some(({ kind }) => kind === ts.SyntaxKind.ExportKeyword)) return owner.name?.text;
  } else if (ts.isArrowFunction(owner) && ts.isVariableDeclaration(owner.parent)) {
    const declaration = owner.parent;
    const statement = declaration.parent.parent;
    if (!ts.isVariableStatement(statement) || !ts.isSourceFile(statement.parent)) return;
    if (!isConstDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
    if (ts.getModifiers(statement)?.some(({ kind }) => kind === ts.SyntaxKind.ExportKeyword))
      return declaration.name.text;
  }
}

function parameterIsUnshadowed(owner: SignatureDeclaration, use: Identifier): boolean {
  const parameter = owner.parameters.find(
    ({ name, initializer, dotDotDotToken }) =>
      ts.isIdentifier(name) && name.text === use.text && !initializer && !dotDotDotToken,
  );
  if (!parameter) return false;
  let shadowed = false;
  walkNodes(owner, (node) => {
    if (ts.isIdentifier(node) && node.text === use.text && node !== parameter.name && introducesBinding(node))
      shadowed = true;
  });
  return !shadowed;
}

function prefixGuard(condition: Expression, item: Identifier, owner: SignatureDeclaration): string | undefined {
  const match = memberCall(ts.skipOuterExpressions(condition), item, 'startsWith');
  if (!match || match.arguments.length !== 1) return;
  const [prefix] = match.arguments;
  if (ts.isStringLiteralLike(prefix)) return prefix.text;
  // A caller-selected lesson key can select any manifest stem, followed by the variant separator.
  if (!ts.isTemplateExpression(prefix) || prefix.head.text || prefix.templateSpans.length !== 1) return;
  const [{ expression, literal }] = prefix.templateSpans;
  if (literal.text === '_' && ts.isIdentifier(expression) && parameterIsUnshadowed(owner, expression)) return '';
}

function applicablePrefix(
  call: CallExpression,
  loop: ForOfStatement,
  item: Identifier,
  owner: SignatureDeclaration,
): string | undefined {
  let prefix = '';
  for (let branch: Node = call; branch !== loop; branch = branch.parent) {
    if (ts.isFunctionLike(branch)) return;
    const parent = branch.parent;
    if (ts.isIfStatement(parent)) {
      if (parent.thenStatement !== branch) return;
      const guard = prefixGuard(parent.expression, item, owner);
      if (guard === undefined) return;
      if (guard.startsWith(prefix)) prefix = guard;
      else if (!prefix.startsWith(guard)) return;
    } else if (ts.isConditionalExpression(parent) || ts.isSwitchStatement(parent)) return;
  }
  return prefix;
}

function directLoopRead(node: Node, loop: ForOfStatement): boolean {
  for (let current: Node | undefined = node; current; current = current.parent) {
    if (current === loop) return true;
    if (ts.isFunctionLike(current)) return false;
    if (current.parent && ts.isIfStatement(current.parent) && current.parent.thenStatement === current) {
      if (ts.skipOuterExpressions(current.parent.expression).kind === ts.SyntaxKind.FalseKeyword) return false;
    }
  }
  return false;
}

function textResultUsed(call: CallExpression, loop: ForOfStatement): boolean {
  const parent = call.parent;
  if (ts.isCallExpression(parent)) return parent.arguments.some((argument) => argument === call);
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== call || !ts.isIdentifier(parent.name)) return false;
  if (!isConstDeclaration(parent)) return false;
  const statement = parent.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const name = parent.name.text;
  let used = false;
  let shadowed = false;
  walkNodes(statement.parent, (node) => {
    if (!ts.isIdentifier(node) || node.text !== name || node === parent.name) return;
    if (introducesBinding(node)) shadowed = true;
    else if (node.getStart() > parent.end && directLoopRead(node, loop)) used = true;
  });
  return used && !shadowed;
}

function readsDirectoryAsText(source: SourceFile, directory: string, imported: ReadonlySet<string>): string[] {
  const fsBinding = filesystemImport(source);
  if (!fsBinding) return [];
  let shadowedFs = false;
  const loops: ForOfStatement[] = [];
  let escaped = false;
  walkNodes(source, (node) => {
    if (ts.isForOfStatement(node)) loops.push(node);
    if (!ts.isIdentifier(node)) return;

    if (node.text !== fsBinding.text || node === fsBinding) return;
    if (introducesBinding(node)) shadowedFs = true;
    const access = node.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== node) {
      escaped = true;
      return;
    }
    if (!ts.isCallExpression(access.parent) || access.parent.expression !== access) escaped = true;
  });
  if (escaped || shadowedFs) return [];
  return loops.flatMap((loop) => {
    const owner = enclosingReader(loop);
    const name = owner && readerName(owner);
    if (!owner || !name || !imported.has(name)) return [];
    const item = loopItem(loop);
    if (!item || !enumeratesFolder(loop, fsBinding, directory)) return [];
    let shadowedItem = false;
    const prefixes: string[] = [];
    walkNodes(loop.statement, (node) => {
      if (ts.isIdentifier(node) && node.text === item.text && introducesBinding(node)) shadowedItem = true;
      if (!ts.isCallExpression(node) || !collectsAsText(node, fsBinding, item, directory)) return;
      const prefix = applicablePrefix(node, loop, item, owner);
      if (prefix !== undefined && textResultUsed(node, loop)) prefixes.push(prefix);
    });
    return shadowedItem ? [] : prefixes;
  });
}

function textReaderPrefixes(
  root: string,
  directory: string,
  facts: ReadonlyMap<string, SourceFacts>,
  usages: readonly ModuleUsage[],
): string[] {
  const prefixes: string[] = [];
  for (const [file, sourceFacts] of facts) {
    if (!sourceFacts.runtimeFolders.includes(directory)) continue;
    const imported = new Set(
      usages.flatMap(({ imports }) =>
        imports.flatMap(({ to, names }) => (to === file && names !== 'all' ? names : [])),
      ),
    );
    if (!imported.size) continue;
    const text = readInside(root, path.join(root, file), 'Exercise reader');
    if (!text) continue;
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    prefixes.push(...readsDirectoryAsText(source, directory, imported));
  }
  return prefixes;
}

function manifestIds(text: string): Set<number> | undefined {
  try {
    const manifest: unknown = parse(text, { maxAliasCount: 0 });
    if (!isRecord(manifest) || !Array.isArray(manifest.fixes)) return new Set();
    return new Set(
      manifest.fixes.flatMap((fix: unknown) =>
        isRecord(fix) &&
        typeof fix.id === 'number' &&
        Number.isSafeInteger(fix.id) &&
        typeof fix.explanation === 'string'
          ? [fix.id]
          : [],
      ),
    );
  } catch {
    // A parser error must never count as evidence that an ID is listed.
  }
}

function alignedExplanations(text: string): string {
  // Some YAML readers accept a quoted explanation wrapped at column one. Limit compatibility
  // to prose inside an otherwise closed explanation and still require a complete YAML parse.
  return text.replaceAll(quotedExplanation, (explanation, indentation: string) =>
    explanation.replaceAll(plainContinuation, (line, newline: string, prose: string) =>
      /:[ \t]/.test(prose) ? line : newline + indentation + '  ' + prose,
    ),
  );
}

function consumedSources({ sourceFiles, usages, declarations, entryPoints }: ExerciseEvidence) {
  const consumed = new Set(entryPoints.operatorScripts.commands);
  const workspace = createWorkspaceResolver(
    new Set(sourceFiles),
    entryPoints.workspacePackages,
    entryPoints.workspaceEntries,
  );
  const directories = [...entryPoints.workspacePackages.values()];
  for (const { to } of fileMatchImports(sourceFiles, usages, directories)) consumed.add(to);
  for (const { to } of entryPoints.siblingUsages) consumed.add(to);
  for (const { imports, reexports, unresolved } of [...usages, ...declarations]) {
    for (const { to } of imports) consumed.add(to);
    for (const { to } of reexports) consumed.add(to);
    for (const { specifier } of unresolved) {
      const target = workspace.resolveSpecifier(specifier);
      if (target) consumed.add(target);
    }
  }
  for (const [index, usage] of usages.entries())
    if (usage.executable || usage.exportEquals) consumed.add(sourceFiles[index]);
  return consumed;
}

function importedCall(call: Expression, binding: Identifier): call is CallExpression {
  return ts.isCallExpression(call) && ts.isIdentifier(call.expression) && call.expression.text === binding.text;
}

function normalNpmPackageLoad(
  call: CallExpression,
  createRequire: Identifier,
  pathBinding: Identifier,
  execSync: Identifier,
): boolean {
  if (!ts.isIdentifier(call.expression) || call.arguments.length !== 1) return false;
  if (!importedCall(resolvedPath(call.expression), createRequire)) return false;
  const join = memberCall(call.arguments[0], pathBinding, 'join');
  if (join?.arguments.length !== 2) return false;
  const [base, name] = join.arguments;
  if (!ts.isStringLiteralLike(name) || !/^(?:@[a-z0-9-]+\/)?[a-z0-9][a-z0-9._-]*$/.test(name.text)) return false;
  const basename = path.posix.basename(name.text);
  if (variantPattern.test(basename) || variantPattern.test(basename + '.js')) return false;
  const resolved = resolvedPath(base);
  if (!ts.isCallExpression(resolved) || resolved.arguments.length) return false;
  const command = memberCallReceiver(resolved, 'trim');
  if (command === undefined || !importedCall(command, execSync)) return false;
  return Boolean(
    command.arguments[0] && ts.isStringLiteralLike(command.arguments[0]) && command.arguments[0].text === 'npm root -g',
  );
}

// The package manager's global package directory and a fixed bare package name identify a package
// load, even when npm's configured prefix is relocated. Relative filenames remain unproven.
function isGlobalPackageLoad(root: string, file: string, site: DynamicLoadSite): boolean {
  if (site.directory || !/(?:^|\/)scripts\//.test(file)) return false;
  const text = readInside(root, path.join(root, file), 'Package loader');
  if (!text) return false;
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const createRequire = nodeImport(source, 'node:module', 'createRequire');
  const pathBinding = nodeImport(source, 'node:path');
  const execSync = nodeImport(source, 'node:child_process', 'execSync');
  if (!createRequire || !pathBinding || !execSync) return false;
  const trusted = new Set([createRequire, pathBinding, execSync]);
  const names = new Set([...trusted].map((binding) => binding.text));
  let shadowed = false;
  let found = false;
  walkNodes(source, (node) => {
    if (ts.isIdentifier(node) && names.has(node.text) && !trusted.has(node) && introducesBinding(node)) shadowed = true;
    if (!ts.isCallExpression(node)) return;
    const position = source.getLineAndCharacterOfPosition(node.getStart(source));
    if (position.line + 1 === site.line && position.character + 1 === site.column) {
      found ||= normalNpmPackageLoad(node, createRequire, pathBinding, execSync);
    }
  });
  return found && !shadowed;
}

function projectDynamicLoads({ usages, sourceFiles, root }: ExerciseEvidence): DynamicLoadSite[] {
  return usages.flatMap(({ dynamicUnresolved }, index) =>
    dynamicUnresolved.filter((site) => !site.fileMatch && !isGlobalPackageLoad(root, sourceFiles[index], site)),
  );
}

function duplicateSites(finding: Finding): readonly Finding[] {
  const related: readonly Finding[] = Array.isArray(finding.related) ? finding.related : [];
  return [finding, ...related];
}

function exerciseManifestLookup(root: string, inventory: readonly string[]) {
  const known = new Set(inventory);
  const strict = new Map<string, Set<number> | undefined>();
  const compatible = new Map<string, Set<number> | undefined>();
  return (file: string, allowQuotedContinuation = false) => {
    const variant = manifestFor(file);
    if (!variant || !known.has(variant.manifest)) return;
    const filename = path.join(root, variant.manifest);
    if (!strict.has(filename)) {
      const text = readInside(root, filename, 'Exercise metadata');
      strict.set(filename, text === undefined ? undefined : manifestIds(text));
    }
    let ids = strict.get(filename);
    if (!ids && allowQuotedContinuation) {
      if (!compatible.has(filename)) {
        const text = readInside(root, filename, 'Exercise metadata');
        const aligned = text === undefined ? undefined : alignedExplanations(text);
        compatible.set(filename, aligned === undefined || aligned === text ? undefined : manifestIds(aligned));
      }
      ids = compatible.get(filename);
    }
    if (ids?.has(variant.id)) return { directory: variant.directory, lessonSize: ids.size };
  };
}

function manifestedExerciseSources(
  groups: readonly Finding[],
  lookup: ReturnType<typeof exerciseManifestLookup>,
  entryPoints: EntryPoints,
) {
  const manifested = new Map<string, string>();
  const files = new Set(groups.flatMap((finding) => duplicateSites(finding).map(({ file }) => file)));
  for (const file of files) {
    if (!file) continue;
    const candidate = lookup(file);
    if (candidate && candidate.lessonSize >= 2 && entryPoints.isPrivateApplication(file))
      manifested.set(file, candidate.directory);
  }
  return manifested;
}

function skippedOutsideExercises(
  skipped: readonly SkippedFile[],
  directory: string,
  lookup: ReturnType<typeof exerciseManifestLookup>,
): boolean {
  return skipped.some(({ file }) => lookup(file, true)?.directory !== directory);
}

function contextualizeExerciseDuplicates(
  findings: Finding[],
  evidence: ExerciseEvidence,
  snapshotIsCurrent: () => boolean,
): void {
  const { facts, inventory, skipped, entryPoints } = evidence;
  const groups = findings.filter(
    (finding) => finding.ruleId === 'duplicate-implementation' && !finding.contextualReason,
  );
  if (!groups.length) return;
  const root = realDirectory(evidence.root);
  const lookup = exerciseManifestLookup(root, inventory);
  const manifested = manifestedExerciseSources(groups, lookup, entryPoints);
  if (!manifested.size) return;
  const readers = new Map<string, string[]>();
  for (const directory of new Set(manifested.values())) {
    if (skippedOutsideExercises(skipped, directory, lookup)) continue;
    const prefixes = textReaderPrefixes(root, directory, facts, evidence.usages);
    if (prefixes.length) readers.set(directory, prefixes);
  }
  if (!readers.size) return;
  const roots = compilerRoots(root, inventory);
  if (!roots) return;
  const consumed = consumedSources(evidence);
  const dynamics = projectDynamicLoads({ ...evidence, root });
  function isExercise(file: string): boolean {
    const directory = manifested.get(file);
    return (
      directory !== undefined &&
      readers.get(directory)?.some((prefix) => path.posix.basename(file).startsWith(prefix)) === true &&
      !roots?.has(fileKey(path.join(root, file))) &&
      !consumed.has(file) &&
      !entryPoints.isExecutableEntryPoint(file) &&
      !dynamics.some((site) => !site.directory || site.directory === '.' || file.startsWith(site.directory + '/'))
    );
  }
  const contextual = groups.filter((finding) => {
    const sites = duplicateSites(finding);
    const exercises = sites.flatMap(({ file }) => (file !== undefined && isExercise(file) ? [file] : []));
    return new Set(exercises).size >= 2 && sites.length - exercises.length <= 1;
  });
  if (!contextual.length || !snapshotIsCurrent()) return;
  for (const finding of contextual)
    finding.contextualReason = 'Documented exercise variants account for this duplicate group.';
}

export { contextualizeExerciseDuplicates };
export type { ExerciseEvidence };
