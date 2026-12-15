// Find writes that can replace a file, including writes through supported wrappers.
import { constants } from 'node:fs';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { isAccess } from './source-helpers.js';
import {
  effectiveProperty,
  forEachExecutedNode,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type { CallExpression, Expression, FunctionLikeDeclaration, Node } from 'typescript';
import {
  exportOf,
  isConstDeclaration,
  isFsModule,
  isFunctionNode,
  maxDepth,
  outermost,
  pathKeys,
  referencesOf,
  stableParameter,
  within,
} from './parse-failure-paths.js';
import type { Scan, Write } from './types/parse-failure.js';

const copyMethods = new Set([
  'copy',
  'copyFile',
  'copyFileSync',
  'copySync',
  'cp',
  'cpSync',
  'move',
  'moveSync',
  'rename',
  'renameSync',
]);
const fsExtraWrite = /^(?:write|output)(?:Json|JSON|File)(?:Sync)?$/;
const validCopyModeBits = constants.COPYFILE_EXCL | constants.COPYFILE_FICLONE | constants.COPYFILE_FICLONE_FORCE;

function prototypeMayInheritOptions(initializer: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(initializer);
  // A null prototype cannot supply options, and JavaScript ignores primitive prototype initializers.
  return (
    value.kind !== ts.SyntaxKind.NullKeyword &&
    value.kind !== ts.SyntaxKind.TrueKeyword &&
    value.kind !== ts.SyntaxKind.FalseKeyword &&
    !ts.isStringLiteralLike(value) &&
    !ts.isNumericLiteral(value) &&
    !ts.isBigIntLiteral(value) &&
    !isUnshadowedGlobal(value, 'undefined', checker)
  );
}

function resolveOptions(options: Expression, scan: Scan): Expression | undefined {
  let value = unwrapExpression(options);
  if (ts.isIdentifier(value)) {
    const declaration = scan.checker.getSymbolAtLocation(value)?.declarations?.[0];
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !ts.isIdentifier(declaration.name) ||
      !isConstDeclaration(declaration) ||
      !declaration.initializer ||
      declaration.getSourceFile() !== value.getSourceFile() ||
      declaration.end > value.getStart() ||
      referencesOf(declaration, declaration.name, scan, declaration.getSourceFile()).some((use) => use !== value)
    )
      return;
    value = unwrapExpression(declaration.initializer);
  }
  if (
    ts.isObjectLiteralExpression(value) &&
    value.properties.some(
      (property) =>
        ts.isPropertyAssignment(property) &&
        !ts.isComputedPropertyName(property.name) &&
        staticPropertyName(property.name) === '__proto__' &&
        prototypeMayInheritOptions(property.initializer, scan.checker),
    )
  )
    return;
  return value;
}

// `flag: 'wx'` creates the file only when it is missing and `'a'` or `'r+'` keep what is there.
function canReplaceWithOptions(options: Expression | undefined, stream: boolean, scan: Scan): boolean {
  if (!options) return true;
  const value = resolveOptions(options, scan);
  if (!value) return false;
  if (value.kind === ts.SyntaxKind.NullKeyword || (!stream && ts.isStringLiteralLike(value))) return true;
  if (!ts.isObjectLiteralExpression(value)) return false;
  const descriptor = stream ? effectiveProperty(value, 'fd') : undefined;
  if (
    descriptor &&
    (descriptor === 'unknown' ||
      !ts.isPropertyAssignment(descriptor) ||
      unwrapExpression(descriptor.initializer).kind !== ts.SyntaxKind.NullKeyword)
  )
    return false;
  const property = effectiveProperty(value, stream ? 'flags' : 'flag');
  if (!property) return true;
  if (property === 'unknown' || !ts.isPropertyAssignment(property)) return false;
  const flag = unwrapExpression(property.initializer);
  return ts.isStringLiteralLike(flag) && !/(?:^[ar])|x/.test(flag.text);
}

function canReplaceWithCp(options: Expression | undefined, scan: Scan): boolean {
  if (!options || isUnshadowedGlobal(unwrapExpression(options), 'undefined', scan.checker)) return true;
  const value = resolveOptions(options, scan);
  if (!value || !ts.isObjectLiteralExpression(value) || effectiveProperty(value, 'filter')) return false;
  const force = effectiveProperty(value, 'force');
  return (
    !force ||
    (force !== 'unknown' &&
      ts.isPropertyAssignment(force) &&
      unwrapExpression(force.initializer).kind === ts.SyntaxKind.TrueKeyword)
  );
}

function copyMode(mode: Expression | undefined, checker: CheckerAdapter): number | undefined {
  const value = unwrapExpression(mode);
  if (!value || isUnshadowedGlobal(value, 'undefined', checker)) return 0;
  if (ts.isNumericLiteral(value)) {
    const mode = Number(value.text);
    return Number.isInteger(mode) && mode >= 0 && mode <= validCopyModeBits ? mode : undefined;
  }
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.BarToken) {
    const left = copyMode(value.left, checker);
    const right = copyMode(value.right, checker);
    return left !== undefined && right !== undefined ? left | right : undefined;
  }
  if (!isAccess(value)) return;
  const target = exportOf(value.expression, checker);
  if (!target || !isFsModule(target.module) || target.name !== 'constants') return;
  const name = staticMemberName(value);
  if (name === 'COPYFILE_EXCL' || name === 'COPYFILE_FICLONE' || name === 'COPYFILE_FICLONE_FORCE')
    return constants[name];
}

function canReplaceWithMove(options: Expression | undefined, scan: Scan): boolean {
  if (!options) return false;
  const value = resolveOptions(options, scan);
  if (!value || !ts.isObjectLiteralExpression(value)) return false;
  const overwrite = effectiveProperty(value, 'overwrite');
  return (
    overwrite !== undefined &&
    overwrite !== 'unknown' &&
    ts.isPropertyAssignment(overwrite) &&
    unwrapExpression(overwrite.initializer).kind === ts.SyntaxKind.TrueKeyword
  );
}

function canReplaceWithCopy(module: string, name: string, options: Expression | undefined, scan: Scan): boolean {
  if (name === 'copyFile' || name === 'copyFileSync') {
    const mode = copyMode(options, scan.checker);
    return mode !== undefined && (mode & constants.COPYFILE_EXCL) === 0;
  }
  if (name === 'cp' || name === 'cpSync') return canReplaceWithCp(options, scan);
  if (name === 'move' || name === 'moveSync') return module === 'fs-extra' && canReplaceWithMove(options, scan);
  return copyMethods.has(name);
}

// The argument holding the path a call replaces.
function directWriteIndex(call: CallExpression, scan: Scan): number | undefined {
  const target = exportOf(call.expression, scan.checker);
  if (!target) return;
  const { module, name } = target;
  if (module === 'write-file-atomic') return name === 'default' || name === '*' || name === 'sync' ? 0 : undefined;
  if (!isFsModule(module)) return;
  const callbackOnly = module === 'fs' && ['writeFile', 'copyFile', 'cp'].includes(name) && call.arguments.length === 3;
  const options = callbackOnly ? undefined : call.arguments.at(2);
  if (name === 'writeFile' || name === 'writeFileSync')
    return canReplaceWithOptions(options, false, scan) ? 0 : undefined;
  if (name === 'createWriteStream') return canReplaceWithOptions(call.arguments.at(1), true, scan) ? 0 : undefined;
  if (canReplaceWithCopy(module, name, options, scan)) return 1;
  if (module === 'fs-extra' && fsExtraWrite.test(name)) return 0;
}

function isCopy(call: CallExpression, checker: CheckerAdapter): boolean {
  const target = exportOf(call.expression, checker);
  return target !== undefined && isFsModule(target.module) && copyMethods.has(target.name);
}

function calledFunction(call: CallExpression, checker: CheckerAdapter): FunctionLikeDeclaration | undefined {
  const callee = unwrapExpression(call.expression);
  if (!ts.isIdentifier(callee)) return;
  let symbol = checker.getSymbolAtLocation(callee);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.declarations?.[0];
  if (!declaration || declaration.getSourceFile().isDeclarationFile) return;
  if (ts.isFunctionDeclaration(declaration)) return declaration.body ? declaration : undefined;
  if (!ts.isVariableDeclaration(declaration) || !isConstDeclaration(declaration)) return;
  const initializer = unwrapExpression(declaration.initializer);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

// The parameter a path inside `fn` is: the parameter itself, a `const` holding it, `realpathSync(it)`,
// `path.resolve(it)`, or a conditional choosing between those.
function parameterIndex(
  expression: Expression | undefined,
  fn: FunctionLikeDeclaration,
  scan: Scan,
  depth = 0,
): number | undefined {
  const value = unwrapExpression(expression);
  if (!value || depth > maxDepth) return;
  if (ts.isAwaitExpression(value)) return parameterIndex(value.expression, fn, scan, depth + 1);
  if (ts.isConditionalExpression(value)) {
    const chosen = parameterIndex(value.whenTrue, fn, scan, depth + 1);
    return chosen === parameterIndex(value.whenFalse, fn, scan, depth + 1) ? chosen : undefined;
  }
  if (ts.isCallExpression(value)) {
    const target = exportOf(value.expression, scan.checker);
    const resolves =
      target !== undefined &&
      ((target.module === 'path' && (target.name === 'resolve' || target.name === 'normalize')) ||
        (isFsModule(target.module) && (target.name === 'realpath' || target.name === 'realpathSync')));
    return resolves && value.arguments.length === 1
      ? parameterIndex(value.arguments[0], fn, scan, depth + 1)
      : undefined;
  }
  if (!ts.isIdentifier(value)) return;
  const declaration = scan.checker.getSymbolAtLocation(value)?.declarations?.[0];
  if (!declaration) return;
  if (ts.isParameter(declaration))
    return declaration.parent === fn && stableParameter(declaration, scan)
      ? fn.parameters.indexOf(declaration)
      : undefined;
  if (ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration))
    return parameterIndex(declaration.initializer, fn, scan, depth + 1);
}

// The parameters a function in the program replaces the file at, such as a `writeFileAtomic(filename, text)` helper.
function wrapperIndexes(fn: FunctionLikeDeclaration, scan: Scan): number[] {
  const cached = scan.wrappers.get(fn);
  if (cached) return cached;
  const indexes: number[] = [];
  scan.wrappers.set(fn, indexes);
  if (fn.body)
    forEachExecutedNode(fn.body, (node) => {
      if (!ts.isCallExpression(node) || !directBodyCall(node, fn, scan.checker)) return;
      const argument = directWriteIndex(node, scan);
      const index = argument === undefined ? undefined : parameterIndex(node.arguments.at(argument), fn, scan);
      if (index !== undefined && index >= 0 && !indexes.includes(index)) indexes.push(index);
    });
  return indexes;
}

function writtenPaths(call: CallExpression, scan: Scan): Expression[] {
  if (call.arguments.some(ts.isSpreadElement)) return [];
  const index = directWriteIndex(call, scan);
  if (index !== undefined) return call.arguments.slice(index, index + 1);
  const fn = calledFunction(call, scan.checker);
  return fn ? wrapperIndexes(fn, scan).flatMap((wrapped) => call.arguments.slice(wrapped, wrapped + 1)) : [];
}

function isProcessExit(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  const name = staticMemberName(callee);
  return (
    isAccess(callee) &&
    (name === 'exit' || name === 'abort') &&
    isUnshadowedGlobal(unwrapExpression(callee.expression), 'process', checker)
  );
}

function mayExit(statement: Node, checker: CheckerAdapter, target?: Node): boolean {
  let exits = false;
  forEachExecutedNode(statement, (node) => {
    // An enclosing return, throw, or exit call evaluates its operands before exiting.
    if (target && (node.pos >= target.pos || within(target, node))) return;
    if (ts.isReturnStatement(node)) {
      // A function invoked while evaluating this expression can return without stopping the caller.
      const owner = ts.findAncestor(node, isFunctionNode);
      if (!owner || !within(owner, statement) || (target && within(target, owner))) exits = true;
    } else if (
      ts.isThrowStatement(node) ||
      ts.isBreakStatement(node) ||
      ts.isContinueStatement(node) ||
      (ts.isCallExpression(node) && isProcessExit(node, checker))
    )
      exits = true;
  });
  return exits;
}

function directBodyCall(call: CallExpression, owner: FunctionLikeDeclaration, checker: CheckerAdapter): boolean {
  if (!owner.body || !ts.isBlock(owner.body)) return false;
  let expression = outermost(call);
  if (ts.isAwaitExpression(expression.parent)) expression = outermost(expression.parent);
  const statement = expression.parent;
  if (!ts.isExpressionStatement(statement) || statement.parent !== owner.body) return false;
  return owner.body.statements.every(
    (earlier) =>
      earlier.pos >= statement.pos ||
      ((ts.isVariableStatement(earlier) || ts.isExpressionStatement(earlier)) && !mayExit(earlier, checker)),
  );
}

function collectWrites(scan: Scan): Write[] {
  const writes: Write[] = [];
  walkNodes(scan.sourceFile, (node) => {
    if (!ts.isCallExpression(node)) return;
    for (const path of writtenPaths(node, scan)) {
      const keys = new Set(pathKeys(path, scan, false));
      if (keys.size > 0) writes.push({ call: node, path, keys });
    }
  });
  return writes;
}

export {
  callSites,
  enclosingFunctions,
  executedOwner,
  isConstDeclaration,
  isFunctionNode,
  isLive,
  isParser,
  isPublic,
  maxCallerDepth,
  memberOf,
  namedFunction,
  outermost,
  parsedReadPath,
  pathKeys,
  readKind,
  referencesOf,
  within,
} from './parse-failure-paths.js';
export { collectWrites, directBodyCall, isCopy, isProcessExit, mayExit };
