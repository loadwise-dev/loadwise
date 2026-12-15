import path from 'node:path';
import type { JsxOpeningLikeElement, Node, SourceFile, Statement } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from '../reliability/walk.js';
import { testPathKindInProject } from '../shared/analysis/execution-context.js';
import type { CheckerAdapter, ProgramAdapter } from '../shared/types.js';
import { componentDeclaration } from './frame-children.js';

type Sites = ReadonlyMap<string, readonly JsxOpeningLikeElement[]>;
interface ImportCandidate {
  source: SourceFile;
  names: string[];
}
interface CallIndex {
  imports: Map<string, ImportCandidate[]>;
  sites: WeakMap<SourceFile, Sites>;
  callers: WeakMap<Node, JsxOpeningLikeElement[]>;
}
const indices = new WeakMap<ProgramAdapter, CallIndex>();
const maxCandidates = 24;
const maxOpenings = 40;
const maxCallerCharacters = 192 * 1024;
const jsxSource = /\.[jt]sx$/i;
const dependenciesDirectory = /[/\\]node_modules[/\\]/i;

function moduleStem(value: string): string {
  return path.posix
    .basename(value.replaceAll('\\', '/'))
    .replace(/\.[cm]?[jt]sx?$/i, '')
    .toLowerCase();
}

function runtimeImport(statement: Statement): { key: string; names: string[] } | undefined {
  if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) return;
  const clause = statement.importClause;
  if (!clause || clause.isTypeOnly) return;
  const { name, namedBindings } = clause;
  const names = name ? [name.text] : [];
  if (namedBindings && ts.isNamedImports(namedBindings)) {
    for (const binding of namedBindings.elements) if (!binding.isTypeOnly) names.push(binding.name.text);
  }
  if (names.length) return { key: moduleStem(statement.moduleSpecifier.text), names };
}

function indexFor(program: ProgramAdapter): CallIndex | undefined {
  const cached = indices.get(program);
  if (cached) return cached;
  const files = program.getSourceFiles?.();
  if (!files) return;
  const imports = new Map<string, ImportCandidate[]>();
  for (const source of files) {
    if (
      source.isDeclarationFile ||
      source.text.length > maxCallerCharacters ||
      !jsxSource.test(source.fileName) ||
      dependenciesDirectory.test(source.fileName) ||
      testPathKindInProject(source.fileName)
    )
      continue;
    for (const statement of source.statements) {
      const entry = runtimeImport(statement);
      if (!entry) continue;
      const { key, names } = entry;
      const bucket = imports.get(key) ?? [];
      if (bucket.length <= maxCandidates) bucket.push({ source, names });
      imports.set(key, bucket);
    }
  }
  const entry = { imports, sites: new WeakMap(), callers: new WeakMap() };
  indices.set(program, entry);
  return entry;
}

function sitesFor(index: CallIndex, source: SourceFile): Sites {
  const cached = index.sites.get(source);
  if (cached) return cached;
  const sites = new Map<string, JsxOpeningLikeElement[]>();
  walkNodes(source, (node) => {
    if ((!ts.isJsxOpeningElement(node) && !ts.isJsxSelfClosingElement(node)) || !ts.isIdentifier(node.tagName)) return;
    const { text } = node.tagName;
    const nodes = sites.get(text) ?? [];
    if (nodes.length <= maxOpenings) nodes.push(node);
    sites.set(text, nodes);
  });
  index.sites.set(source, sites);
  return sites;
}

function appendMatchingOpenings(
  callers: JsxOpeningLikeElement[],
  sites: Sites,
  names: readonly string[],
  declaration: Node,
  checker: CheckerAdapter,
): void {
  for (const name of names) {
    const openings = sites.get(name) ?? [];
    if (openings.length > maxOpenings) continue;
    for (const opening of openings) {
      if (ts.isIdentifier(opening.tagName) && componentDeclaration(opening.tagName, checker) === declaration)
        callers.push(opening);
      if (callers.length >= maxOpenings) return;
    }
  }
}

function discoverFrameCallers(program: ProgramAdapter, declaration: Node): readonly JsxOpeningLikeElement[] {
  const index = indexFor(program);
  if (!index) return [];
  const cached = index.callers.get(declaration);
  if (cached) return cached;
  const source = declaration.getSourceFile();
  const stem = moduleStem(source.fileName);
  const keys = new Set([stem]);
  if (stem === 'index') keys.add(moduleStem(path.dirname(source.fileName)));
  const callers: JsxOpeningLikeElement[] = [];
  index.callers.set(declaration, callers);
  const checker = program.getTypeChecker();
  for (const key of keys) {
    const candidates = index.imports.get(key) ?? [];
    if (candidates.length > maxCandidates) continue;
    for (const entry of candidates) {
      if (entry.source === source) continue;
      appendMatchingOpenings(callers, sitesFor(index, entry.source), entry.names, declaration, checker);
      if (callers.length >= maxOpenings) return callers;
    }
  }
  return callers;
}

export { discoverFrameCallers };
