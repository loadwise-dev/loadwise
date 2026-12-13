// Resolve filesystem imports, reads, path identities and callers for the parse-failure rule.
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { isAccess } from './source-helpers.js';
import {
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  staticPropertyName,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { moduleName } from '../security/bindings.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  CallExpression,
  ClassLikeDeclaration,
  Expression,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import type { Scan } from './types/parse-failure.js';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';

interface ModuleExport {
  readonly module: string;
  readonly name: string;
}

interface NamedFunction {
  readonly name: Identifier;
  readonly declaration: Node;
}

const maxDepth = 4;
const maxCallerDepth = 2;

const fsModules = new Set(['fs', 'fs-extra', 'graceful-fs']);
const parsers = new Map<string, readonly string[]>([
  ['yaml', ['parse']],
  ['js-yaml', ['load', 'safeLoad']],
  ['json5', ['parse']],
  ['toml', ['parse']],
  ['@iarna/toml', ['parse']],
  ['smol-toml', ['parse']],
]);
const fsExtraRead = /^read(?:Json|JSON)(?:Sync)?$/;

function outermost(node: Node): Node {
  const inner = unwrapExpression(node);
  let current = node;
  while (current.parent && unwrapExpression(current.parent) === inner) current = current.parent;
  return current;
}

function idOf(node: Node, scan: Scan): number {
  let id = scan.ids.get(node);
  if (id === undefined) {
    id = scan.ids.size;
    scan.ids.set(node, id);
  }
  return id;
}

function within(node: Node, container: Node): boolean {
  return node.pos >= container.pos && node.end <= container.end;
}

function isFunctionNode(node: Node): node is FunctionLikeDeclaration {
  return (
    (ts.isFunctionDeclaration(node) ||
      ts.isFunctionExpression(node) ||
      ts.isArrowFunction(node) ||
      ts.isMethodDeclaration(node) ||
      ts.isGetAccessorDeclaration(node) ||
      ts.isSetAccessorDeclaration(node) ||
      ts.isConstructorDeclaration(node)) &&
    node.body !== undefined
  );
}

function isImmediatelyInvoked(fn: Node): boolean {
  if (!ts.isFunctionExpression(fn) && !ts.isArrowFunction(fn)) return false;
  const outer = outermost(fn);
  return ts.isCallExpression(outer.parent) && outer.parent.expression === outer;
}

// The function whose body runs `node` when it runs; undefined at module level.
function executedOwner(node: Node): FunctionLikeDeclaration | undefined {
  for (let current = node.parent; current; current = current.parent)
    if (isFunctionNode(current) && !isImmediatelyInvoked(current)) return current;
}

function enclosingFunctions(node: Node): FunctionLikeDeclaration[] {
  const found: FunctionLikeDeclaration[] = [];
  for (let current = node.parent; current; current = current.parent) if (isFunctionNode(current)) found.push(current);
  return found;
}

function aliasesDefaultFsPromises(identifier: Identifier, checker: CheckerAdapter): boolean {
  const alias = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!alias || !ts.isVariableDeclaration(alias) || !isConstDeclaration(alias) || !alias.initializer) return false;
  const initializer = unwrapExpression(alias.initializer);
  if (!isAccess(initializer) || staticMemberName(initializer) !== 'promises') return false;
  const receiver = unwrapExpression(initializer.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = checker.getSymbolAtLocation(receiver)?.declarations?.[0];
  if (
    !declaration ||
    !ts.isImportClause(declaration) ||
    declaration.isTypeOnly ||
    !ts.isImportDeclaration(declaration.parent)
  )
    return false;
  const specifier = declaration.parent.moduleSpecifier;
  return ts.isStringLiteralLike(specifier) && (specifier.text === 'node:fs' || specifier.text === 'fs');
}

// `fs`, `fs/promises`, `fs.promises` and other whole modules, as an import, a require or a `const` alias of one.
function moduleOf(expression: Expression, checker: CheckerAdapter): string | undefined {
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const binding = resolveImportedBinding(value, checker);
    if (!binding) return aliasesDefaultFsPromises(value, checker) ? 'fs/promises' : undefined;
    if (binding.exported === 'promises' && fsModules.has(binding.module)) return 'fs/promises';
    return binding.exported === '*' || binding.exported === 'default' ? binding.module : undefined;
  }
  if (ts.isCallExpression(value)) {
    const [specifier] = value.arguments;
    if (value.arguments.length !== 1 || !ts.isStringLiteralLike(specifier)) return;
    return isUnshadowedGlobal(value.expression, 'require', checker) ? moduleName(specifier.text) : undefined;
  }
  if (
    isAccess(value) &&
    staticMemberName(value) === 'promises' &&
    fsModules.has(moduleOf(value.expression, checker) ?? '')
  )
    return 'fs/promises';
}

// The module export an expression names: `readFileSync` imported from fs, `fs.writeFile`, `yaml.load`.
function exportOf(expression: Expression, checker: CheckerAdapter): ModuleExport | undefined {
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const binding = resolveImportedBinding(value, checker);
    return binding?.exported === undefined ? undefined : { module: binding.module, name: binding.exported };
  }
  if (!isAccess(value)) return;
  const module = moduleOf(value.expression, checker);
  const name = staticMemberName(value);
  return module === undefined || name === undefined ? undefined : { module, name };
}

function isFsModule(module: string): boolean {
  return module === 'fs/promises' || fsModules.has(module);
}

function changesWorkingDirectory(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callee = unwrapExpression(node.expression);
  if (isAccess(callee)) {
    if (staticMemberName(callee) !== 'chdir') return false;
    if (isUnshadowedGlobal(unwrapExpression(callee.expression), 'process', checker)) return true;
  }
  const target = exportOf(callee, checker);
  return target?.module === 'process' && target.name === 'chdir';
}

function readKind(call: CallExpression, checker: CheckerAdapter): 'text' | 'json' | undefined {
  const target = exportOf(call.expression, checker);
  if (!target || !isFsModule(target.module)) return;
  if (target.module === 'fs/promises') return target.name === 'readFile' ? 'text' : undefined;
  if (target.name === 'readFileSync') return 'text';
  if (target.module !== 'fs-extra') return;
  if (target.name === 'readFile') return 'text';
  return fsExtraRead.test(target.name) ? 'json' : undefined;
}

function isParser(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (
    isAccess(value) &&
    staticMemberName(value) === 'parse' &&
    isUnshadowedGlobal(unwrapExpression(value.expression), 'JSON', checker)
  )
    return true;
  const target = exportOf(value, checker);
  return target !== undefined && parsers.get(target.module)?.includes(target.name) === true;
}

function textReadPath(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  const value = unwrapExpression(expression);
  const read = ts.isAwaitExpression(value) ? unwrapExpression(value.expression) : value;
  if (!ts.isCallExpression(read)) return;
  if (readKind(read, checker) === 'text') return read.arguments.at(0);
  const callee = unwrapExpression(read.expression);
  if (!isAccess(callee) || staticMemberName(callee) !== 'toString' || read.arguments.length !== 0) return;
  const buffer = unwrapExpression(callee.expression);
  if (ts.isCallExpression(buffer) && readKind(buffer, checker) === 'text') return buffer.arguments.at(0);
}

// The path a parse call reads: `JSON.parse(fs.readFileSync(path, 'utf8'))`, the same through a variable holding the
// text, or fs-extra's `readJsonSync(path)`.
function parsedReadPath(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  if (readKind(call, checker) === 'json') return call.arguments.at(0);
  const [text] = call.arguments;
  if (!text || !isParser(call.expression, checker)) return;
  const direct = textReadPath(text, checker);
  if (direct) return direct;
  const value = unwrapExpression(text);
  if (!ts.isIdentifier(value)) return;
  const declaration = checker.getSymbolAtLocation(value)?.declarations?.[0];
  return declaration &&
    ts.isVariableDeclaration(declaration) &&
    isConstDeclaration(declaration) &&
    declaration.initializer &&
    declaration.end <= call.getStart() &&
    executedOwner(declaration) === executedOwner(call)
    ? textReadPath(declaration.initializer, checker)
    : undefined;
}

// `scope` must be the same on every call for one declaration: the result is cached.
function referencesOf(declaration: Node, name: Identifier, scan: Scan, scope: Node = scan.sourceFile): Identifier[] {
  const cached = scan.references.get(declaration);
  if (cached) return cached;
  const found: Identifier[] = [];
  walkNodes(scope, (node) => {
    if (!ts.isIdentifier(node) || node === name || node.text !== name.text) return;
    const symbol =
      ts.isShorthandPropertyAssignment(node.parent) && node.parent.name === node
        ? scan.checker.getShorthandAssignmentValueSymbol(node.parent)
        : scan.checker.getSymbolAtLocation(node);
    if (symbol?.declarations?.includes(declaration)) found.push(node);
  });
  scan.references.set(declaration, found);
  return found;
}

// A function declaration, or a function held by a `const`.
function namedFunction(fn: FunctionLikeDeclaration): NamedFunction | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name && { name: fn.name, declaration: fn };
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return;
  const outer = outermost(fn);
  const holder = outer.parent;
  return ts.isVariableDeclaration(holder) &&
    holder.initializer === outer &&
    ts.isIdentifier(holder.name) &&
    isConstDeclaration(holder)
    ? { name: holder.name, declaration: holder }
    : undefined;
}

// A method, or a function held by a class property, with the class or object literal it belongs to.
function memberOf(fn: FunctionLikeDeclaration): { container: Node; name: string; member: Node } | undefined {
  let member: Node = fn;
  if (ts.isArrowFunction(fn) || ts.isFunctionExpression(fn)) {
    const holder = outermost(fn).parent;
    if (!ts.isPropertyDeclaration(holder)) return;
    member = holder;
  } else if (!ts.isMethodDeclaration(fn)) return;
  if (!ts.isMethodDeclaration(member) && !ts.isPropertyDeclaration(member)) return;
  const name = staticPropertyName(member.name);
  return name === undefined ? undefined : { container: member.parent, name, member };
}

function isThisCall(node: Node, member: Node, checker: CheckerAdapter): node is CallExpression {
  if (!ts.isCallExpression(node)) return false;
  const callee = unwrapExpression(node.expression);
  return (
    isAccess(callee) &&
    unwrapExpression(callee.expression).kind === ts.SyntaxKind.ThisKeyword &&
    checker
      .getSymbolAtLocation(ts.isPropertyAccessExpression(callee) ? callee.name : callee)
      ?.declarations?.includes(member) === true
  );
}

function callSites(fn: FunctionLikeDeclaration, scan: Scan): CallExpression[] {
  const cached = scan.callSites.get(fn);
  if (cached) return cached;
  const calls: CallExpression[] = [];
  scan.callSites.set(fn, calls);
  const named = namedFunction(fn);
  const member = named ? undefined : memberOf(fn);
  if (named) {
    for (const reference of referencesOf(named.declaration, named.name, scan)) {
      const outer = outermost(reference);
      if (ts.isCallExpression(outer.parent) && outer.parent.expression === outer) calls.push(outer.parent);
    }
  } else if (member) {
    walkNodes(member.container, (node) => {
      if (isThisCall(node, member.member, scan.checker)) calls.push(node);
    });
  }
  return calls;
}

function hasExportModifier(node: Node): boolean {
  return (
    (ts.isFunctionDeclaration(node) || ts.isVariableStatement(node) || ts.isClassDeclaration(node)) &&
    node.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword) === true
  );
}

function isCommonJsExports(target: Expression, checker: CheckerAdapter): boolean {
  let root = unwrapExpression(target);
  while (isAccess(root)) {
    if (
      isUnshadowedGlobal(unwrapExpression(root.expression), 'module', checker) &&
      staticMemberName(root) === 'exports'
    )
      return true;
    root = unwrapExpression(root.expression);
  }
  return isUnshadowedGlobal(root, 'exports', checker);
}

// `export { name }`, `export default name`, `module.exports = { name }` or `exports.name = name`.
function isExportReference(reference: Identifier, checker: CheckerAdapter): boolean {
  let node: Node = reference;
  while (
    ts.isShorthandPropertyAssignment(node.parent) ||
    (ts.isPropertyAssignment(node.parent) && node.parent.initializer === node) ||
    ts.isObjectLiteralExpression(node.parent) ||
    ts.isParenthesizedExpression(node.parent)
  )
    node = node.parent;
  const parent = node.parent;
  if (ts.isExportAssignment(parent)) return true;
  return (
    ts.isBinaryExpression(parent) &&
    parent.right === node &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    isCommonJsExports(parent.left, checker)
  );
}

function isExportedName(declaration: Node, name: Identifier | undefined, scan: Scan): boolean {
  const statement = ts.isVariableDeclaration(declaration) ? declaration.parent.parent : declaration;
  if (hasExportModifier(statement)) return true;
  if (!name || statement.parent !== scan.sourceFile) return false;
  const listed = scan.sourceFile.statements.some(
    (candidate) =>
      ts.isExportDeclaration(candidate) &&
      !candidate.moduleSpecifier &&
      candidate.exportClause !== undefined &&
      ts.isNamedExports(candidate.exportClause) &&
      candidate.exportClause.elements.some((element) => (element.propertyName ?? element.name).text === name.text),
  );
  return (
    listed || referencesOf(declaration, name, scan).some((reference) => isExportReference(reference, scan.checker))
  );
}

// Exported from the module, or a public method of an exported class: callers elsewhere can read and write in turn.
function isPublic(fn: FunctionLikeDeclaration, scan: Scan): boolean {
  const member = memberOf(fn);
  if (member) {
    const { container, member: declaration } = member;
    if (!ts.isClassLike(container) || !(ts.isMethodDeclaration(declaration) || ts.isPropertyDeclaration(declaration)))
      return false;
    if (ts.isPrivateIdentifier(declaration.name)) return false;
    const hidden = declaration.modifiers?.some(
      (modifier) => modifier.kind === ts.SyntaxKind.PrivateKeyword || modifier.kind === ts.SyntaxKind.ProtectedKeyword,
    );
    return hidden !== true && isExportedName(container, container.name, scan);
  }
  const named = namedFunction(fn);
  return named !== undefined && isExportedName(named.declaration, named.name, scan);
}

// A named function nothing refers to never runs, so a write in it does not count.
function isLiveFunction(fn: FunctionLikeDeclaration, scan: Scan): boolean {
  if (isImmediatelyInvoked(fn)) return true;
  const named = namedFunction(fn);
  if (!named) return true;
  return (
    isPublic(fn, scan) || referencesOf(named.declaration, named.name, scan).some((reference) => !within(reference, fn))
  );
}

function isLive(node: Node, scan: Scan): boolean {
  return enclosingFunctions(node).every((fn) => isLiveFunction(fn, scan));
}

function thisClass(node: Node): ClassLikeDeclaration | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isArrowFunction(current)) continue;
    if (ts.isClassLike(current)) return current;
    if (ts.isFunctionDeclaration(current) || ts.isFunctionExpression(current)) return;
    if (isFunctionNode(current)) return ts.isClassLike(current.parent) ? current.parent : undefined;
  }
}

const parameterWritesByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, WeakSet<ParameterDeclaration>>>();

function assignedParameters(sourceFile: SourceFile, checker: CheckerAdapter): WeakSet<ParameterDeclaration> {
  let byFile = parameterWritesByChecker.get(checker);
  if (!byFile) parameterWritesByChecker.set(checker, (byFile = new WeakMap()));
  const cached = byFile.get(sourceFile);
  if (cached) return cached;
  // Several stream pairs can use different parameters from the same file. Index only assignment
  // targets once, using binding identity to distinguish shadowed and destructured parameters.
  const written = new WeakSet<ParameterDeclaration>();
  walkNodes(sourceFile, (node) => {
    if (!ts.isIdentifier(node) || !ts.isAssignmentTarget(node)) return;
    for (const declaration of symbolOf(node, checker)?.declarations ?? []) {
      if (ts.isParameter(declaration) && declaration.name !== node) written.add(declaration);
    }
  });
  byFile.set(sourceFile, written);
  return written;
}

function stableParameter(parameter: ParameterDeclaration, scan: Scan): boolean {
  return (
    ts.isIdentifier(parameter.name) &&
    !parameter.dotDotDotToken &&
    !assignedParameters(parameter.getSourceFile(), scan.checker).has(parameter)
  );
}

// Keys naming the file a path expression stands for: a stable binding, a static string or a readonly property.
// Map a reader parameter only when there is one call site, so ordering and path evidence refer to the same call.
function pathKeys(expression: Expression | undefined, scan: Scan, mapParameters: boolean, depth = 0): string[] {
  const value = unwrapExpression(expression);
  if (!value || depth > maxDepth) return [];
  if (ts.isStringLiteralLike(value)) return [`s:${value.text}`];
  if (value.kind === ts.SyntaxKind.ThisKeyword) {
    const owner = thisClass(value);
    return owner ? [`t:${idOf(owner, scan)}`] : [];
  }
  if (isAccess(value)) {
    const name = staticMemberName(value);
    if (name === undefined) return [];
    const property = scan.checker.getSymbolAtLocation(ts.isPropertyAccessExpression(value) ? value.name : value)
      ?.declarations?.[0];
    if (
      !property ||
      (!ts.isPropertyDeclaration(property) && !ts.isParameter(property)) ||
      !property.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ReadonlyKeyword)
    )
      return [];
    return pathKeys(value.expression, scan, mapParameters, depth).map((key) => `${key}.${idOf(property, scan)}`);
  }
  if (!ts.isIdentifier(value)) return [];
  const declaration = scan.checker.getSymbolAtLocation(value)?.declarations?.[0];
  if (
    !declaration ||
    (!(ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration)) &&
      !(ts.isParameter(declaration) && stableParameter(declaration, scan)))
  )
    return [];
  const keys = [`b:${idOf(declaration, scan)}`];
  if (ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration))
    keys.push(...pathKeys(declaration.initializer, scan, mapParameters, depth + 1));
  if (
    mapParameters &&
    depth < maxCallerDepth &&
    ts.isParameter(declaration) &&
    ts.isIdentifier(declaration.name) &&
    !declaration.dotDotDotToken &&
    isFunctionNode(declaration.parent)
  ) {
    const index = declaration.parent.parameters.indexOf(declaration);
    const calls = callSites(declaration.parent, scan);
    if (calls.length === 1 && !calls[0].arguments.slice(0, index + 1).some(ts.isSpreadElement))
      keys.push(...pathKeys(calls[0].arguments.at(index), scan, true, depth + 1));
  }
  return keys;
}

export {
  callSites,
  changesWorkingDirectory,
  enclosingFunctions,
  executedOwner,
  exportOf,
  isConstDeclaration,
  isFsModule,
  isFunctionNode,
  isLive,
  isParser,
  isPublic,
  maxCallerDepth,
  maxDepth,
  memberOf,
  namedFunction,
  outermost,
  parsedReadPath,
  pathKeys,
  readKind,
  referencesOf,
  stableParameter,
  within,
};
