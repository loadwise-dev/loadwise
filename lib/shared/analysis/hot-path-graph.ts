// Finds the hot-path rank of a finding from its path and the call graph around it. Loaded on first use because it
// binds the compiler syntax, which the CLI must select before anything touches it.
import fs from 'node:fs';
import path from 'node:path';
import * as bundledTs from 'typescript';
import { ts, withSyntax } from './compiler.js';
import { isRequestHandler } from '../../performance/request/request-handlers.js';
import { isTestSource, isSeedSource } from '../../performance/analysis/review-context.js';
import { callerNames } from './caller-name-inventory.js';
import { memberAliasMatcher } from './member-alias.js';
import { fileKey } from '../system/file-key.js';
import { escapeRegExp } from '../system/text-helpers.js';
import { projectSources, siblingConfigs, siblingProgramFor } from './sibling-configs.js';
import type { SiblingConfigEntry } from './sibling-configs.js';
import type {
  CallExpression,
  ClassDeclaration,
  Decorator,
  FunctionDeclaration,
  MemberName,
  MethodDeclaration,
  ModifierLike,
  NewExpression,
  Node,
  SignatureDeclaration,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, HotPath, ProgramAdapter } from '../types.js';

type NamedFunctionDeclaration = FunctionDeclaration | MethodDeclaration | VariableDeclaration;

const MAX_CALL_HOPS = 3;
// A name defined in many files (`get`, `save`) cannot be traced cheaply or reliably, so it stays
// unknown.
const MAX_CALLER_FILES = 25;
const MAX_CALL_SITES = 20;

const SCRIPT_PATH = /[\\/](?:scripts?|seeds?|seeders?|migrations?|migrate|commands|bin)[\\/]/i;
const BACKGROUND_PATH =
  /(?:[\\/](?:cron|jobs?|workers?|queues?|processors?|consumers?|schedulers?)[\\/])|(?:[.-](?:cron|job|worker|processor|consumer|scheduler)\.[cm]?[jt]sx?$)/i;
const BACKGROUND_DECORATORS = new Set([
  'Cron',
  'Interval',
  'Timeout',
  'OnEvent',
  'Process',
  'Processor',
  'EventPattern',
  'MessagePattern',
  'SqsMessageHandler',
  'RabbitSubscribe',
]);
// Registering a callback with one of these makes it run on a schedule or per queued job.
const BACKGROUND_REGISTRATIONS = [
  { method: /^(?:schedule|scheduleJob)$/, receiver: /cron|schedule/i },
  { method: /^define$/, receiver: /agenda/i },
  { method: /^process$/, receiver: /queue/i },
  { method: /^consume$/, receiver: /channel/i },
];
const BACKGROUND_CONSTRUCTORS = new Set(['Worker', 'CronJob']);

const pathRanks = new WeakMap<SourceFile, HotPath | null>();
// Keyed by program: a watch or editor build reuses an unchanged file's nodes while callers in other files change.
const nodeRanks = new WeakMap<ProgramAdapter, WeakMap<Node, HotPath>>();
const callSitesByFile = new WeakMap<SourceFile, Map<string, CallExpression[]>>();
const callerIndexes = new WeakMap<ProgramAdapter, Map<string, SourceFile[]>>();
const callersCache = new WeakMap<ProgramAdapter, WeakMap<SignatureDeclaration, CallerSearch>>();
const crossConfigCallersCache = new WeakMap<ProgramAdapter, WeakMap<SignatureDeclaration, CallerSearch>>();
// Calls found in sibling programs, which the bundled compiler parsed whatever engine the scan runs on.
const siblingCalls = new WeakSet<CallExpression>();
const MODULE_RESOLUTION_EXTS = ['.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];

function result(rank: string, reason: string): HotPath {
  return { rank, reason };
}

function pathRank(sourceFile: SourceFile): HotPath | null {
  if (!pathRanks.has(sourceFile)) {
    const file = sourceFile.fileName;
    let rank: HotPath | undefined;
    if (isTestSource(file)) rank = result('test', 'test source');
    else if (isSeedSource(file) || SCRIPT_PATH.test(file)) rank = result('script', 'script, seed or migration source');
    else if (BACKGROUND_PATH.test(file)) rank = result('background', 'job, worker or queue source');
    pathRanks.set(sourceFile, rank ?? null);
  }
  return pathRanks.get(sourceFile) ?? null;
}

function decoratorNames(node: MethodDeclaration | ClassDeclaration): string[] {
  const modifiers: readonly ModifierLike[] = node.modifiers ?? [];
  return modifiers
    .filter((modifier): modifier is Decorator => ts.isDecorator(modifier))
    .map(({ expression }) => (ts.isCallExpression(expression) ? expression.expression : expression))
    .filter((node) => ts.isIdentifier(node))
    .map(({ text }) => text);
}

function calleeNames(call: CallExpression) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return { method: callee.text };
  if (!ts.isPropertyAccessExpression(callee)) return {};
  const receiver = ts.skipOuterExpressions(callee.expression);
  const receiverText = ts.isIdentifier(receiver)
    ? receiver.text
    : ts.isPropertyAccessExpression(receiver)
      ? receiver.name.text
      : '';
  return { method: callee.name.text, receiver: receiverText };
}

function registersBackgroundWork(call: CallExpression | NewExpression): boolean {
  if (ts.isNewExpression(call)) {
    return ts.isIdentifier(call.expression) && BACKGROUND_CONSTRUCTORS.has(call.expression.text);
  }
  if (!ts.isCallExpression(call)) return false;
  const { method, receiver } = calleeNames(call);
  return BACKGROUND_REGISTRATIONS.some(
    (registration) => registration.method.test(method ?? '') && registration.receiver.test(receiver ?? ''),
  );
}

function isBackgroundEntry(node: Node): boolean {
  if (ts.isMethodDeclaration(node) || ts.isClassDeclaration(node)) {
    return decoratorNames(node).some((name) => BACKGROUND_DECORATORS.has(name));
  }
  if (!ts.isFunctionExpression(node) && !ts.isArrowFunction(node)) return false;
  return (ts.isCallExpression(node.parent) || ts.isNewExpression(node.parent)) && registersBackgroundWork(node.parent);
}

function declarationOf(functionNode: Node): NamedFunctionDeclaration | undefined {
  if (ts.isFunctionDeclaration(functionNode) || ts.isMethodDeclaration(functionNode)) {
    return functionNode.name ? functionNode : undefined;
  }
  const variable = functionNode.parent;
  return variable && ts.isVariableDeclaration(variable) && ts.isIdentifier(variable.name) ? variable : undefined;
}

// What the code around `node` directly is: a request handler or a background entry, innermost
// ancestor first.
function directRank(node: Node): HotPath | undefined {
  let background: HotPath | undefined;
  for (let current = node.parent; current; current = current.parent) {
    if (isRequestHandler(current)) return result('request', 'inside a request handler');
    if (!background && isBackgroundEntry(current)) background = result('background', 'scheduled or queue job');
  }
  return background;
}

function nearestNamedFunction(node: Node): SignatureDeclaration | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current) && declarationOf(current)) return current;
  }
}

// Files whose text calls a name; one regex pass over the project, built the first time a finding
// needs it.
function callerIndex(program: ProgramAdapter): Map<string, SourceFile[]> {
  const cached = callerIndexes.get(program);
  if (cached) return cached;
  const filesByName = new Map<string, SourceFile[]>();
  for (const source of projectSources(program)) {
    for (const name of callerNames(source)) {
      const files = filesByName.get(name);
      if (files) files.push(source);
      else filesByName.set(name, [source]);
    }
  }
  callerIndexes.set(program, filesByName);
  return filesByName;
}

function calleeNameNode(call: CallExpression): MemberName | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee;
  return ts.isPropertyAccessExpression(callee) ? callee.name : undefined;
}

// Every call in the file keyed by callee name, so a file is walked once however many names ask
// about it.
function callSites(sourceFile: SourceFile): Map<string, CallExpression[]> {
  const cached = callSitesByFile.get(sourceFile);
  if (cached) return cached;
  const byName = new Map<string, CallExpression[]>();
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) {
      const name = calleeNameNode(node)?.text;
      const sites = name ? byName.get(name) : undefined;
      if (name && sites) sites.push(node);
      else if (name) byName.set(name, [node]);
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  callSitesByFile.set(sourceFile, byName);
  return byName;
}

function sameDeclaration(candidate: Node, target: NamedFunctionDeclaration): boolean {
  if (candidate === target) return true;
  return (
    fileKey(candidate.getSourceFile().fileName) === fileKey(target.getSourceFile().fileName) &&
    candidate.pos === target.pos &&
    candidate.end === target.end
  );
}

function resolveRequirePath(fromFile: string, specifier: string): string | undefined {
  if (!specifier.startsWith('.')) return undefined;
  const base = path.resolve(path.dirname(fromFile), specifier);
  const candidates = [
    base,
    ...MODULE_RESOLUTION_EXTS.map((ext) => base + ext),
    ...MODULE_RESOLUTION_EXTS.map((ext) => path.join(base, `index${ext}`)),
  ];
  return candidates.find(isExistingFile);
}

// A candidate can vanish mid-scan (a watch refresh) or sit below a file (ENOTDIR); neither is a match.
function isExistingFile(candidate: string): boolean {
  try {
    return fs.statSync(candidate).isFile();
  } catch {
    return false;
  }
}

function matchesCommonJsRequire(
  nameNode: MemberName,
  declaration: NamedFunctionDeclaration,
  checker: CheckerAdapter,
): boolean {
  const symbol = checker.getSymbolAtLocation(nameNode);
  const binding = symbol?.declarations?.[0];
  if (!binding || !ts.isBindingElement(binding) || !ts.isObjectBindingPattern(binding.parent)) return false;
  const varDecl = binding.parent.parent;
  if (!ts.isVariableDeclaration(varDecl) || !varDecl.initializer) return false;
  const init = ts.skipOuterExpressions(varDecl.initializer);
  if (
    !ts.isCallExpression(init) ||
    !ts.isIdentifier(init.expression) ||
    init.expression.text !== 'require' ||
    init.arguments.length !== 1 ||
    !ts.isStringLiteralLike(init.arguments[0])
  ) {
    return false;
  }
  const type = checker.getTypeAtLocation(nameNode);
  if (type.getSymbol?.()?.declarations?.some((candidate) => sameDeclaration(candidate, declaration))) return true;
  if (
    type.getCallSignatures?.().some((sig) => {
      const sigDecl = sig.declaration && ('resolve' in sig.declaration ? sig.declaration.resolve() : sig.declaration);
      return Boolean(sigDecl && sameDeclaration(sigDecl, declaration));
    })
  ) {
    return true;
  }
  // However the file exports the name (`export function`, `export { f }`, `module.exports`), a same-named binding
  // required from the declaring file is that function.
  if (binding.propertyName) return false;
  const resolved = resolveRequirePath(nameNode.getSourceFile().fileName, init.arguments[0].text);
  return Boolean(resolved && fileKey(resolved) === fileKey(declaration.getSourceFile().fileName));
}

function callsDeclaration(
  call: CallExpression,
  declaration: NamedFunctionDeclaration,
  checker: CheckerAdapter,
): boolean {
  const nameNode = calleeNameNode(call);
  if (!nameNode) return false;
  let symbol = checker.getSymbolAtLocation(nameNode);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  if (symbol?.declarations?.some((candidate) => sameDeclaration(candidate, declaration))) return true;
  return matchesCommonJsRequire(nameNode, declaration, checker);
}

function callsOtherFunction(call: CallExpression, checker: CheckerAdapter): boolean {
  const nameNode = calleeNameNode(call);
  let symbol = nameNode && checker.getSymbolAtLocation(nameNode);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  return Boolean(
    symbol?.declarations?.some((candidate) => {
      if (ts.isFunctionLike(candidate)) return true;
      const initializer = ts.isVariableDeclaration(candidate) && candidate.initializer;
      return Boolean(initializer && ts.isFunctionLike(ts.skipOuterExpressions(initializer)));
    }),
  );
}

interface CallerSearch {
  calls: CallExpression[];
  /** False when the name was too common, call sites were capped, or a same-named call did not resolve. */
  complete: boolean;
}

// Hot-path ranking runs for every finding, so only the caller-count check opts into the sibling-config search,
// which walks the repository and can build further programs.
function findCallers(functionNode: SignatureDeclaration, program: ProgramAdapter, crossConfig = false): CallerSearch {
  const cache = crossConfig ? crossConfigCallersCache : callersCache;
  let byFunction = cache.get(program);
  if (byFunction) {
    const cached = byFunction.get(functionNode);
    if (cached) return cached;
  } else {
    byFunction = new WeakMap();
    cache.set(program, byFunction);
  }
  const search = searchCallers(functionNode, program, crossConfig);
  byFunction.set(functionNode, search);
  return search;
}

function collectCallSitesFromFiles(
  sources: readonly SourceFile[],
  name: string,
  candidates: CallExpression[],
  checker: CheckerAdapter,
): { capped: boolean; unresolved: boolean; calls: CallExpression[] } {
  const local: CallExpression[] = [];
  let capped = false;
  for (const source of sources) {
    for (const site of callSites(source).get(name) ?? []) {
      if (candidates.length + local.length >= MAX_CALL_SITES) {
        capped = true;
        break;
      }
      local.push(site);
    }
    if (capped) break;
  }
  candidates.push(...local);
  const unresolved = local.some((call) => !resolvesCallee(call, checker));
  return { capped, unresolved, calls: local };
}

function siblingMatchesForName(
  program: ProgramAdapter,
  declaration: NamedFunctionDeclaration,
  name: string,
): Map<SiblingConfigEntry, string[]> {
  const byEntry = new Map<SiblingConfigEntry, string[]>();
  for (const entry of siblingConfigs(program, declaration)) {
    const matched = entry.files.filter((file) => file.names.has(name)).map((file) => file.fileName);
    if (matched.length > 0) byEntry.set(entry, matched);
  }
  return byEntry;
}

function collectSiblingCallers(
  program: ProgramAdapter,
  declaration: NamedFunctionDeclaration,
  name: string,
  byEntry: Map<SiblingConfigEntry, string[]>,
  candidates: CallExpression[],
): { calls: CallExpression[]; capped: boolean; unresolved: boolean } {
  const calls: CallExpression[] = [];
  let capped = false;
  let unresolved = false;
  for (const [entry, fileNames] of byEntry) {
    const sibProgram = siblingProgramFor(program, entry);
    const sibChecker: CheckerAdapter = sibProgram.getTypeChecker();
    const sibSources: SourceFile[] = [];
    for (const fileName of fileNames) {
      const source = sibProgram.getSourceFile(fileName);
      if (source) sibSources.push(source);
    }
    const sibResult = collectCallSitesFromFiles(sibSources, name, candidates, sibChecker);
    if (sibResult.capped) capped = true;
    if (sibResult.unresolved) unresolved = true;
    for (const call of sibResult.calls) {
      if (callsDeclaration(call, declaration, sibChecker)) calls.push(call);
      // A same-named binding that is not a function of its own (a package or local-module require, a property
      // read) may still be this declaration, so the caller set cannot be vouched for.
      else if (!callsOtherFunction(call, sibChecker)) unresolved = true;
    }
    if (capped) break;
  }
  return { calls, capped, unresolved };
}

function searchCallers(
  functionNode: SignatureDeclaration,
  program: ProgramAdapter,
  crossConfig: boolean,
): CallerSearch {
  const declaration = declarationOf(functionNode);
  if (!declaration) return { calls: [], complete: false };
  const nameNode = declaration.name;
  const name = nameNode && 'text' in nameNode ? nameNode.text : undefined;
  if (name === undefined) return { calls: [], complete: false };
  const inProgramFiles = callerIndex(program).get(name) ?? [];
  const byEntry = crossConfig
    ? siblingMatchesForName(program, declaration, name)
    : new Map<SiblingConfigEntry, string[]>();
  let siblingCount = 0;
  for (const list of byEntry.values()) siblingCount += list.length;
  const totalFiles = inProgramFiles.length + siblingCount;
  if (totalFiles === 0) return { calls: [], complete: true };
  if (totalFiles > MAX_CALLER_FILES) return { calls: [], complete: false };

  const candidates: CallExpression[] = [];
  const mainChecker = program.getTypeChecker();
  const mainResult = collectCallSitesFromFiles(inProgramFiles, name, candidates, mainChecker);
  const calls = mainResult.calls.filter((call) => callsDeclaration(call, declaration, mainChecker));
  if (mainResult.capped || byEntry.size === 0) {
    return { calls, complete: !mainResult.capped && !mainResult.unresolved };
  }
  // Sibling programs come from the bundled compiler, whose syntax kinds differ from the native engine's.
  const sibResult = withSyntax(bundledTs, () => collectSiblingCallers(program, declaration, name, byEntry, candidates));
  for (const call of sibResult.calls) siblingCalls.add(call);
  calls.push(...sibResult.calls);
  return { calls, complete: !sibResult.capped && !mainResult.unresolved && !sibResult.unresolved };
}

function resolvesCallee(call: CallExpression, checker: CheckerAdapter): boolean {
  const nameNode = calleeNameNode(call);
  return Boolean(nameNode && checker.getSymbolAtLocation(nameNode)?.declarations?.length);
}

function callersOf(functionNode: SignatureDeclaration, program: ProgramAdapter): CallExpression[] {
  return findCallers(functionNode, program).calls;
}

// Calls are indexed by the declared name, so a default export, an `f as g` import/re-export, or a
// CommonJS `{ f: g } = require(...)` (quoted or computed key) / `const g = require(...).f` / `exports.g = f`
// or a direct `const g = f` alias rename anywhere in the project hides calls made through the new name.
function mayBeRenamed(declaration: NamedFunctionDeclaration, program: ProgramAdapter): boolean {
  if (ts.isFunctionDeclaration(declaration) && ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Default)
    return true;
  const nameNode = declaration.name;
  const name = nameNode && 'text' in nameNode ? nameNode.text : undefined;
  if (name === undefined) return true;
  // A string-literal method name such as `'a['` can hold any regular-expression metacharacter.
  const escaped = escapeRegExp(name);
  const renamed = new RegExp(
    `(?<![\\w$])${escaped}\\s+as(?![\\w$])|export\\s+default\\s+${escaped}(?![\\w$])|` +
      `\\{[^}]*(?<![\\w$])['"\`]?${escaped}['"\`]?\\s*\\]?\\s*:\\s*[A-Za-z_$][\\w$]*[^}]*\\}\\s*=\\s*require\\s*\\(|` +
      // A computed key read from a variable can name any export.
      `\\{[^}]*\\[[^\\]'"\`]*\\]\\s*:[^}]*\\}\\s*=\\s*require\\s*\\(|` +
      // A direct alias, typed or after other declarators: the whole initializer is the bare name, not a
      // call or a member access. A trailing comment may follow, and a next line that starts with `(`, `.`
      // or an operator (`/` outside a comment, `in`, `instanceof`) continues the expression instead.
      `(?:const|let|var)\\s+(?:[A-Za-z_$][\\w$]*\\s*=[^;,\\n]*,\\s*)*(?!${escaped}\\s*[:=])[A-Za-z_$][\\w$]*` +
      `(?:\\s*:(?:[^=;]|=>)*)?\\s*=\\s*${escaped}[ \\t]*(?:\\/\\/[^\\n]*|\\/\\*[\\s\\S]*?\\*\\/[ \\t]*)?` +
      `(?:[;,]|\\r?\\n(?![ \\t\\r\\n]*(?:[(.[\`?+\\-*%&|^<>=]|\\/(?![/*])|(?:instanceof|in)(?![\\w$])))|$)|` +
      `exports\\.[A-Za-z_$][\\w$]*\\s*=\\s*${escaped}(?![\\w$])|` +
      `module\\.exports\\s*=\\s*\\{[^}]*:\\s*${escaped}(?![\\w$])`,
  );
  const aliasesMember = memberAliasMatcher(name);
  const mayRename = (text: string) => text.includes(name) && (renamed.test(text) || aliasesMember(text));
  if (projectSources(program).some((source) => mayRename(source.text))) return true;
  return siblingConfigs(program, declaration).some((entry) => entry.files.some((file) => mayRename(file.text)));
}

// Every call to a named project function outside tests, or undefined when the search cannot vouch
// for all of them: a common name, too many call sites, a same-named call the checker cannot resolve,
// or a rename that hides calls. References that are not calls (a function passed as a callback) are not seen.
function allProjectCallers(functionNode: SignatureDeclaration, program: ProgramAdapter): CallExpression[] | undefined {
  const search = findCallers(functionNode, program, true);
  const declaration = declarationOf(functionNode);
  if (!search.complete || !declaration || mayBeRenamed(declaration, program)) return;
  return search.calls;
}

// Runs `inspect` under the syntax that parsed `call`, so a caller from a sibling program is read with bundled kinds.
function inspectCaller<Result>(call: CallExpression, inspect: (call: CallExpression) => Result): Result {
  return siblingCalls.has(call) ? withSyntax(bundledTs, () => inspect(call)) : inspect(call);
}

// Request when a project function is called, within a few hops, from a request handler; otherwise
// background when a job calls it. Callers are found through the type checker, so imports, aliases
// and injected services resolve.
function reachableRank(functionNode: SignatureDeclaration, program: ProgramAdapter): HotPath | undefined {
  // Visit callers in distance order so a longer route cannot consume a shared caller's hop budget.
  const pending = [{ declaration: functionNode, hops: 1 }];
  const visited = new Set([functionNode]);
  let best: HotPath | undefined;
  for (const { declaration, hops } of pending) {
    for (const call of callersOf(declaration, program)) {
      const direct = directRank(call);
      if (direct?.rank === 'request') {
        return result(
          'request',
          hops === 1 ? 'called from a request handler' : `reachable from a request handler in ${hops} calls`,
        );
      }
      if (direct) best ??= result('background', 'called from a background job');
      if (direct || hops >= MAX_CALL_HOPS) continue;
      const caller = nearestNamedFunction(call);
      if (!caller || visited.has(caller)) continue;
      visited.add(caller);
      pending.push({ declaration: caller, hops: hops + 1 });
    }
  }
  return best;
}

function classify(node: Node, program: ProgramAdapter): HotPath {
  const sourceFile = node.getSourceFile();
  const byPath = pathRank(sourceFile);
  if (byPath && byPath.rank !== 'background') return byPath;
  const direct = directRank(node);
  if (direct) return direct;
  if (byPath) return byPath;
  const owner = nearestNamedFunction(node);
  if (!owner) return result('unknown', 'no request or job entry found');
  let programRanks = nodeRanks.get(program);
  if (!programRanks) {
    programRanks = new WeakMap();
    nodeRanks.set(program, programRanks);
  }
  const known = programRanks.get(owner);
  if (known) return known;
  const ranked = reachableRank(owner, program) ?? result('unknown', 'no request or job entry found');
  programRanks.set(owner, ranked);
  return ranked;
}

// Never throws: an unresolvable program or node means "unknown", not a failed scan.
function hotPathOf(node: Node, program: ProgramAdapter): HotPath {
  try {
    return classify(node, program);
  } catch {
    return result('unknown', 'call graph unavailable');
  }
}

export { allProjectCallers, callersOf, hotPathOf, inspectCaller };
