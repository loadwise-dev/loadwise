import path from 'node:path';
import ts from 'typescript';
import { parse } from 'yaml';
import { introducesBinding } from '../architecture/architecture.js';
import { resolvedPath } from '../unused/module-usage-dynamic.js';
import { walkNodes } from './walk.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { readBoundedSource } from '../../shared/system/component-source.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import { isRecord } from '../../shared/system/is-record.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import type { CallExpression, Expression, ForOfStatement, Identifier, SourceFile } from 'typescript';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { EntryPoints } from '../types/entry-points.js';
import type { DeclarationUsage, DynamicLoadSite, ModuleUsage } from '../types/module-usage.js';
import type { SourceFacts } from '../types/source-facts.js';

const variantPattern = /^([\w-]+)_([1-9]\d{0,2})(_correct)?\.[cm]?[jt]sx?$/;
const configPattern = /(?:^|\/)(?:tsconfig|jsconfig)(?:\.[^/]+)?\.json$/i;
const maxFiles = 5000;
const maxConfigs = 12;
const noInputs = 18003;

interface ExerciseEvidence {
  readonly completeScope: boolean;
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

function nodeImport(source: SourceFile, module: string, exported?: string): Identifier | undefined {
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    if (statement.moduleSpecifier.text !== module || !clause || clause.isTypeOnly) continue;
    if (!exported && clause.name) return clause.name;
    if (!clause.namedBindings || !ts.isNamedImports(clause.namedBindings)) continue;
    const named = clause.namedBindings.elements.find(
      (item) => !item.isTypeOnly && (item.propertyName ?? item.name).text === exported,
    );
    if (named) return named.name;
  }
}

function collectsAsText(call: CallExpression, fsBinding: Identifier, item: Identifier, directory: string): boolean {
  const read = call.arguments.length === 0 && memberCallReceiver(call, 'toString');
  const filesystemRead = read && memberCall(read, fsBinding, 'readFileSync');
  if (!filesystemRead || filesystemRead.arguments.length !== 1) return false;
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

function readsDirectoryAsText(source: SourceFile, directory: string): boolean {
  const fsBinding = nodeImport(source, 'node:fs');
  if (!fsBinding) return false;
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
  if (escaped || shadowedFs) return false;
  return loops.some((loop) => {
    const item = loopItem(loop);
    if (!item || !enumeratesFolder(loop, fsBinding, directory)) return false;
    let shadowedItem = false;
    let found = false;
    walkNodes(loop.statement, (node) => {
      if (ts.isIdentifier(node) && node.text === item.text && introducesBinding(node)) shadowedItem = true;
      if (!found && ts.isCallExpression(node)) found = collectsAsText(node, fsBinding, item, directory);
    });
    return found && !shadowedItem;
  });
}

function readInside(root: string, file: string, description: string): string | undefined {
  try {
    if (!isPathInsideOrEqual(root, path.resolve(file))) return;
    if (!isPathInsideOrEqual(root, ts.sys.realpath?.(file) ?? file)) return;
    return readBoundedSource(file, description);
  } catch {
    // Missing, linked outside the project, or non-regular evidence cannot justify contextual review.
  }
}

function hasTextReader(root: string, directory: string, facts: ReadonlyMap<string, SourceFacts>): boolean {
  for (const [file, sourceFacts] of facts) {
    if (!sourceFacts.runtimeFolders.includes(directory)) continue;
    const text = readInside(root, path.join(root, file), 'Exercise reader');
    if (!text) continue;
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    if (readsDirectoryAsText(source, directory)) return true;
  }
  return false;
}

function manifestIds(text: string): Set<number> {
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
    return new Set();
  }
}

function manifestFor(file: string) {
  const match = variantPattern.exec(path.posix.basename(file));
  if (!match) return;
  return {
    directory: path.posix.dirname(file),
    manifest: path.posix.join(path.posix.dirname(file), match[1] + '.info.yml'),
    id: Number(match[2]),
  };
}

function compilerRoots(root: string, inventory: readonly string[]): Set<string> | undefined {
  const configs = inventory.filter((file) => configPattern.test(file));
  if (!configs.includes('tsconfig.json') || configs.length > maxConfigs) return;
  const known = new Set(configs.map((file) => path.resolve(root, file)));
  const files = new Set<string>();
  let complete = true;
  const host: ts.ParseConfigFileHost = {
    ...ts.sys,
    readFile: (file) => readInside(root, file, 'Exercise compiler configuration'),
    readDirectory(directory, extensions, excludes, includes, depth) {
      const staysInside = [directory, ...(includes ?? []).map((entry) => path.resolve(directory, entry))].every(
        (entry) => isPathInsideOrEqual(root, entry),
      );
      if (!staysInside) {
        complete = false;
        return [];
      }
      return ts.sys.readDirectory(directory, extensions, excludes, includes, depth);
    },
    onUnRecoverableConfigFileDiagnostic() {
      complete = false;
    },
  };
  for (const config of known) {
    const parsed = ts.getParsedCommandLineOfConfigFile(config, {}, host);
    if (!complete || !parsed || parsed.errors.some((diagnostic) => diagnostic.code !== noInputs)) return;
    if (
      parsed.projectReferences?.some((reference) => !known.has(path.resolve(ts.resolveProjectReferencePath(reference))))
    )
      return;
    for (const filename of parsed.fileNames) files.add(normalizeSlashes(path.relative(root, filename)));
  }
  return files;
}

function consumedSources({ sourceFiles, usages, declarations, entryPoints }: ExerciseEvidence) {
  const consumed = new Set(entryPoints.operatorScripts.commands);
  for (const { to } of entryPoints.siblingUsages) consumed.add(to);
  for (const { imports, reexports } of [...usages, ...declarations]) {
    for (const { to } of imports) consumed.add(to);
    for (const { to } of reexports) consumed.add(to);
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
    dynamicUnresolved.filter((site) => !isGlobalPackageLoad(root, sourceFiles[index], site)),
  );
}

function duplicateSites(finding: Finding): readonly Finding[] {
  const related: readonly Finding[] = Array.isArray(finding.related) ? finding.related : [];
  return [finding, ...related];
}

function manifestedExerciseSources(groups: readonly Finding[], { root, inventory, entryPoints }: ExerciseEvidence) {
  const known = new Set(inventory);
  const manifested = new Map<string, string>();
  const manifestCache = new Map<string, Set<number>>();
  const files = new Set(groups.flatMap((finding) => duplicateSites(finding).map(({ file }) => file)));
  for (const file of files) {
    if (!file || !entryPoints.isPrivateApplication(file)) continue;
    const candidate = manifestFor(file);
    if (!candidate || !known.has(candidate.manifest)) continue;
    let ids = manifestCache.get(candidate.manifest);
    if (!ids) {
      ids = manifestIds(readInside(root, path.join(root, candidate.manifest), 'Exercise metadata') ?? '');
      manifestCache.set(candidate.manifest, ids);
    }
    if (ids.size >= 2 && ids.has(candidate.id)) manifested.set(file, candidate.directory);
  }
  return manifested;
}

function skippedOutsideExercises(
  skipped: readonly SkippedFile[],
  directory: string,
  known: ReadonlySet<string>,
): boolean {
  return skipped.some(({ file }) => {
    const variant = manifestFor(file);
    return !variant || variant.directory !== directory || !known.has(variant.manifest);
  });
}

function contextualizeExerciseDuplicates(findings: Finding[], evidence: ExerciseEvidence): void {
  const { root, facts, inventory, skipped, entryPoints } = evidence;
  if (!evidence.completeScope || inventory.length > maxFiles) return;
  const groups = findings.filter(
    (finding) => finding.ruleId === 'duplicate-implementation' && !finding.contextualReason,
  );
  const manifested = manifestedExerciseSources(groups, evidence);
  if (!manifested.size) return;
  const known = new Set(inventory);
  const readers = new Set<string>();
  for (const directory of new Set(manifested.values())) {
    if (skippedOutsideExercises(skipped, directory, known)) continue;
    if (hasTextReader(root, directory, facts)) readers.add(directory);
  }
  if (!readers.size) return;
  const roots = compilerRoots(root, inventory);
  if (!roots) return;
  const consumed = consumedSources(evidence);
  const dynamics = projectDynamicLoads(evidence);
  function isExercise(file: string): boolean {
    const directory = manifested.get(file);
    return (
      directory !== undefined &&
      readers.has(directory) &&
      !roots?.has(file) &&
      !consumed.has(file) &&
      !entryPoints.isDeclaredEntryPoint(file) &&
      !dynamics.some((site) => !site.directory || site.directory === '.' || file.startsWith(site.directory + '/'))
    );
  }
  for (const finding of groups) {
    const sites = duplicateSites(finding);
    const exercises = sites.filter(({ file }) => file !== undefined && isExercise(file)).length;
    if (exercises >= 2 && sites.length - exercises <= 1) {
      finding.contextualReason = 'Documented exercise variants account for this duplicate group.';
    }
  }
}

export { contextualizeExerciseDuplicates };
export type { ExerciseEvidence };
