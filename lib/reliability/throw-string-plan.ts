import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal, staticMemberName, symbolOf } from '../shared/analysis/ast-semantics.js';
import { outermostWrapper } from './resource-leaks.js';
import { walkNodes } from './walk.js';
import path from 'node:path';
import { boundedSnapshotReader, sourceHash, sourceSnapshotMatches } from '../shared/fix/fix-source-snapshot.js';
import { configInputs } from '../performance/engine/review-config-inputs.js';
import { projectInventory } from '../shared/fix/fix-project-membership.js';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import type {
  CheckerAdapter,
  Finding,
  FixSourceSnapshot,
  ProgramAdapter,
  SymbolAdapter,
  TextEdit,
} from '../shared/types.js';
import type { Node, SourceFile, StringLiteralLike } from 'typescript';

const throwStringPlan = Symbol('throwStringPlan');

interface ThrowStringFinding extends Finding {
  // Only the text and name of the source, which is all the fix reads, so the plan can cross to another thread.
  [throwStringPlan]?: { source: Pick<SourceFile, 'text' | 'fileName'>; snapshot: FixSourceSnapshot; edit: TextEdit };
}

const errorName = 'Error';
const globalNames = new Set(['globalThis', 'global', 'window', 'self']);
const projectErrorSources = new WeakMap<ProgramAdapter, FixSourceSnapshot | undefined>();

function changesGlobalErrorBinding(root: Node): boolean {
  let current = outermostWrapper(root);
  while (true) {
    const access = current.parent;
    if (
      !(ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) ||
      access.expression !== current
    )
      return true;
    const member = staticMemberName(access);
    if (member === undefined) return true;
    current = outermostWrapper(access);
    const writes = ts.isAssignmentTarget(current) || ts.isDeleteExpression(current.parent);
    if (member === errorName || !globalNames.has(member)) return member === errorName && writes;
    if (writes) return true;
  }
}

function hasGlobalErrorWrite(sourceFile: SourceFile, checker: CheckerAdapter, expected: SymbolAdapter): boolean {
  let changed = false;
  walkNodes(sourceFile, (node) => {
    if (!ts.isIdentifier(node)) return;
    if (
      node.text === errorName &&
      ts.isAssignmentTarget(outermostWrapper(node)) &&
      symbolOf(node, checker) === expected
    ) {
      changed = true;
      return true;
    }
    if (!globalNames.has(node.text) || !isUnshadowedGlobal(node, node.text, checker)) return;
    changed = changesGlobalErrorBinding(node);
    return changed;
  });
  return changed;
}

function isUnderProject(root: string, file: string): boolean {
  const relative = path.relative(root, file);
  return relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative);
}

function captureProjectSnapshot(
  program: ProgramAdapter,
  sources: readonly SourceFile[],
): FixSourceSnapshot | undefined {
  const options = program.getCompilerOptions();
  const compilerConfig = typeof options.configFilePath === 'string' ? options.configFilePath : undefined;
  const files = sources.map(({ fileName }) => fileName);
  const root = path.dirname(compilerConfig ?? files[0]);
  const inventory = projectInventory(root, Boolean(compilerConfig));
  const texts = sources.map(({ text }) => text);
  if (!inventory) return;
  if (!files.every((file) => isUnderProject(root, file))) return;
  if (compilerConfig) {
    const config = configInputs(
      compilerConfig,
      inventory.directories,
      new Set(files.map((file) => path.resolve(file))),
    );
    if (!config) return;
    const parsedConfig = options.configFile;
    if (
      parsedConfig &&
      typeof parsedConfig === 'object' &&
      'text' in parsedConfig &&
      config.get(path.resolve(compilerConfig)) !== parsedConfig.text
    )
      return;
    for (const [filename, text] of config) {
      files.push(filename);
      texts.push(text);
    }
  }
  const hash = sourceHash(texts);
  if (!hash) return;
  const snapshot = { files, hash, membership: { root, hash: inventory.hash } };
  // Align the compiler's source texts, the config read set and the inventory before offering an edit.
  if (sourceSnapshotMatches(snapshot, boundedSnapshotReader(readBoundedFixText))) return snapshot;
}

function safeProjectSources(program: ProgramAdapter, checker: CheckerAdapter, constructor: SymbolAdapter) {
  if (projectErrorSources.has(program)) return projectErrorSources.get(program);
  const sources = (program.getToolingSourceFiles?.() ?? program.getSourceFiles?.())?.filter(
    (source) => !source.isDeclarationFile && !/[\\/]node_modules[\\/]/i.test(source.fileName),
  );
  const snapshot =
    sources?.length && !sources.some((source) => hasGlobalErrorWrite(source, checker, constructor))
      ? captureProjectSnapshot(program, sources)
      : undefined;
  projectErrorSources.set(program, snapshot);
  return snapshot;
}

function planThrownString(
  literal: StringLiteralLike,
  checker: CheckerAdapter,
  program: ProgramAdapter,
): ThrowStringFinding[typeof throwStringPlan] {
  // Replacing a literal inside a type assertion or satisfies expression can make it invalid.
  let operand: Node = literal;
  while (ts.isParenthesizedExpression(operand.parent)) operand = operand.parent;
  if (!ts.isThrowStatement(operand.parent) || ts.findAncestor(literal, ts.isWithStatement)) return;
  const constructor = checker.resolveName(errorName, literal, ts.SymbolFlags.Value, false);
  const declarations = constructor?.declarations;
  if (
    !constructor ||
    !declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile())) ||
    declarations.some(
      (declaration) =>
        !ts.isInterfaceDeclaration(declaration) && !isDefaultLibrary(checker, declaration.getSourceFile()),
    )
  )
    return;
  const source = literal.getSourceFile();
  const start = literal.getStart(source);
  const prefix = /[\w$]/.test(source.text[start - 1] ?? '') ? ' ' : '';
  const snapshot = safeProjectSources(program, checker, constructor);
  if (!snapshot?.files.includes(source.fileName)) return;
  return {
    source,
    snapshot,
    edit: { start, end: literal.end, text: `${prefix}new Error(${literal.getText(source)})` },
  };
}

export { planThrownString, throwStringPlan };
export type { ThrowStringFinding };
