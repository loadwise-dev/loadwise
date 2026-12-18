// Suggests a `security.models` entry when several false-positive verdicts for a rule the models cover go through
// the same project helper. The suggestion is only text for a person to review: nothing here writes a config.
import fs from 'node:fs';
import path from 'node:path';
import * as ts from 'typescript';
import { coveredRules } from '../../security/project-model-coverage.js';
import { ruleSinkKinds } from '../../security/project-model-barriers.js';
import { normalizeSlashes } from '../system/posix-path.js';
import { findProjectRoot } from '../fix/history-store.js';
import { listVerdicts } from './remembered-verdicts.js';
import type { ModelGroup } from '../project-models.js';
import type { SinkKind } from '../types.js';

/** A place a false-positive verdict's trace passes through: an absolute file and a one-based line. */
interface TraceSite {
  file: string;
  line: number;
}

/** One false-positive verdict and the places its trace passes through, the flagged line included. */
interface FalsePositiveVerdict {
  ruleId: string;
  sites: readonly TraceSite[];
}

interface ModelSuggestion {
  group: ModelGroup;
  /** The object to paste into `security.models.<group>`. */
  entry: { module: string; export: string; kinds?: SinkKind[] };
  verdicts: number;
  ruleIds: string[];
}

/** Verdicts through one helper needed before it is worth suggesting; fewer may be coincidence. */
const minimumVerdicts = 3;
// Sink kinds of the rules ruleSinkKinds leaves to the kind the rule traces under.
const tracedKindByRule: Readonly<Record<string, SinkKind>> = {
  'command-injection': 'shell',
  'path-traversal': 'path',
  'ssrf-request-url': 'url',
  'reflected-xss-response': 'html',
  'xpath-injection': 'xpath',
  'code-injection': 'code',
  'template-injection': 'template',
  'zip-slip-extraction': 'archive-path',
};
const sourceExtension = /\.[cm]?[jt]sx?$/;
const moduleExtensions = ['.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];
const maxVariableHops = 3;

interface ModelFor {
  group: ModelGroup;
  kind?: SinkKind;
}

function modelFor(ruleId: string): ModelFor | undefined {
  const covered = coveredRules.get(ruleId);
  if (covered) return { group: covered.group };
  const kind = ruleSinkKinds.has(ruleId) ? ruleSinkKinds.get(ruleId) : tracedKindByRule[ruleId];
  return kind ? { group: 'sanitizers', kind } : undefined;
}

interface ImportedName {
  module: string;
  /** The exported name, `default`, or `*` for a namespace import. */
  exported: string;
}

function importedNames(source: ts.SourceFile): Map<string, ImportedName> {
  const names = new Map<string, ImportedName>();
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    if (!clause || clause.isTypeOnly) continue;
    const module = statement.moduleSpecifier.text;
    if (clause.name) names.set(clause.name.text, { module, exported: 'default' });
    const bindings = clause.namedBindings;
    if (bindings && ts.isNamespaceImport(bindings)) names.set(bindings.name.text, { module, exported: '*' });
    if (!bindings || !ts.isNamedImports(bindings)) continue;
    for (const element of bindings.elements.filter((candidate) => !candidate.isTypeOnly))
      names.set(element.name.text, { module, exported: (element.propertyName ?? element.name).text });
  }
  return names;
}

function lineOf(source: ts.SourceFile, node: ts.Node): number {
  return source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1;
}

// The calls that start on `line`, and the calls that build the local variables those lines read, a few hops back.
// A variable is followed to the declaration its name binds to, so a same-named one elsewhere is not.
function callsReaching(file: ParsedFile, line: number): ts.CallExpression[] {
  const { source, checker } = file;
  const calls: ts.CallExpression[] = [];
  const visited = new Set<ts.Node>();
  function visit(region: ts.Node, atLine: number | undefined, hops: number): void {
    (function walk(node: ts.Node): void {
      if (atLine !== undefined && lineOf(source, node) > atLine && !ts.isSourceFile(node)) return;
      if (ts.isCallExpression(node) && (atLine === undefined || lineOf(source, node) === atLine)) calls.push(node);
      if (ts.isIdentifier(node) && hops < maxVariableHops) followVariable(node, hops);
      ts.forEachChild(node, walk);
    })(region);
  }
  function followVariable(identifier: ts.Identifier, hops: number): void {
    const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || declaration.getSourceFile() !== source) return;
    if (!declaration.initializer || visited.has(declaration)) return;
    visited.add(declaration);
    visit(declaration.initializer, undefined, hops + 1);
  }
  (function findLine(node: ts.Node): void {
    if (
      ts.isStatement(node) &&
      !ts.isBlock(node) &&
      lineOf(source, node) <= line &&
      source.getLineAndCharacterOfPosition(node.getEnd()).line + 1 >= line &&
      !isContainer(node)
    ) {
      visit(node, line, 0);
      return;
    }
    ts.forEachChild(node, findLine);
  })(source);
  return calls;
}

// Statements that hold other statements are searched through rather than read as a whole.
function isContainer(statement: ts.Statement): boolean {
  return (
    ts.isFunctionDeclaration(statement) ||
    ts.isClassDeclaration(statement) ||
    ts.isIfStatement(statement) ||
    ts.isForStatement(statement) ||
    ts.isForOfStatement(statement) ||
    ts.isForInStatement(statement) ||
    ts.isWhileStatement(statement) ||
    ts.isTryStatement(statement) ||
    ts.isModuleDeclaration(statement)
  );
}

function projectModule(fromFile: string, specifier: string, projectRoot: string): string | undefined {
  if (!specifier.startsWith('.')) return;
  const target = path.resolve(path.dirname(fromFile), specifier).replace(sourceExtension, '');
  const exists = [
    target,
    ...moduleExtensions.map((extension) => target + extension),
    ...moduleExtensions.map((extension) => path.join(target, 'index' + extension)),
  ].some((candidate) => fs.statSync(candidate, { throwIfNoEntry: false })?.isFile());
  const relative = normalizeSlashes(path.relative(projectRoot, target));
  if (!exists || relative.startsWith('..') || path.isAbsolute(relative) || relative.split('/').includes('node_modules'))
    return;
  return './' + relative;
}

/** A file and a checker over it alone, enough to tell which declaration each name in it binds to. */
interface ParsedFile {
  source: ts.SourceFile;
  checker: ts.TypeChecker;
}

const bindingOptions: ts.CompilerOptions = { noLib: true, noResolve: true, allowJs: true, types: [] };

function bindingChecker(source: ts.SourceFile): ts.TypeChecker {
  const host = ts.createCompilerHost(bindingOptions);
  const isSource = (fileName: string) => path.resolve(fileName) === path.resolve(source.fileName);
  host.getSourceFile = (fileName) => (isSource(fileName) ? source : undefined);
  host.fileExists = isSource;
  return ts.createProgram({ rootNames: [source.fileName], options: bindingOptions, host }).getTypeChecker();
}

const filesByPath = new Map<string, ParsedFile | undefined>();
function parsed(file: string): ParsedFile | undefined {
  if (!filesByPath.has(file)) {
    try {
      const source = ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest, true);
      filesByPath.set(file, { source, checker: bindingChecker(source) });
    } catch {
      filesByPath.set(file, undefined);
    }
  }
  return filesByPath.get(file);
}

// Whether `name` binds to one of the file's imports rather than a local that shadows it.
function bindsToImport(name: ts.Identifier, checker: ts.TypeChecker): boolean {
  const declaration = checker.getSymbolAtLocation(name)?.declarations?.[0];
  return (
    !!declaration &&
    (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration) || ts.isNamespaceImport(declaration))
  );
}

interface HelperCall {
  module: string;
  export: string;
}

/** The helpers imported from this project that the code at `site` calls. */
function helperCallsAt(site: TraceSite, projectRoot: string): HelperCall[] {
  const file = parsed(site.file);
  if (!file) return [];
  const { source, checker } = file;
  const imports = importedNames(source);
  const helpers: HelperCall[] = [];
  for (const call of callsReaching(file, site.line)) {
    const callee = call.expression;
    const namespaced = ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.expression);
    const name = ts.isIdentifier(callee) ? callee : namespaced ? callee.expression : undefined;
    const imported = name && bindsToImport(name, checker) ? imports.get(name.text) : undefined;
    if (!imported) continue;
    const exported = imported.exported === '*' ? (namespaced ? callee.name.text : undefined) : imported.exported;
    const module = exported && projectModule(site.file, imported.module, projectRoot);
    if (module && exported && !ts.isIdentifier(callee) === (imported.exported === '*'))
      helpers.push({ module, export: exported });
  }
  return helpers;
}

/** The entries to review, for helpers that at least `minimumVerdicts` false-positive verdicts go through. */
function suggestModels(verdicts: readonly FalsePositiveVerdict[], projectRoot: string): ModelSuggestion[] {
  const groups = new Map<string, { suggestion: ModelSuggestion }>();
  for (const verdict of verdicts) {
    const model = modelFor(verdict.ruleId);
    if (!model) continue;
    const helpers = new Map(
      verdict.sites
        .flatMap((site) => helperCallsAt(site, projectRoot))
        .map((helper) => [`${helper.module}#${helper.export}`, helper]),
    );
    for (const [key, helper] of helpers) {
      const groupKey = `${model.group}\0${key}`;
      const found = groups.get(groupKey) ?? {
        suggestion: {
          group: model.group,
          entry: { module: helper.module, export: helper.export },
          verdicts: 0,
          ruleIds: [],
        },
      };
      groups.set(groupKey, found);
      found.suggestion.verdicts++;
      if (!found.suggestion.ruleIds.includes(verdict.ruleId)) found.suggestion.ruleIds.push(verdict.ruleId);
      if (model.kind)
        found.suggestion.entry.kinds = [...new Set([...(found.suggestion.entry.kinds ?? []), model.kind])];
    }
  }
  return [...groups.values()]
    .map(({ suggestion }) => suggestion)
    .filter((suggestion) => suggestion.verdicts >= minimumVerdicts)
    .sort((left, right) => right.verdicts - left.verdicts || left.entry.module.localeCompare(right.entry.module));
}

/** The false-positive verdicts saved for `project`, each at its flagged line; `extraSites` adds known trace steps. */
function savedFalsePositives(
  project: string,
  extraSites: ReadonlyMap<string, readonly TraceSite[]> = new Map(),
): FalsePositiveVerdict[] {
  const root = findProjectRoot(project);
  return listVerdicts(project)
    .filter(({ status, line }) => status === 'false-positive' && line !== undefined)
    .map(({ ruleId, file, line }) => {
      const flagged = { file: path.resolve(root, file), line: line ?? 0 };
      return { ruleId, sites: [flagged, ...(extraSites.get(siteKey(ruleId, flagged)) ?? [])] };
    });
}

/** Identifies a flagged line, so trace steps found in a scan attach to the saved verdict for it. */
function siteKey(ruleId: string, site: TraceSite): string {
  return [ruleId, path.resolve(site.file), site.line].join('\0');
}

function formatSuggestions(suggestions: readonly ModelSuggestion[]): string[] {
  return suggestions.flatMap(({ group, entry, verdicts, ruleIds }) => [
    `Suggested security.models entry (a suggestion to review; Loadwise never applies it): ${verdicts} false-positive verdicts for ${ruleIds.join(', ')} go through ${entry.export} in ${entry.module}.`,
    ...JSON.stringify({ security: { models: { [group]: [entry] } } }, null, 2)
      .split('\n')
      .map((line) => '  ' + line),
    `  Add it only if ${entry.export} makes the value safe for every caller, then a covered finding becomes contextual instead of repeating.`,
  ]);
}

export { formatSuggestions, helperCallsAt, minimumVerdicts, savedFalsePositives, siteKey, suggestModels };
export type { FalsePositiveVerdict, ModelSuggestion, TraceSite };
