// Warns about `security.models` declarations that cannot do anything in the scan: a module or export
// that does not exist in the project, or (on a full scan) a declaration no code uses. Each program
// reports what it saw and the warnings are written once, when the process exits, so a declaration
// that only one program of a monorepo uses is not reported for the others.
import path from 'node:path';
import { isMainThread } from 'node:worker_threads';
import { ts } from '../shared/analysis/compiler.js';
import { isProjectPath, modelGroups } from '../shared/project-models.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import { projectSources } from './project-model-resolution.js';
import type { Node, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../shared/types.js';
import type { ModelGroup, SecurityModels } from '../shared/project-models.js';
import type { ProjectModels } from './project-model-resolution.js';

interface DeclarationState {
  label: string;
  /** The module and export exist in at least one scanned program. */
  resolved: boolean;
  /** Some code in a scanned program uses the declared function. */
  used: boolean;
  /** At least one program was scanned in full, so an unused declaration is worth a warning. */
  completeScan: boolean;
}

const sourceExtension = /(?:\.d)?\.[cm]?[jt]sx?$/;
const declarationsByRoot = new Map<string, Map<string, DeclarationState>>();
let flushRegistered = false;

// `./src/urls`, `./src/urls.ts` and `./src/urls/index.ts` name the same module.
function moduleKey(fileName: string): string {
  const key = normalizeSlashes(path.resolve(fileName))
    .replace(sourceExtension, '')
    .replace(/\/index$/, '');
  return process.platform === 'win32' ? key.toLowerCase() : key;
}

function isDeclarationName(node: Node): boolean {
  const { parent } = node;
  return 'name' in parent && parent.name === node && !ts.isPropertyAccessExpression(parent);
}

function isModuleSyntax(node: Node): boolean {
  return (
    ts.isImportDeclaration(node) ||
    ts.isExportDeclaration(node) ||
    ts.isImportEqualsDeclaration(node) ||
    ts.isImportTypeNode(node)
  );
}

function usedConfigPaths(program: ProgramAdapter, models: ProjectModels): Set<string> {
  const used = new Set<string>();
  const groups = modelGroups.filter((group) => models.has(group));
  for (const source of projectSources(program)) {
    const needles = groups.flatMap((group) => models.needles(group));
    if (!needles.some((needle) => source.text.includes(needle))) continue;
    (function visit(node: Node): void {
      if (isModuleSyntax(node)) return;
      if ((ts.isIdentifier(node) && !isDeclarationName(node)) || ts.isPropertyAccessExpression(node)) {
        for (const group of groups) for (const model of models.declaredAt(node, group)) used.add(model.configPath);
      }
      ts.forEachChild(node, visit);
    })(source);
  }
  return used;
}

// A package is resolved by the imports that name it, so only a project path can be missing here.
function resolvesInProject(module: string, exported: string, root: string, sources: readonly SourceFile[]): boolean {
  if (!isProjectPath(module)) return true;
  const key = moduleKey(path.resolve(root, module));
  const file = sources.find((source) => moduleKey(source.fileName) === key);
  return !!file && (exported === 'default' || new RegExp(`\\b${exported.replaceAll('$', '\\$')}\\b`).test(file.text));
}

function labelOf(group: ModelGroup, index: number, module: string, exported: string, method?: string): string {
  return `security.models.${group}[${index}] (${module}#${exported}${method ? '.' + method : ''})`;
}

/** Records what `program` shows about each declaration; call once per program. */
function recordModelUsage(
  program: ProgramAdapter,
  models: ProjectModels,
  declared: SecurityModels,
  scan: { root: string; completeScan: boolean },
): void {
  const states = declarationsByRoot.get(scan.root) ?? new Map<string, DeclarationState>();
  declarationsByRoot.set(scan.root, states);
  const sources = projectSources(program);
  // Walking every file is only worth it when an unused declaration would be reported.
  const used = scan.completeScan ? usedConfigPaths(program, models) : new Set<string>();
  for (const group of modelGroups) {
    (declared[group] ?? []).forEach((target, index) => {
      const configPath = `security.models.${group}[${index}]`;
      const state = states.get(configPath) ?? {
        label: labelOf(group, index, target.module, target.export, target.method),
        resolved: false,
        used: false,
        completeScan: false,
      };
      const isUsed = used.has(configPath);
      state.used ||= isUsed;
      state.resolved ||= isUsed || resolvesInProject(target.module, target.export, scan.root, sources);
      state.completeScan ||= scan.completeScan;
      states.set(configPath, state);
    });
  }
  registerFlush();
}

// A worker thread hands what it recorded to the main thread, which writes the warnings once for the whole scan.
function registerFlush(): void {
  if (flushRegistered || !isMainThread) return;
  flushRegistered = true;
  process.once('exit', () => flushModelWarnings());
}

type ModelUsage = Array<[string, Array<[string, DeclarationState]>]>;

/** What this thread recorded since the last call, in recording order, which it then forgets. */
function takeModelUsage(): ModelUsage {
  const usage: ModelUsage = [...declarationsByRoot].map(([root, states]) => [root, [...states]]);
  declarationsByRoot.clear();
  return usage;
}

/** Adds what another thread recorded, as if this thread had scanned its programs. */
function addModelUsage(usage: ModelUsage): void {
  for (const [root, recorded] of usage) {
    const states = declarationsByRoot.get(root) ?? new Map<string, DeclarationState>();
    declarationsByRoot.set(root, states);
    for (const [configPath, other] of recorded) {
      const state = states.get(configPath) ?? { ...other, resolved: false, used: false, completeScan: false };
      state.used ||= other.used;
      state.resolved ||= other.resolved;
      state.completeScan ||= other.completeScan;
      states.set(configPath, state);
    }
  }
  if (usage.length) registerFlush();
}

/** Writes one warning per declaration that matched nothing, then forgets what it recorded. */
function flushModelWarnings(write: (line: string) => void = (line) => console.error(line)): void {
  for (const states of declarationsByRoot.values())
    for (const { label, resolved, used, completeScan } of states.values())
      if (!resolved || (completeScan && !used))
        write(`${label} matched nothing in this scan; check the module path and export name.`);
  declarationsByRoot.clear();
}

export { addModelUsage, flushModelWarnings, recordModelUsage, takeModelUsage };
export type { ModelUsage };
