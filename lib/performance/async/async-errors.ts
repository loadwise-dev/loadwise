import path from 'node:path';
import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  resolveRequiredModule,
  staticPropertyName,
  symbolOf,
} from '../../shared/analysis/ast-semantics.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { isTempRoot } from '../../shared/project-root.js';
import { walkNodes } from '../../reliability/walk.js';
import { guardedRead, returnsStatus } from '../../reliability/callback-status.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  MethodDeclaration,
  Node,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import type {
  CheckerAdapter,
  PerformanceRuleContext,
  ProgramAdapter,
  SymbolAdapter,
  TypeAdapter,
} from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { parseJsonFile } from '../../shared/system/read-json.js';

type CallbackFunction = ArrowFunction | FunctionExpression;

interface DependencyVersions {
  express?: unknown;
}

interface PackageManifest {
  dependencies?: DependencyVersions;
  devDependencies?: DependencyVersions;
  peerDependencies?: DependencyVersions;
  version?: unknown;
}

const ROUTE_RULE = 'async-route-unhandled-rejection';
const CALLBACK_RULE = 'async-callback-unhandled-rejection';
const ROUTE_MESSAGE =
  'This async Express route handler has no try/catch around its awaits and no `next`, so on Express 4 a rejection never reaches the error middleware: the request hangs until it times out and Node logs an unhandled rejection. Catch the error and pass it to `next(error)`, wrap the handler (for example with express-async-handler), or upgrade to Express 5, which forwards rejections.';
const CALLBACK_MESSAGE =
  'This async callback is given to an emitter, timer or scheduler that ignores the promise it returns, so a rejection inside it is unhandled and, on Node 15 and later, crashes the process. Wrap the awaits in try/catch and log or handle the error.';
export const GUARDED_CALLBACK_MESSAGE =
  'The awaited helper handles rejections from the operation. Check the arguments, recovery code, and remaining callback work for a separate failure before adding a handler.';
const UNKNOWN_EXPRESS_REASON =
  'The Express version could not be read from package.json; Express 5 forwards async rejections to the error middleware, so this only matters on Express 4.';

const ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'all', 'use']);
const EMITTER_METHODS = new Set(['on', 'once', 'addListener']);
const TIMER_FUNCTIONS = new Set(['setTimeout', 'setInterval', 'setImmediate']);
const CRON_RECEIVER = /^(?:cron|nodeCron)$/;
const REQUEST_PARAMETER = /^_?req(?:uest)?$/;
const RESPONSE_PARAMETER = /^_?res(?:ponse)?$/;
const ASYNC_ERROR_PACKAGES = /['"]express-async-(?:errors|handler)['"]/;
const FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS = 5;
const EXPRESS_MODULE = 'express';
// Express's Application and Router types are declared in the serve-static-core typings, not in `express/`.
const EXPRESS_TYPE_PACKAGES = [EXPRESS_MODULE, '@types/express', '@types/express-serve-static-core'];
const WORKER_THREADS_MODULE = /['"](?:node:)?worker_threads['"]/;
const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies'] as const;

function isAsyncFunctionArgument(node: Node): node is CallbackFunction {
  return (
    (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) &&
    Boolean(node.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
  );
}

// A catch handles failures in its try block. Its own handler and finally block can still fail.
function isCaught(awaitNode: Node, owner: Node, acceptRouteCatch = false): boolean {
  // `await promise.catch(handler)` settles even when the promise rejects.
  if (ts.isAwaitExpression(awaitNode) && catchCall(awaitNode.expression)) return true;
  for (let child = awaitNode, parent: Node | undefined = awaitNode.parent; parent && parent !== owner;) {
    if (
      ts.isTryStatement(parent) &&
      parent.catchClause &&
      (child === parent.tryBlock || (acceptRouteCatch && child === parent.catchClause))
    )
      return true;
    child = parent;
    parent = parent.parent;
  }
  return false;
}

function catchCall(expression: Expression): CallExpression | undefined {
  const call = ts.skipOuterExpressions(expression);
  if (
    ts.isCallExpression(call) &&
    ts.isPropertyAccessExpression(call.expression) &&
    call.expression.name.text === 'catch'
  )
    return call;
}

function primitiveReturn(type: TypeAdapter): boolean {
  if (type.isUnion()) return !!type.types?.length && type.types.every(primitiveReturn);
  return Boolean(
    type.flags &
    (ts.TypeFlags.StringLike |
      ts.TypeFlags.NumberLike |
      ts.TypeFlags.BooleanLike |
      ts.TypeFlags.BigIntLike |
      ts.TypeFlags.ESSymbolLike |
      ts.TypeFlags.Undefined |
      ts.TypeFlags.Null |
      ts.TypeFlags.Void),
  );
}

function isLiteralPrimitive(node: Expression, checker: CheckerAdapter): boolean {
  return (
    isUnshadowedGlobal(node, 'undefined', checker) ||
    ts.isStringLiteralLike(node) ||
    ts.isNumericLiteral(node) ||
    ts.isBigIntLiteral(node) ||
    node.kind === ts.SyntaxKind.TrueKeyword ||
    node.kind === ts.SyntaxKind.FalseKeyword ||
    node.kind === ts.SyntaxKind.NullKeyword
  );
}

function isInertArgument(node: Expression, checker: CheckerAdapter): boolean {
  if (isLiteralPrimitive(node, checker)) return true;
  if (!ts.isIdentifier(node)) return false;
  const declaration = symbolOf(node, checker)?.valueDeclaration;
  return (
    !!declaration &&
    declaration.getSourceFile() === node.getSourceFile() &&
    (ts.isParameter(declaration) ||
      (ts.isVariableDeclaration(declaration) && !!declaration.initializer && declaration.end < node.pos))
  );
}

type LocalHelper = FunctionDeclaration | CallbackFunction | MethodDeclaration;
type HelperContainment = 'contained' | 'declared' | 'guarded' | 'unproven';
const helperContainmentByChecker = new WeakMap<CheckerAdapter, WeakMap<LocalHelper, HelperContainment>>();
const assignmentsByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, WeakSet<SymbolAdapter>>>();

function assignedBindings(sourceFile: SourceFile, checker: CheckerAdapter): WeakSet<SymbolAdapter> {
  let byFile = assignmentsByChecker.get(checker);
  if (!byFile) assignmentsByChecker.set(checker, (byFile = new WeakMap()));
  const known = byFile.get(sourceFile);
  if (known) return known;
  const assigned = new WeakSet<SymbolAdapter>();
  function markMember(receiver: Expression, name: string | undefined): void {
    let target = ts.skipOuterExpressions(receiver);
    let type = checker.getTypeAtLocation(target);
    // A const alias annotated as any can hide the instance type of its initializer.
    while (type.flags & ts.TypeFlags.Any && ts.isIdentifier(target)) {
      const initializer = constInitializer(target, checker);
      if (!initializer || initializer.end > target.pos) break;
      target = initializer;
      type = checker.getTypeAtLocation(target);
    }
    const symbol = name === undefined ? type.getSymbol() : type.getProperty(name);
    if (symbol) assigned.add(symbol);
  }
  function markAssignedProperties(call: CallExpression): void {
    const [receiver, ...sources] = call.arguments;
    for (const source of sources) {
      if (!ts.isObjectLiteralExpression(source)) {
        markMember(receiver, undefined);
        continue;
      }
      for (const property of source.properties) markMember(receiver, staticPropertyName(property.name));
    }
  }
  walkNodes(sourceFile, (node) => {
    let symbol: SymbolAdapter | undefined;
    if (ts.isIdentifier(node) && ts.isAssignmentTarget(node)) {
      symbol = symbolOf(node, checker);
    } else if (ts.isPropertyAccessExpression(node) && ts.isAssignmentTarget(node)) {
      symbol = checker.getSymbolAtLocation(node.name);
      if (!symbol) markMember(node.expression, node.name.text);
    } else if (ts.isElementAccessExpression(node) && ts.isAssignmentTarget(node)) {
      const key = ts.skipOuterExpressions(node.argumentExpression);
      const name = ts.isStringLiteralLike(key) ? key.text : checker.getTypeAtLocation(key).value;
      // A dynamic key could replace any field on this receiver.
      markMember(node.expression, typeof name === 'string' ? name : undefined);
    } else if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.arguments.length > 1
    ) {
      const method = node.expression.name.text;
      const receiver = node.expression.expression;
      if (method === 'assign' && isUnshadowedGlobal(receiver, 'Object', checker)) markAssignedProperties(node);
      else if (
        (method === 'defineProperty' && isUnshadowedGlobal(receiver, 'Object', checker)) ||
        (method === 'set' && isUnshadowedGlobal(receiver, 'Reflect', checker))
      ) {
        const key = ts.skipOuterExpressions(node.arguments[1]);
        markMember(node.arguments[0], ts.isStringLiteralLike(key) ? key.text : undefined);
      }
    }
    if (symbol) assigned.add(symbol);
  });
  byFile.set(sourceFile, assigned);
  return assigned;
}

// Only follow a private member when the file never assigns another implementation.
function stableLocalHelper(call: CallExpression, checker: CheckerAdapter): LocalHelper | undefined {
  const target = ts.skipOuterExpressions(call.expression);
  const member = ts.isPropertyAccessExpression(target) && target.expression.kind === ts.SyntaxKind.ThisKeyword;
  if (!member && !ts.isIdentifier(target)) return;
  const symbol = checker.getSymbolAtLocation(member ? target.name : target);
  const declarations = symbol?.declarations;
  if (!symbol || declarations?.length !== 1) return;
  const [declaration] = declarations;
  if (declaration.getSourceFile() !== call.getSourceFile()) return;
  if (!member && ts.isFunctionDeclaration(declaration)) {
    return assignedBindings(call.getSourceFile(), checker).has(symbol) ? undefined : declaration;
  }
  if (member) {
    if (
      !(ts.isPropertyDeclaration(declaration) || ts.isMethodDeclaration(declaration)) ||
      (ts.canHaveDecorators(declaration) && ts.getDecorators(declaration)?.length) ||
      !(
        ts.isPrivateIdentifier(declaration.name) ||
        declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.PrivateKeyword)
      ) ||
      assignedBindings(call.getSourceFile(), checker).has(symbol)
    )
      return;
    const owner = checker.getTypeAtLocation(declaration.parent).getSymbol();
    if (!owner || assignedBindings(call.getSourceFile(), checker).has(owner)) return;
    if (ts.isMethodDeclaration(declaration)) {
      if (
        !declaration.asteriskToken &&
        declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword)
      )
        return declaration;
      return;
    }
  } else if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))) return initializer;
}

function startsAsyncWork(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isAwaitExpression(node) || (ts.isCallExpression(node) && mayAdoptRejection(checker.getTypeAtLocation(node))))
    return true;
  return !!ts.forEachChild(node, (child) => startsAsyncWork(child, checker) || undefined);
}

function isDiagnostic(expression: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return false;
  const method = expression.expression;
  if (expression.arguments.some((argument) => startsAsyncWork(argument, checker))) return false;
  return (
    (isUnshadowedGlobal(method.expression, 'console', checker) &&
      ['error', 'warn', 'log'].includes(method.name.text)) ||
    (isUnshadowedGlobal(method.expression, 'window', checker) && method.name.text === 'alert')
  );
}

// A plain object with static data properties and no "then" cannot adopt a rejected promise.
function isDataObject(value: Expression, checker: CheckerAdapter): boolean {
  return (
    ts.isObjectLiteralExpression(value) &&
    value.properties.every(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
        property.name.text !== 'then' &&
        property.name.text !== '__proto__' &&
        !startsAsyncWork(property, checker),
    )
  );
}

function mayAdoptRejection(type: TypeAdapter): boolean {
  if (type.isUnion()) return !!type.types?.some(mayAdoptRejection);
  return (
    !!(
      type.flags &
      (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.TypeParameter | ts.TypeFlags.NonPrimitive)
    ) || !!type.getProperty('then')
  );
}

// A declared object type can hide a promise returned by the initializer.
function returnedValueMayAdoptRejection(value: Expression, type: TypeAdapter, checker: CheckerAdapter): boolean {
  while (ts.isIdentifier(value)) {
    if (!(type.flags & ts.TypeFlags.NonPrimitive) && mayAdoptRejection(type)) return true;
    const initializer = constInitializer(value, checker);
    if (!initializer || initializer.end > value.pos) break;
    value = initializer;
    type = checker.getTypeAtLocation(value);
  }
  return mayAdoptRejection(type);
}

// Even non-thenable data can throw while being constructed (e.g. { value: read() }).
function inertReturnExpression(value: Expression, checker: CheckerAdapter): boolean {
  const node = ts.skipOuterExpressions(value);
  if (ts.isArrayLiteralExpression(node))
    return node.elements.every((element) => ts.isOmittedExpression(element) || inertReturnExpression(element, checker));
  if (ts.isObjectLiteralExpression(node))
    return node.properties.every(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        staticPropertyName(property.name) !== undefined &&
        staticPropertyName(property.name) !== '__proto__' &&
        inertReturnExpression(ts.isPropertyAssignment(property) ? property.initializer : property.name, checker),
    );
  return isInertArgument(node, checker);
}

function isJsonParse(value: Expression, checker: CheckerAdapter): boolean {
  return (
    ts.isCallExpression(value) &&
    value.arguments.length === 1 &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'parse' &&
    isUnshadowedGlobal(value.expression.expression, 'JSON', checker)
  );
}

function recoveryBlock(block: Block, checker: CheckerAdapter): HelperContainment {
  let result: HelperContainment = 'contained';
  for (const statement of block.statements) {
    if (ts.isExpressionStatement(statement) && isDiagnostic(statement.expression, checker)) {
      result = 'guarded';
      continue;
    }
    if (!ts.isReturnStatement(statement)) return 'unproven';
    if (!statement.expression || isLiteralPrimitive(ts.skipOuterExpressions(statement.expression), checker)) continue;
    if (!returnsStatus(statement, checker)) return 'unproven';
    result = 'guarded';
  }
  return result;
}

function classifyPromiseCatch(call: CallExpression, checker: CheckerAdapter): HelperContainment {
  const method = call.expression;
  if (!ts.isPropertyAccessExpression(method)) return 'unproven';
  const promise = checker.getTypeAtLocation(method.expression).getSymbol();
  if (
    promise?.name !== 'Promise' ||
    !promise.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  )
    return 'unproven';
  const handler = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (
    !handler ||
    !(ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) ||
    handler.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) ||
    handler.parameters.some((parameter) => !ts.isIdentifier(parameter.name) || parameter.initializer)
  )
    return 'unproven';
  const handlesRejection = ts.isBlock(handler.body)
    ? recoveryBlock(handler.body, checker) !== 'unproven'
    : isLiteralPrimitive(handler.body, checker) || isDiagnostic(handler.body, checker);
  // The rejection is handled; the call producing the promise or its diagnostics could still throw.
  return handlesRejection ? 'guarded' : 'unproven';
}

function classifyLocalHelper(helper: LocalHelper, checker: CheckerAdapter): HelperContainment {
  const body = helper.body;
  if (!body || helper.parameters.some((parameter) => !ts.isIdentifier(parameter.name) || parameter.initializer))
    return 'unproven';
  const only = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const returned = ts.isBlock(body) ? only && ts.isReturnStatement(only) && only.expression : body;
  const call = returned && catchCall(returned);
  if (call) return classifyPromiseCatch(call, checker);
  const guarded = only ?? (ts.isBlock(body) && guardedRead(body, checker));
  if (
    !helper.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) ||
    !guarded ||
    !ts.isTryStatement(guarded) ||
    !guarded.catchClause ||
    guarded.finallyBlock ||
    (guarded.catchClause.variableDeclaration && !ts.isIdentifier(guarded.catchClause.variableDeclaration.name))
  )
    return 'unproven';
  const recovery = recoveryBlock(guarded.catchClause.block, checker);
  if (recovery === 'unproven') return recovery;
  let unproven = false;
  let declared = false;
  const declaredReturn = helper.type && checker.getAwaitedType(checker.getTypeAtLocation(helper.type));
  function visit(node: Node): void {
    if (unproven || ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node) && node.expression) {
      const returned = ts.skipOuterExpressions(node.expression);
      if (ts.isAwaitExpression(returned) || isJsonParse(returned, checker) || isDataObject(returned, checker)) return;
      const type = checker.getTypeAtLocation(returned);
      if (primitiveReturn(type)) return;
      if (
        type.flags & ts.TypeFlags.Any &&
        ts.isIdentifier(returned) &&
        declaredReturn &&
        primitiveReturn(declaredReturn)
      )
        declared = true;
      else unproven = true;
      return;
    }
    ts.forEachChild(node, visit);
  }
  visit(guarded.tryBlock);
  if (unproven) return 'unproven';
  if (!only || ts.isMethodDeclaration(helper)) return 'guarded';
  return declared ? 'declared' : recovery;
}

function localHelperContainment(expression: Expression, checker: CheckerAdapter): HelperContainment {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call)) return 'unproven';
  let propertyArgument = false;
  for (const argument of call.arguments) {
    let root = ts.skipOuterExpressions(argument);
    while (ts.isPropertyAccessExpression(root)) root = root.expression;
    if (!(root.kind === ts.SyntaxKind.ThisKeyword || isInertArgument(root, checker))) return 'unproven';
    if (root !== argument) propertyArgument = true;
  }
  const helper = stableLocalHelper(call, checker);
  if (!helper) return 'unproven';
  let byHelper = helperContainmentByChecker.get(checker);
  if (!byHelper) helperContainmentByChecker.set(checker, (byHelper = new WeakMap()));
  let result = byHelper.get(helper);
  if (!result) {
    result = classifyLocalHelper(helper, checker);
    byHelper.set(helper, result);
  }
  return result === 'contained' && propertyArgument ? 'guarded' : result;
}

// Awaits of `fn` itself (nested functions handle their own) that a try/catch does not cover.
function callbackAwaitContainment(fn: CallbackFunction, checker?: CheckerAdapter): HelperContainment {
  let found: HelperContainment = 'contained';
  let sawHelper = false;
  const exits: Node[] = [];
  function visit(node: Node): void {
    if (found === 'unproven' || (node !== fn && ts.isFunctionLike(node))) return;
    if (checker && (ts.isThrowStatement(node) || (ts.isReturnStatement(node) && node.expression))) exits.push(node);
    const awaits = ts.isAwaitExpression(node) || (ts.isForOfStatement(node) && node.awaitModifier);
    // The route rule deliberately credits an explicit error handler; callback helpers need stricter containment.
    if (awaits && !isCaught(node, fn, !checker)) {
      const containment =
        checker && ts.isAwaitExpression(node) ? localHelperContainment(node.expression, checker) : 'unproven';
      sawHelper = true;
      if (containment === 'unproven' || containment === 'declared' || found === 'contained') found = containment;
    }
    ts.forEachChild(node, visit);
  }
  visit(fn.body);
  // A handled await cannot cover a separate throw or a returned promise that the caller ignores.
  if (
    checker &&
    sawHelper &&
    exits.some((exit) => {
      if (ts.isThrowStatement(exit)) return !isCaught(exit, fn);
      if (!ts.isReturnStatement(exit) || !exit.expression) return false;
      const value = ts.skipOuterExpressions(exit.expression);
      if (ts.isAwaitExpression(value)) return false;
      const type = checker.getTypeAtLocation(value);
      return (
        !primitiveReturn(type) &&
        (returnedValueMayAdoptRejection(value, type, checker) || !inertReturnExpression(value, checker))
      );
    })
  )
    return 'unproven';
  return found;
}

function parameterName(parameter: ParameterDeclaration): string | undefined {
  return parameter && ts.isIdentifier(parameter.name) ? parameter.name.text : undefined;
}

function looksLikeExpressHandler(fn: CallbackFunction): boolean {
  const [request, response] = fn.parameters.map(parameterName);
  // A third parameter is `next` (or an error handler's), so the handler can forward errors itself.
  return fn.parameters.length === 2 && REQUEST_PARAMETER.test(request ?? '') && RESPONSE_PARAMETER.test(response ?? '');
}

const asyncErrorPackagePrograms = new WeakMap<ProgramAdapter, boolean>();

// express-async-errors patches Express globally, so one import anywhere covers every handler.
function programPatchesAsyncErrors(program: ProgramAdapter, sourceFile: SourceFile): boolean {
  const files = program?.getSourceFiles?.() ?? program?.getToolingSourceFiles?.();
  if (!files) return ASYNC_ERROR_PACKAGES.test(sourceFile.text);
  const known = asyncErrorPackagePrograms.get(program);
  if (known !== undefined) return known;
  const patched = files.some(
    (source) =>
      !source.isDeclarationFile &&
      !normalizeSlashes(source.fileName).includes('/node_modules/') &&
      ASYNC_ERROR_PACKAGES.test(source.text),
  );
  asyncErrorPackagePrograms.set(program, patched);
  return patched;
}

function readManifest(directory: string): PackageManifest | undefined {
  try {
    return parseJsonFile(path.join(directory, 'package.json'));
  } catch {
    return undefined;
  }
}

function expressRange(manifest: PackageManifest | undefined): string | undefined {
  for (const field of DEPENDENCY_FIELDS) {
    const range = manifest?.[field]?.express;
    if (typeof range === 'string') return range;
  }
}

// Major version from a plain range such as `4.18.2`, `^4.18.2`, `~4` or `4.x`; anything else is
// unknown.
function majorOf(range: string): number | undefined {
  const match = /^[\^~=v]*\s*(\d+)(?:\.[\dxX*]+)*$/.exec(range.trim());
  return match ? Number(match[1]) : undefined;
}

// A range such as `>=4 <6`, `workspace:*`, `catalog:` or `latest` names no major, but the installed
// package does.
function installedExpressMajor(fromDirectory: string): number | undefined {
  for (let directory = fromDirectory; ; directory = path.dirname(directory)) {
    const installed = readManifest(path.join(directory, 'node_modules', 'express'));
    if (typeof installed?.version === 'string') return majorOf(installed.version);
    if (path.dirname(directory) === directory || isTempRoot(directory)) return undefined;
  }
}

interface ExpressDependency {
  declared: boolean;
  major?: number;
}

const expressDependenciesByProgram = new WeakMap<object, Map<string, ExpressDependency>>();

// Whether the nearest package.json that lists express declares it, and the Express major that
// resolves to, cached per program and folder.
function expressDependency(program: ProgramAdapter, fileName: string): ExpressDependency {
  const cacheKey = program ?? expressDependenciesByProgram;
  let dependencies = expressDependenciesByProgram.get(cacheKey);
  if (!dependencies) {
    dependencies = new Map();
    expressDependenciesByProgram.set(cacheKey, dependencies);
  }
  const start = path.dirname(fileName);
  const known = dependencies.get(start);
  if (known) return known;
  let dependency: ExpressDependency = { declared: false };
  for (let directory = start; ; directory = path.dirname(directory)) {
    const range = expressRange(readManifest(directory));
    if (range !== undefined) {
      dependency = { declared: true, major: majorOf(range) ?? installedExpressMajor(directory) };
      break;
    }
    if (path.dirname(directory) === directory || isTempRoot(directory)) break;
  }
  dependencies.set(start, dependency);
  return dependency;
}

function expressMajor(program: ProgramAdapter, fileName: string): number | undefined {
  return expressDependency(program, fileName).major;
}

// A file can register many routes. Whether require is shadowed depends on the current checker.
const expressImports = new WeakMap<CheckerAdapter, WeakMap<SourceFile, boolean>>();

function loadsExpress(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isImportDeclaration(node))
    return ts.isStringLiteralLike(node.moduleSpecifier) && node.moduleSpecifier.text === EXPRESS_MODULE;
  if (ts.isExternalModuleReference(node))
    return ts.isStringLiteralLike(node.expression) && node.expression.text === EXPRESS_MODULE;
  if (!ts.isCallExpression(node)) return false;
  if (node.expression.kind !== ts.SyntaxKind.ImportKeyword)
    return resolveRequiredModule(node, checker)?.module === EXPRESS_MODULE;
  const [specifier] = node.arguments;
  return !!specifier && ts.isStringLiteralLike(specifier) && specifier.text === EXPRESS_MODULE;
}

function importsExpress(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  let byFile = expressImports.get(checker);
  if (!byFile) expressImports.set(checker, (byFile = new WeakMap()));
  const known = byFile.get(sourceFile);
  if (known !== undefined) return known;
  let found = false;
  walkNodes(sourceFile, (node) => {
    found = loadsExpress(node, checker);
    return found;
  });
  byFile.set(sourceFile, found);
  return found;
}

// The file imports express itself, or the receiver is typed by it.
function usesExpress(receiver: Expression, sourceFile: SourceFile, context: PerformanceRuleContext): boolean {
  return importsExpress(sourceFile, context.checker) || context.isPackageType(receiver, EXPRESS_TYPE_PACKAGES);
}

function checkRoute(node: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || !ROUTE_METHODS.has(callee.name.text)) return;
  const handlers = node.arguments.filter(
    (argument): argument is CallbackFunction =>
      isAsyncFunctionArgument(argument) &&
      looksLikeExpressHandler(argument) &&
      callbackAwaitContainment(argument) === 'unproven',
  );
  if (handlers.length === 0) return;
  const sourceFile = node.getSourceFile();
  if (programPatchesAsyncErrors(context.program, sourceFile)) return;
  const { declared, major } = expressDependency(context.program, sourceFile.fileName);
  // Fastify, Hono and Polka register `app.get(path, async (req, res) => ...)` too.
  if (!declared && !usesExpress(callee.expression, sourceFile, context)) return;
  if (major !== undefined && major >= FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS) return;
  for (const handler of handlers) {
    context.report(handler, ROUTE_RULE, ROUTE_MESSAGE, major === undefined ? UNKNOWN_EXPRESS_REASON : undefined);
  }
}

function isCallbackTaker(callee: Expression): boolean {
  if (ts.isIdentifier(callee)) return TIMER_FUNCTIONS.has(callee.text);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const method = callee.name.text;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (EMITTER_METHODS.has(method)) return true;
  if (!ts.isIdentifier(receiver)) return false;
  if (method === 'nextTick') return receiver.text === 'process';
  if (method === 'schedule') return CRON_RECEIVER.test(receiver.text);
  return false;
}

// A rejection inside a worker thread's message handler ends only that worker, and the parent's
// `error` event reports it. Swallowing it there would leave the parent waiting for a reply that
// never comes.
function isWorkerPortHandler(callee: Expression, sourceFile: SourceFile): boolean {
  if (!ts.isPropertyAccessExpression(callee) || !EMITTER_METHODS.has(callee.name.text)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  return ts.isIdentifier(receiver) && receiver.text === 'parentPort' && WORKER_THREADS_MODULE.test(sourceFile.text);
}

// `traverse.on(predicate, handler)` registers a visitor whose caller awaits it, not an event listener:
// an emitter names its event with a string or symbol, never a function.
function registersPredicate(node: CallExpression, callee: Expression, checker: CheckerAdapter | undefined): boolean {
  if (!ts.isPropertyAccessExpression(callee) || !EMITTER_METHODS.has(callee.name.text) || !node.arguments.length)
    return false;
  const eventName = ts.skipOuterExpressions(node.arguments[0]);
  if (ts.isArrowFunction(eventName) || ts.isFunctionExpression(eventName)) return true;
  return (checker?.getTypeAtLocation(eventName).getCallSignatures().length ?? 0) > 0;
}

function checkCallback(node: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(node.expression);
  if (!isCallbackTaker(callee) || !node.arguments.some((argument) => isAsyncFunctionArgument(argument))) return;
  if (isWorkerPortHandler(callee, node.getSourceFile())) return;
  if (registersPredicate(node, callee, context.checker)) return;
  const testReason =
    classifyExecutionContext(node.getSourceFile()).runtime === 'test-fixture'
      ? 'Runs in a test fixture rather than a production process.'
      : undefined;
  for (const argument of node.arguments) {
    if (!isAsyncFunctionArgument(argument)) continue;
    const containment = callbackAwaitContainment(argument, context.checker);
    if (containment === 'contained') continue;
    const helperReason =
      containment === 'declared'
        ? 'The local helper declares a primitive result and catches failures, although a returned value is untyped.'
        : containment === 'guarded'
          ? 'The local helper handles the awaited rejection. Check argument evaluation, recovery code, and remaining callback work for independent failures.'
          : undefined;
    const message = containment === 'guarded' ? GUARDED_CALLBACK_MESSAGE : CALLBACK_MESSAGE;
    context.report(argument, CALLBACK_RULE, message, helperReason ?? testReason);
  }
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  checkRoute(node, context);
  checkCallback(node, context);
}

export { check, expressMajor, FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS };
