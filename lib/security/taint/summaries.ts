// Calls followed in both directions, up to the caller hop limit (design section 2.5), over
// project-local code only: return summaries of local helpers, and the call sites that pass arguments
// into a function's parameters.
import { calleeName } from '../../performance/analysis/call-syntax.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isRequireCall, stripExpression } from '../bindings.js';
import { functionSummaries } from '../../shared/analysis/function-summaries.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Node,
  PropertyAccessExpression,
  SignatureDeclaration,
  SourceFile,
} from 'typescript';
import type {
  ArgumentValidation,
  CheckerAdapter,
  ProgramAdapter,
  SinkKind,
  TaintSummaries,
} from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { callerHopLimit } from './trace-nodes.js';
import { recordTaintLimit } from './limits.js';

interface ValidatedArgument extends ArgumentValidation {
  argument: Expression;
}

interface PendingSummary {
  fn: SignatureDeclaration;
  sinkKind: SinkKind;
  dependsOn: number;
  truncated: boolean;
  readsOwnPlaceholder: boolean;
  placeholder: number[];
  // Renewed whenever a lookup made while this summary is the innermost one could answer differently.
  epoch: number;
}

// A summary that never reached the depth limit. `deepestUncut` is the deepest nesting it was computed
// at without a cut; at that depth and every shallower one the result is the same.
interface FinalSummary {
  indexes: number[];
  deepestUncut: number;
}

// The summaries object plus a counter that moves whenever a summary was computed from an unfinished
// one, so callers can tell a result that is not yet final, and the current summary nesting depth, on
// which a result computed inside a summary depends. `summaryEpoch` identifies the state a result that
// is not final was computed under: the summaries in progress with their placeholders, and the stored
// summaries. While it is unchanged, computing that result again gives the same answer.
type TaintSummaryEngine = TaintSummaries & {
  incompleteEvents(): number;
  summaryDepth(): number;
  summaryEpoch(): number;
  hasNamedCalls(fn: SignatureDeclaration): boolean;
  uncappedCallSites(fn: SignatureDeclaration): readonly CallExpression[] | undefined;
};

// Longer helpers are rarely pure transformations; summarising them costs time and invites invented
// flows.
const maxSummaryStatements = 40;
// Re-exports and aliases followed from `new Dao(db)` back to the constructor function's
// declaration.
const maxConstructorLinks = 6;
// Same-named calls resolved with the type checker for one function name. Only names shared by
// thousands of calls (`get`, `handle`, `save` in a large monorepo) reach it.
const maxCallSiteCandidates = 2000;

function isProjectSource(sourceFile: SourceFile) {
  return !sourceFile.isDeclarationFile && !/[/\\]node_modules[/\\]/.test(sourceFile.fileName);
}

// The project-local function a call resolves to, or undefined (external, unresolved, or an overload
// set).
function localCallee(call: CallExpression, checker: CheckerAdapter): SignatureDeclaration | undefined {
  const declaration = checker.getResolvedSignature(call)?.declaration ?? constructorMethod(call, checker);
  if (!declaration || !ts.isFunctionLike(declaration) || !('body' in declaration && declaration.body)) return;
  return isProjectSource(declaration.getSourceFile()) ? declaration : undefined;
}

// TypeScript 7 no longer types JavaScript constructor functions, so `dao.find(id)` after `const dao
// = new Dao(db)` resolves to no signature there. The syntax still shows the method: `this.find =
// (id) => ...` in `Dao`'s body.
function constructorMethod(
  call: CallExpression,
  checker: CheckerAdapter,
): FunctionExpression | ArrowFunction | undefined {
  const callee = stripExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = stripExpression(callee.expression);
  if (!ts.isIdentifier(receiver)) return;
  const variable = checker.getSymbolAtLocation(receiver)?.declarations?.[0];
  if (!variable || !ts.isVariableDeclaration(variable)) return;
  const created = stripExpression(variable.initializer);
  if (!created || !ts.isNewExpression(created)) return;
  const constructor = functionOf(created.expression, checker, maxConstructorLinks);
  return constructor && thisMethod(constructor, callee.name.text);
}

// The function an expression names, through `const Dao = function`, `module.exports.Dao = Dao`,
// `module.exports = { Dao }` and the require or import bindings that read them.
function functionOf(
  expression: Expression | undefined,
  checker: CheckerAdapter,
  links: number,
): FunctionExpression | FunctionDeclaration | undefined {
  const node = stripExpression(expression);
  if (!node || links <= 0) return;
  if (ts.isFunctionExpression(node)) return node;
  const name = ts.isPropertyAccessExpression(node) ? node.name : ts.isIdentifier(node) ? node : undefined;
  let symbol = name && checker.getSymbolAtLocation(name);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration) return;
  if (ts.isFunctionDeclaration(declaration)) return declaration;
  if (ts.isVariableDeclaration(declaration) || ts.isPropertyAssignment(declaration))
    return functionOf(declaration.initializer, checker, links - 1);
  if (ts.isShorthandPropertyAssignment(declaration)) {
    const value = checker.getShorthandAssignmentValueSymbol(declaration)?.declarations?.[0];
    if (value && ts.isFunctionDeclaration(value)) return value;
    return value && ts.isVariableDeclaration(value) ? functionOf(value.initializer, checker, links - 1) : undefined;
  }
  if (ts.isBinaryExpression(declaration)) return functionOf(declaration.right, checker, links - 1);
}

// `this.name = function` or an arrow in the constructor's own body; a nested function has its own
// `this`.
function thisMethod(
  constructor: FunctionExpression | FunctionDeclaration,
  name: string,
): FunctionExpression | ArrowFunction | undefined {
  if (!constructor.body) return;
  let method: FunctionExpression | ArrowFunction | undefined;
  (function visit(node: Node): void {
    if (method || (node !== constructor.body && ts.isFunctionLike(node) && !ts.isArrowFunction(node))) return;
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isPropertyAccessExpression(node.left) &&
      node.left.expression.kind === ts.SyntaxKind.ThisKeyword &&
      node.left.name.text === name
    ) {
      const value = stripExpression(node.right);
      if (ts.isFunctionExpression(value) || ts.isArrowFunction(value)) method = value;
    }
    ts.forEachChild(node, visit);
  })(constructor.body);
  return method;
}

function returnedExpressions(fn: SignatureDeclaration): Expression[] | undefined {
  const body = 'body' in fn ? fn.body : undefined;
  if (!body) return;
  if (!ts.isBlock(body)) return [body];
  if (body.statements.length > maxSummaryStatements) return;
  const returned: Expression[] = [];
  (function visit(node: Node): void {
    if (node !== fn && ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node) && node.expression) returned.push(node.expression);
    ts.forEachChild(node, visit);
  })(body);
  return returned;
}

function createSummaries(program: ProgramAdapter): TaintSummaryEngine {
  const checker = program.getTypeChecker();
  const summaries = new WeakMap<SignatureDeclaration, Map<SinkKind, FinalSummary>>();
  const truncatedSummaries = new WeakMap<SignatureDeclaration, Map<string, number[]>>();
  const callSitesByDeclaration = new WeakMap<SignatureDeclaration, CallExpression[]>();
  const resolvedByName = new Map<string, Map<Node, CallExpression[]>>();
  const cappedNames = new Set<string>();
  let callsByName: Map<string, CallExpression[]> | undefined;
  // `import { consume as run }`: a call spelled `run` can still resolve to `consume`.
  const aliasSpellings = new Map<string, string[]>();

  // Parameter indexes whose value can flow to a return of `fn` for a sink kind. `flows(expression,
  // parameterIndex)` resolves an expression inside `fn` with only that parameter treated as
  // tainted.
  function returnSummary(
    fn: SignatureDeclaration,
    sinkKind: SinkKind,
    flows: (expression: Expression, parameterIndex: number) => boolean,
  ): number[] {
    const pendingPosition = pending.findIndex((frame) => frame.fn === fn && frame.sinkKind === sinkKind);
    if (pendingPosition >= 0) {
      // Recursion re-enters here; the provisional summary ends it, and every summary computed since
      // then depends on that placeholder.
      noteIncomplete(pendingPosition);
      pending[pendingPosition].readsOwnPlaceholder = true;
      return pending[pendingPosition].placeholder;
    }
    let byKind = summaries.get(fn);
    if (!byKind) summaries.set(fn, (byKind = new Map()));
    const known = byKind.get(sinkKind);
    const depth = pending.length;
    // Deeper than it was verified, a summary could reach the depth limit; reusing it there would make
    // the result depend on which sink was traced first.
    if (known && depth <= known.deepestUncut) return known.indexes;
    const cutAtDepth = truncatedSummaryAt(fn, sinkKind, depth);
    if (cutAtDepth) {
      noteTruncated();
      return cutAtDepth;
    }
    if (depth >= callerHopLimit()) {
      recordTaintLimit(program, 'callDepth', fn);
      noteTruncated();
      return [];
    }
    const frame: PendingSummary = {
      fn,
      sinkKind,
      dependsOn: Infinity,
      truncated: false,
      readsOwnPlaceholder: false,
      placeholder: [],
      epoch: nextEpoch++,
    };
    pending.push(frame);
    try {
      const indexes = settledSummary(frame, flows);
      // A summary that leaned on an outer pending one is only valid inside that computation.
      if (frame.dependsOn < depth) return indexes;
      // A summary cut short by the depth limit holds only for the depth it was computed at.
      if (frame.truncated) storeTruncatedSummary(fn, sinkKind, depth, indexes);
      else byKind.set(sinkKind, { indexes, deepestUncut: depth });
      renewEpochs();
      return indexes;
    } finally {
      pending.pop();
      const outer = pending.at(-1);
      if (outer) outer.dependsOn = Math.min(outer.dependsOn, frame.dependsOn);
    }
  }

  function truncatedSummaryAt(fn: SignatureDeclaration, sinkKind: SinkKind, depth: number): number[] | undefined {
    return truncatedSummaries.get(fn)?.get(`${sinkKind}:${depth}`);
  }

  function storeTruncatedSummary(fn: SignatureDeclaration, sinkKind: SinkKind, depth: number, indexes: number[]): void {
    let byDepth = truncatedSummaries.get(fn);
    if (!byDepth) truncatedSummaries.set(fn, (byDepth = new Map()));
    byDepth.set(`${sinkKind}:${depth}`, indexes);
  }

  // A recursive helper reads its own empty placeholder first, so its first result can miss flows that
  // only the full summary shows (`f(a, b) { return c ? a : f(b, a); }`); it is recomputed from its own
  // result until that stops changing, which takes at most one round per parameter.
  function settledSummary(
    frame: PendingSummary,
    flows: (expression: Expression, parameterIndex: number) => boolean,
  ): number[] {
    const { fn } = frame;
    const returned = summarizedReturns(fn) ?? [];
    const parameterIndexes = fn.parameters.map((_parameter, index) => index);
    let indexes: number[] = [];
    for (let round = 0; round <= parameterIndexes.length; round++) {
      frame.readsOwnPlaceholder = false;
      const computed = parameterIndexes.filter((index) => returned.some((expression) => flows(expression, index)));
      const unchanged = computed.length === indexes.length;
      indexes = computed;
      if (!frame.readsOwnPlaceholder || unchanged) break;
      frame.placeholder = indexes;
      frame.epoch = nextEpoch++;
    }
    return indexes;
  }

  function summarizedReturns(fn: SignatureDeclaration): Expression[] | undefined {
    const returned = returnedExpressions(fn);
    if (!returned && 'body' in fn && fn.body) recordTaintLimit(program, 'helperSize', fn);
    return returned;
  }

  // The summaries in progress, outermost first. `dependsOn` is the lowest position of an in-progress
  // summary whose placeholder this one read.
  const pending: PendingSummary[] = [];
  let incompleteEvents = 0;
  let nextEpoch = 1;
  let idleEpoch = 0;

  // A newly stored summary can change the answer of a lookup at any nesting depth.
  function renewEpochs(): void {
    idleEpoch = nextEpoch++;
    for (const frame of pending) frame.epoch = nextEpoch++;
  }

  // A depth limit cut every summary in progress short; each is still final for its own depth.
  function noteTruncated(): void {
    incompleteEvents++;
    for (const frame of pending) frame.truncated = true;
  }

  function noteIncomplete(position: number): void {
    incompleteEvents++;
    for (let index = position + 1; index < pending.length; index++) {
      pending[index].dependsOn = Math.min(pending[index].dependsOn, position);
    }
  }

  function nameIndex(): Map<string, CallExpression[]> {
    if (callsByName) return callsByName;
    const indexed = (callsByName = new Map<string, CallExpression[]>());
    for (const sourceFile of program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []) {
      if (!isProjectSource(sourceFile)) continue;
      (function visit(node: Node): void {
        const alias = aliasOf(node);
        if (alias) {
          const spellings = aliasSpellings.get(alias.name);
          if (spellings) spellings.push(alias.spelling);
          else aliasSpellings.set(alias.name, [alias.spelling]);
        }
        if (ts.isCallExpression(node)) {
          const calledName = calleeName(node);
          if (calledName) {
            const calls = indexed.get(calledName);
            if (calls) calls.push(node);
            else indexed.set(calledName, [node]);
          }
        }
        ts.forEachChild(node, visit);
      })(sourceFile);
    }
    return indexed;
  }

  // Re-exports and imports can each rename the same binding. The set also stops alias cycles.
  function callSpellings(name: string) {
    const spellings = new Set([name]);
    for (const spelling of spellings) {
      for (const alias of aliasSpellings.get(spelling) ?? []) spellings.add(alias);
    }
    return spellings;
  }

  // Every project call spelled with the name, before the type checker narrows them to one function.
  function callsNamed(name: string): CallExpression[] {
    const indexed = nameIndex();
    const spellings = callSpellings(name);
    return [...spellings].flatMap((spelling) => indexed.get(spelling) ?? []);
  }

  // Whether any call could reach `fn`, decided from syntax alone so that a lookup stopped at the hop
  // limit costs no signature resolution.
  function hasNamedCalls(fn: SignatureDeclaration): boolean {
    const name = functionName(fn);
    if (name === undefined) return false;
    const indexed = nameIndex();
    return [...callSpellings(name)].some((spelling) => indexed.has(spelling));
  }

  // Every project call whose resolved declaration is `fn`, found through a syntax index by callee
  // name.
  function callSites(fn: SignatureDeclaration): CallExpression[] {
    const cached = callSitesByDeclaration.get(fn);
    if (cached) return cached;
    const name = functionName(fn);
    if (!name) return [];
    let byDeclaration = resolvedByName.get(name);
    if (!byDeclaration) {
      byDeclaration = new Map<Node, CallExpression[]>();
      const candidates = callsNamed(name);
      if (candidates.length > maxCallSiteCandidates) cappedNames.add(name);
      for (const call of candidates.slice(0, maxCallSiteCandidates)) {
        const target = checker.getResolvedSignature(call)?.declaration ?? constructorMethod(call, checker);
        if (!target) continue;
        const list = byDeclaration.get(target);
        if (list) list.push(call);
        else byDeclaration.set(target, [call]);
      }
      resolvedByName.set(name, byDeclaration);
    }
    // Every function sharing a capped name may have lost call sites, not only the first one asked.
    if (cappedNames.has(name)) recordTaintLimit(program, 'callSiteCap', fn);
    const calls = byDeclaration.get(fn) ?? [];
    callSitesByDeclaration.set(fn, calls);
    return calls;
  }

  return {
    returnSummary,
    callSites,
    uncappedCallSites(fn) {
      const name = functionName(fn);
      const calls = callSites(fn);
      return name && !cappedNames.has(name) ? calls : undefined;
    },
    hasNamedCalls,
    localCallee: (call: CallExpression) => localCallee(call, checker),
    incompleteEvents: () => incompleteEvents,
    summaryDepth: () => pending.length,
    summaryEpoch: () => pending.at(-1)?.epoch ?? idleEpoch,
  };
}

// What the project function a call resolves to validates in its arguments: [{ argument, kind, mode
// }]. The summary module reuses this folder's guards, so it is required on first use.
function argumentValidations(call: CallExpression, program: ProgramAdapter): ValidatedArgument[] {
  const validates = functionSummaries(program).summaryOfCall(call)?.validates ?? [];
  return validates
    .map((validation: ArgumentValidation) => ({ ...validation, argument: call.arguments[validation.parameterIndex] }))
    .filter((validation: ValidatedArgument) => validation.argument);
}

// The name under which `aliasOf` records the callers' spellings of a module's default export.
const defaultExportName = 'default';

function isRelativeSpecifier(specifier: Node | undefined): boolean {
  return !!specifier && ts.isStringLiteralLike(specifier) && specifier.text.startsWith('.');
}

// Another spelling callers use for a function name: `import { find as lookup }`, `const lookup =
// find`, and a project module's default export read as `import loadDoc from './docs'` or `const
// loadDoc = require('./docs')`. Package imports are left out, so their calls cost no resolution.
function aliasOf(node: Node): { name: string; spelling: string } | undefined {
  if (
    ts.isFunctionDeclaration(node) &&
    node.name &&
    hasBitFlag(ts.getCombinedModifierFlags(node), ts.ModifierFlags.Default)
  )
    return { name: node.name.text, spelling: defaultExportName };
  if (ts.isExportAssignment(node) && ts.isIdentifier(node.expression))
    return { name: node.expression.text, spelling: defaultExportName };
  if (ts.isExportSpecifier(node) && node.propertyName && !node.isTypeOnly)
    return { name: node.propertyName.text, spelling: node.name.text };
  if (ts.isImportSpecifier(node) && node.propertyName)
    return { name: node.propertyName.text, spelling: node.name.text };
  if (ts.isImportClause(node) && node.name && isRelativeSpecifier(node.parent.moduleSpecifier))
    return { name: defaultExportName, spelling: node.name.text };
  if (!ts.isVariableDeclaration(node) || !ts.isIdentifier(node.name)) return;
  const initializer = stripExpression(node.initializer);
  if (initializer && ts.isIdentifier(initializer)) return { name: initializer.text, spelling: node.name.text };
  if (isRequireCall(initializer) && isRelativeSpecifier(initializer.arguments[0]))
    return { name: defaultExportName, spelling: node.name.text };
}

function functionName(fn: SignatureDeclaration): string | undefined {
  return fn.name && ts.isIdentifier(fn.name) ? fn.name.text : variableName(fn);
}

// `const helper = (value) => ...` is called by the variable's name; `this.find = (value) => ...` in
// an old-style constructor and `{ find: (value) => ... }` by the property's name. An anonymous
// `export default function`, `export default (value) => ...` or `module.exports = function` is
// called by whatever name its importer chose.
function variableName(fn: SignatureDeclaration): string | undefined {
  const declaration = fn.parent;
  if (ts.isVariableDeclaration(declaration) || ts.isPropertyAssignment(declaration))
    return ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
  if (ts.isExportAssignment(declaration) || hasBitFlag(ts.getCombinedModifierFlags(fn), ts.ModifierFlags.Default))
    return defaultExportName;
  if (
    ts.isBinaryExpression(declaration) &&
    declaration.right === fn &&
    declaration.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isPropertyAccessExpression(declaration.left)
  )
    return isModuleExports(declaration.left) ? defaultExportName : declaration.left.name.text;
}

function isModuleExports(target: PropertyAccessExpression): boolean {
  const receiver = stripExpression(target.expression);
  return target.name.text === 'exports' && ts.isIdentifier(receiver) && receiver.text === 'module';
}

export { createSummaries, isProjectSource, returnedExpressions, argumentValidations };
export type { TaintSummaryEngine };
