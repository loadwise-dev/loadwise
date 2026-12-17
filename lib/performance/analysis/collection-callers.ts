// The functions a collection trace steps into and the call sites that feed a parameter, across the
// files of the program. Kept apart from the classifier so the provenance walk stays small.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { isTestSource } from './review-context.js';
import type { CallExpression, Expression, FunctionLikeDeclaration, Identifier, Node, SourceFile } from 'typescript';
import type { ProgramAdapter, SymbolAdapter } from '../../shared/types.js';

type ResolveSymbol = (node: Node) => SymbolAdapter | undefined;

const MAX_PARAMETER_CALLERS = 10;

function isFunctionWithBody(node: Node): node is FunctionLikeDeclaration {
  return (
    (ts.isFunctionDeclaration(node) ||
      ts.isMethodDeclaration(node) ||
      ts.isFunctionExpression(node) ||
      ts.isArrowFunction(node) ||
      ts.isGetAccessorDeclaration(node)) &&
    node.body !== undefined
  );
}

function returnedExpressions(fn: FunctionLikeDeclaration): Expression[] {
  const body = fn.body;
  if (!body) return [];
  if (!ts.isBlock(body)) return [body];
  const returned: Expression[] = [];
  (function visit(node: Node): void {
    if (node !== body && ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node) && node.expression) returned.push(node.expression);
    ts.forEachChild(node, visit);
  })(body);
  return returned;
}

function isProjectSource(file: SourceFile): boolean {
  return !file.isDeclarationFile && !file.fileName.includes('/node_modules/');
}

// The project function a callee names, in this file or an imported one; package code is opaque.
function calledFunction(call: CallExpression, resolve: ResolveSymbol): FunctionLikeDeclaration | undefined {
  const callee = call.expression;
  const name = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  const declaration = resolve(name)?.valueDeclaration;
  if (!declaration || !isProjectSource(declaration.getSourceFile())) return;
  if (isFunctionWithBody(declaration)) return declaration;
  if (ts.isVariableDeclaration(declaration) && declaration.initializer) {
    const initializer = ts.skipOuterExpressions(declaration.initializer);
    if (isFunctionWithBody(initializer)) return initializer;
  }
}

function functionName(fn: FunctionLikeDeclaration): Identifier | undefined {
  // A default export can be imported under any name, so a name search would miss its callers.
  if (hasBitFlag(ts.getCombinedModifierFlags(fn), ts.ModifierFlags.Default)) return;
  if (fn.name && ts.isIdentifier(fn.name)) return fn.name;
  const parent = fn.parent;
  if ((ts.isVariableDeclaration(parent) || ts.isPropertyAssignment(parent)) && ts.isIdentifier(parent.name))
    return parent.name;
}

// The call `reference` makes; undefined when the function is used as a value instead.
function invocationOf(reference: Identifier): CallExpression | undefined {
  const callee =
    ts.isPropertyAccessExpression(reference.parent) && reference.parent.name === reference
      ? reference.parent
      : reference;
  const parent = callee.parent;
  if (ts.isCallExpression(parent) && parent.expression === callee) return parent;
}

// Uses that neither call the function nor hand it on: types, and imports or re-exports
// that keep its name, so the calls they lead to are still found by name.
function isPassiveUse(reference: Identifier): boolean {
  const callee =
    ts.isPropertyAccessExpression(reference.parent) && reference.parent.name === reference
      ? reference.parent
      : reference;
  const parent = callee.parent;
  if (ts.isImportSpecifier(parent) || ts.isExportSpecifier(parent)) return !parent.propertyName;
  return ts.isTypeQueryNode(parent);
}

// Keyed by program too: callers depend on the program's files, and an editor reuses function nodes across programs.
const callersByProgram = new WeakMap<ProgramAdapter, WeakMap<Node, readonly CallExpression[] | undefined>>();
// Per file, its identifiers by name, and per identifier the declaration it resolves to: every traced
// function then only resolves the identifiers it has not seen yet, instead of re-walking each file.
const identifiersByFile = new WeakMap<SourceFile, Map<string, Identifier[]>>();
// Keyed by program too: an editor can reuse an unchanged file in a new program whose imports resolve elsewhere.
const resolvedByProgram = new WeakMap<ProgramAdapter, WeakMap<Identifier, Node | undefined>>();

function identifiersNamed(file: SourceFile, name: string): readonly Identifier[] {
  let byName = identifiersByFile.get(file);
  if (!byName) {
    const index = new Map<string, Identifier[]>();
    (function visit(node: Node): void {
      if (ts.isIdentifier(node)) {
        const list = index.get(node.text);
        if (list) list.push(node);
        else index.set(node.text, [node]);
      }
      ts.forEachChild(node, visit);
    })(file);
    identifiersByFile.set(file, index);
    byName = index;
  }
  return byName.get(name) ?? [];
}

function resolvedDeclaration(
  identifier: Identifier,
  program: ProgramAdapter,
  resolve: ResolveSymbol,
): Node | undefined {
  let resolved = resolvedByProgram.get(program);
  if (!resolved) {
    resolved = new WeakMap();
    resolvedByProgram.set(program, resolved);
  }
  if (!resolved.has(identifier)) resolved.set(identifier, resolve(identifier)?.valueDeclaration);
  return resolved.get(identifier);
}

// A function no other module can name: declared inside another scope, or at the top of an ES module
// without any export. Its callers can only be in its own file.
function isModulePrivate(fn: FunctionLikeDeclaration, name: Identifier): boolean {
  const declaration = ts.isFunctionDeclaration(fn) ? fn : fn.parent;
  if (!ts.isFunctionDeclaration(declaration) && !ts.isVariableDeclaration(declaration)) return false;
  const statement = ts.isFunctionDeclaration(declaration) ? declaration : declaration.parent.parent;
  const source = fn.getSourceFile();
  if (statement.parent !== source) return true;
  if (!ts.isExternalModule(source) || /\b(?:module\.)?exports\b/.test(source.text)) return false;
  const modifierFlags = ts.getCombinedModifierFlags(declaration);
  if (hasBitFlag(modifierFlags, ts.ModifierFlags.Export) || hasBitFlag(modifierFlags, ts.ModifierFlags.Default))
    return false;
  return !source.statements.some(
    (candidate) =>
      (ts.isExportAssignment(candidate) &&
        ts.isIdentifier(candidate.expression) &&
        candidate.expression.text === name.text) ||
      (ts.isExportDeclaration(candidate) &&
        !!candidate.exportClause &&
        ts.isNamedExports(candidate.exportClause) &&
        candidate.exportClause.elements.some((element) => (element.propertyName ?? element.name).text === name.text)),
  );
}

function filesThatCanCall(
  fn: FunctionLikeDeclaration,
  name: Identifier,
  program: ProgramAdapter,
): readonly SourceFile[] {
  if (isModulePrivate(fn, name)) return [fn.getSourceFile()];
  return (program.getSourceFiles?.() ?? []).filter(isProjectSource);
}

// Adds the calls to `name` in `file` to `callers`; false when a use hands the function on as a value
// or the callers pass the limit.
interface CallerSearch {
  name: Identifier;
  targets: ReadonlySet<Node>;
  callers: CallExpression[];
}

function collectCallersInFile(
  file: SourceFile,
  { name, targets, callers }: CallerSearch,
  program: ProgramAdapter,
  resolve: ResolveSymbol,
): boolean {
  for (const node of identifiersNamed(file, name.text)) {
    if (node === name) continue;
    const declaration = resolvedDeclaration(node, program, resolve);
    if (!declaration || !targets.has(declaration)) continue;
    const site = invocationOf(node);
    if (site) callers.push(site);
    else if (!isPassiveUse(node)) return false;
    if (callers.length > MAX_PARAMETER_CALLERS) return false;
  }
  return true;
}

// Every invocation of `fn` in the program; undefined when it is passed as a value or has too many callers.
function callersOf(
  fn: FunctionLikeDeclaration,
  program: ProgramAdapter,
  resolve: ResolveSymbol,
): readonly CallExpression[] | undefined {
  let callersByFunction = callersByProgram.get(program);
  if (!callersByFunction) {
    callersByFunction = new WeakMap();
    callersByProgram.set(program, callersByFunction);
  }
  if (callersByFunction.has(fn)) return callersByFunction.get(fn);
  const name = functionName(fn);
  const callers = name ? collectCallers(fn, name, program, resolve) : undefined;
  callersByFunction.set(fn, callers);
  return callers;
}

function collectCallers(
  fn: FunctionLikeDeclaration,
  name: Identifier,
  program: ProgramAdapter,
  resolve: ResolveSymbol,
): CallExpression[] | undefined {
  const callers: CallExpression[] = [];
  const targets = new Set<Node>([fn, name.parent]);
  // Tests call production code with small fixtures, which say nothing about the sizes it really gets.
  const testCallersCount = isTestSource(fn.getSourceFile().fileName);
  for (const file of filesThatCanCall(fn, name, program)) {
    if (!file.text.includes(name.text)) continue;
    if (!testCallersCount && isTestSource(file.fileName)) continue;
    if (!collectCallersInFile(file, { name, targets, callers }, program, resolve)) return undefined;
  }
  return callers;
}

export { calledFunction, callersOf, isFunctionWithBody, returnedExpressions };
