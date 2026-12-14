// File text split on a literal '\n' keeps the '\r' of every CRLF line ending, which can change the result of an exact comparison
// (`=== '## [Unreleased]'`, `endsWith`, a `$`-anchored regex, `lines.indexOf(...)`) in a file checked out
// with CRLF endings. LF-only files behave as intended.
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { hasAbruptFinallyOverride, identifierBinding, references, runtimeParameters } from './crlf-references.js';
import type { LocalFunction, Scan } from './crlf-references.js';
import { isAccess, isEqualityOperator, isIgnoredSource } from './source-helpers.js';
import {
  effectiveProperty,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { moduleName } from '../security/bindings.js';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import type {
  ArrowFunction,
  CallExpression,
  ElementAccessExpression,
  Expression,
  FunctionExpression,
  Identifier,
  Node,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';

type FsModule = 'fs' | 'fs/promises';

const maxFollowDepth = 4;
const maxDerivedArrays = 8;
const lineCallbacks = new Set([
  'every',
  'filter',
  'find',
  'findIndex',
  'findLast',
  'findLastIndex',
  'flatMap',
  'forEach',
  'map',
  'some',
]);
const elementPreservingMethods = new Set(['filter', 'slice']);
const lineSearchMethods = new Set(['includes', 'indexOf', 'lastIndexOf']);
const whitespaceTrims = new Set(['trim', 'trimEnd', 'trimStart']);
const literalEndPattern = /^\^?[^\\^$.*+?()[\]{}|\r\n]+\$$/;
const textEncodings = new Set(['utf8', 'utf-8', 'utf16le', 'utf-16le', 'ucs2', 'ucs-2', 'latin1', 'binary', 'ascii']);

// The node whose parent shows how a value is used, past parentheses, `as`, `!` and `satisfies`.
function outermost(node: Node): Node {
  let current = node;
  while (
    ts.isParenthesizedExpression(current.parent) ||
    ts.isAsExpression(current.parent) ||
    ts.isNonNullExpression(current.parent) ||
    ts.isSatisfiesExpression(current.parent) ||
    ts.isTypeAssertionExpression(current.parent)
  )
    current = current.parent;
  return current;
}

function constInitializer(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = identifierBinding(identifier, checker)?.declarations?.[0];
  return declaration && ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration)
    ? declaration.initializer
    : undefined;
}

// A string literal, or a `const` bound to one.
function staticString(expression: Expression | undefined, checker: CheckerAdapter, depth = 0): string | undefined {
  const value = unwrapExpression(expression);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isIdentifier(value) && depth < maxFollowDepth)
    return staticString(constInitializer(value, checker), checker, depth + 1);
}

// A literal a CRLF line can never equal: one without a '\r' of its own. The empty string is left out because the
// element after a final line break is '' in a CRLF file too, so `line === ''` and `lines.indexOf('')` still match.
function lineLiteral(expression: Expression | undefined, scan: Scan): string | undefined {
  const text = staticString(expression, scan.checker);
  return text === undefined || text === '' || text.includes('\r') ? undefined : text;
}

// Match a nonempty literal suffix with an end anchor, optionally anchored at the start as well.
function endAnchoredRegex(expression: Expression | undefined, scan: Scan, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (!value) return false;
  if (ts.isIdentifier(value) && depth < maxFollowDepth)
    return endAnchoredRegex(constInitializer(value, scan.checker), scan, depth + 1);
  if (!ts.isRegularExpressionLiteral(value)) return false;
  const separator = value.text.lastIndexOf('/');
  const source = value.text.slice(1, separator);
  const flags = value.text.slice(separator + 1);
  return !/[ms]/.test(flags) && literalEndPattern.test(source);
}

function asFsModule(name: string): FsModule | undefined {
  return name === 'fs' || name === 'fs/promises' ? name : undefined;
}

// `fs`, `fs/promises` and `fs.promises` as an import, a require or a `const` alias of one.
function fsModuleOf(expression: Expression, checker: CheckerAdapter): FsModule | undefined {
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const binding = resolveImportedBinding(value, checker);
    if (!binding) return;
    if (binding.module === 'fs' && binding.exported === 'promises') return 'fs/promises';
    return binding.exported === '*' || binding.exported === 'default' ? asFsModule(binding.module) : undefined;
  }
  if (ts.isCallExpression(value)) {
    const [specifier] = value.arguments;
    if (value.arguments.length !== 1 || !ts.isStringLiteralLike(specifier)) return;
    return isUnshadowedGlobal(value.expression, 'require', checker)
      ? asFsModule(moduleName(specifier.text))
      : undefined;
  }
  if (isAccess(value) && staticMemberName(value) === 'promises' && fsModuleOf(value.expression, checker) === 'fs')
    return 'fs/promises';
}

function readKind(call: CallExpression, checker: CheckerAdapter): 'sync' | 'promise' | 'callback' | undefined {
  const callee = unwrapExpression(call.expression);
  let module: FsModule | undefined;
  let name: string | undefined;
  if (ts.isIdentifier(callee)) {
    const binding = resolveImportedBinding(callee, checker);
    module = binding && asFsModule(binding.module);
    name = binding?.exported;
  } else if (isAccess(callee)) {
    module = fsModuleOf(callee.expression, checker);
    name = staticMemberName(callee);
  }
  if (module === 'fs' && name === 'readFileSync') return 'sync';
  if (module === 'fs' && name === 'readFile') return 'callback';
  if (module === 'fs/promises' && name === 'readFile') return 'promise';
}

function isTextEncoding(encoding: string | undefined): boolean {
  return encoding !== undefined && textEncodings.has(encoding.toLowerCase());
}

function isDefaultEncoding(encoding: Expression | undefined, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(encoding);
  return !value || value.kind === ts.SyntaxKind.NullKeyword || isUnshadowedGlobal(value, 'undefined', checker);
}

function readEncoding(call: CallExpression, checker: CheckerAdapter): 'text' | 'buffer' | undefined {
  const options = unwrapExpression(call.arguments.at(1));
  let encoding = options;
  if (options && ts.isObjectLiteralExpression(options)) {
    const property = effectiveProperty(options, 'encoding');
    if (property === 'unknown') return;
    if (!property && options.properties.some((member) => staticPropertyName(member.name) === '__proto__')) return;
    if (property && !ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    encoding = property && (ts.isPropertyAssignment(property) ? property.initializer : property.name);
  }
  const name = staticString(encoding, checker);
  if (isTextEncoding(name)) return 'text';
  if (name === '' || isDefaultEncoding(encoding, checker)) return 'buffer';
}

// The call of `method` on `receiver`: `receiver.method(...)` or `receiver['method'](...)`.
function methodCall(receiver: Node, method?: (name: string) => boolean): CallExpression | undefined {
  const outer = outermost(receiver);
  const access = outer.parent;
  if (!isAccess(access) || access.expression !== outer) return;
  const name = staticMemberName(access);
  if (name === undefined || (method && !method(name))) return;
  const call = access.parent;
  return ts.isCallExpression(call) && call.expression === access ? call : undefined;
}

function methodName(call: CallExpression): string | undefined {
  return staticMemberName(call.expression);
}

function decodedRead(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const conversion = methodCall(value, (name) => name === 'toString');
  if (!conversion || conversion.arguments.length > 1) return;
  const [codec] = conversion.arguments;
  const codecValue = unwrapExpression(codec);
  if (
    !codecValue ||
    isUnshadowedGlobal(codecValue, 'undefined', checker) ||
    isTextEncoding(staticString(codec, checker))
  )
    return conversion;
}

// Text comes from a synchronous read, the awaited promise (including const aliases), or a successful read callback.
function readText(call: CallExpression, scan: Scan): Expression[] {
  const { checker } = scan;
  const kind = readKind(call, checker);
  if (!kind) return [];
  const encoding = readEncoding(call, checker);
  if (kind === 'callback') {
    if (encoding !== 'text' || call.arguments.length !== 3 || call.arguments.some(ts.isSpreadElement)) return [];
    const callback = localFunction(call.arguments[2], scan);
    if (!callback || (!ts.isArrowFunction(callback) && callback.asteriskToken)) return [];
    // A default initializer supplies text on failure, when Node omits the data argument.
    if (runtimeParameters(callback).at(1)?.initializer) return [];
    return parameterReferences(callback, 1, scan);
  }
  const values =
    kind === 'promise'
      ? sameValues(call, scan).flatMap((value) => {
          const awaited = outermost(value).parent;
          return ts.isAwaitExpression(awaited) ? [awaited] : [];
        })
      : [call];
  if (encoding === 'text') return values;
  if (encoding !== 'buffer') return [];
  return values.flatMap((value) => {
    const text = decodedRead(value, checker);
    return text ? [text] : [];
  });
}

function isWritten(reference: Node): boolean {
  return ts.isAssignmentTarget(outermost(reference));
}

function isFunctionValue(node: Node | undefined): node is ArrowFunction | FunctionExpression {
  return node !== undefined && (ts.isArrowFunction(node) || ts.isFunctionExpression(node));
}

// An inline callback, or a function declared in this file that a name refers to.
function localFunction(expression: Expression | undefined, scan: Scan): LocalFunction | undefined {
  const value = unwrapExpression(expression);
  if (!value) return;
  if (isFunctionValue(value)) return value;
  if (!ts.isIdentifier(value)) return;
  const declarations = scan.checker.getSymbolAtLocation(value)?.declarations ?? [];
  for (const declaration of declarations) {
    if (declaration.getSourceFile().fileName !== scan.sourceFile.fileName) return;
    if (ts.isFunctionDeclaration(declaration) && declaration.body) {
      if (declaration.name && references(declaration.name, declaration, scan.sourceFile, scan).some(isWritten)) return;
      return declaration;
    }
    if (ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration)) {
      const initializer = unwrapExpression(declaration.initializer);
      return isFunctionValue(initializer) ? initializer : undefined;
    }
  }
}

// The references of a simple, never reassigned parameter.
function parameterReferences(fn: LocalFunction, index: number, scan: Scan): Identifier[] {
  const parameter = runtimeParameters(fn).at(index);
  if (!parameter || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) return [];
  const found = references(parameter.name, parameter, fn, scan);
  return found.some(isWritten) ? [] : found;
}

function returningFunction(outer: Node): LocalFunction | undefined {
  const parent = outer.parent;
  if (ts.isArrowFunction(parent) && parent.body === outer) return parent;
  if (!ts.isReturnStatement(parent)) return;
  const candidate = ts.findAncestor(parent, ts.isFunctionLike);
  const fn = candidate && (ts.isFunctionDeclaration(candidate) || isFunctionValue(candidate)) ? candidate : undefined;
  // A generator call returns the suspended generator, never the value in its return statement.
  if (fn && !ts.isArrowFunction(fn) && fn.asteriskToken) return;
  return fn && !hasAbruptFinallyOverride(parent, fn) ? fn : undefined;
}

// A returned value can only be tied to a single direct call. Passing the function as a value
// permits another invocation, such as a file-read callback whose return value is discarded.
function soleDirectCall(fn: LocalFunction, scan: Scan): CallExpression | undefined {
  let name: Identifier | undefined;
  let declaration: Node = fn;
  if (ts.isFunctionDeclaration(fn)) name = fn.name;
  else {
    const holder = outermost(fn).parent;
    if (ts.isVariableDeclaration(holder) && ts.isIdentifier(holder.name) && isConstDeclaration(holder)) {
      name = holder.name;
      declaration = holder;
    }
  }
  if (!name) return;
  let call: CallExpression | undefined;
  for (const reference of references(name, declaration, scan.sourceFile, scan)) {
    const outer = outermost(reference);
    if (call || !ts.isCallExpression(outer.parent) || outer.parent.expression !== outer) return;
    call = outer.parent;
  }
  return call;
}

// Where the same value shows up next: the references of a `const` it initializes, the parameter of a function in
// this file it is passed to, and the calls of a function in this file that returns it.
function nextValues(value: Expression, scan: Scan, seen: Set<Node>): Expression[] {
  const outer = outermost(value);
  const parent = outer.parent;
  if (ts.isVariableDeclaration(parent)) {
    if (parent.initializer !== outer || !ts.isIdentifier(parent.name) || !isConstDeclaration(parent)) return [];
    if (seen.has(parent)) return [];
    seen.add(parent);
    return references(parent.name, parent, scan.sourceFile, scan);
  }
  if (ts.isCallExpression(parent) && parent.expression !== outer) {
    const fn = localFunction(parent.expression, scan);
    const index = parent.arguments.findIndex((argument) => argument === outer);
    if (index < 0 || parent.arguments.slice(0, index).some(ts.isSpreadElement)) return [];
    const params = fn ? runtimeParameters(fn) : undefined;
    const parameter = params?.[index];
    if (!fn || !parameter || seen.has(parameter)) return [];
    seen.add(parameter);
    return parameterReferences(fn, index, scan);
  }
  const fn = returningFunction(outer);
  if (!fn || seen.has(fn)) return [];
  seen.add(fn);
  const call = soleDirectCall(fn, scan);
  return call ? [call] : [];
}

function sameValues(root: Expression, scan: Scan): Expression[] {
  const found: Expression[] = [];
  const seen = new Set<Node>();
  const pending = [{ value: root, depth: 0 }];
  for (let item = pending.pop(); item; item = pending.pop()) {
    found.push(item.value);
    if (item.depth >= maxFollowDepth) continue;
    for (const value of nextValues(item.value, scan, seen)) pending.push({ value, depth: item.depth + 1 });
  }
  return found;
}

// `text.split('\n')`, also after `trim()`, `trimEnd()` or `trimStart()`.
function newlineSplit(text: Expression, scan: Scan): CallExpression | undefined {
  let call = methodCall(text);
  while (call) {
    const name = methodName(call);
    if (name === 'split') {
      const [separator, limit] = call.arguments;
      const count = unwrapExpression(limit);
      if (count && (!ts.isNumericLiteral(count) || Number(count.text) >>> 0 === 0)) return;
      return staticString(separator, scan.checker) === '\n' ? call : undefined;
    }
    const preservesText = name === 'toString' && call.arguments.length === 0;
    if (!preservesText && (name === undefined || !whitespaceTrims.has(name))) return;
    call = methodCall(call);
  }
}

// The exact comparison a line takes part in, if any.
function exactComparison(line: Expression, scan: Scan, eachLine: boolean): Node | undefined {
  const outer = outermost(line);
  const parent = outer.parent;
  const literal = (expression: Expression | undefined): boolean => lineLiteral(expression, scan) !== undefined;
  if (ts.isBinaryExpression(parent) && isEqualityOperator(parent.operatorToken.kind)) {
    const other = parent.left === outer ? parent.right : parent.left;
    return literal(other) || (eachLine && staticString(other, scan.checker) === '') ? parent : undefined;
  }
  if (ts.isSwitchStatement(parent) && parent.expression === outer)
    return parent.caseBlock.clauses.find((clause) => ts.isCaseClause(clause) && literal(clause.expression));
  const call = methodCall(outer);
  if (call) {
    const name = methodName(call);
    const [argument] = call.arguments;
    if (name === 'endsWith') return call.arguments.length === 1 && literal(argument) ? call : undefined;
    if (name === 'match') return endAnchoredRegex(argument, scan) ? call : undefined;
    return;
  }
  if (!ts.isCallExpression(parent) || parent.arguments[0] !== outer || !isAccess(parent.expression)) return;
  const name = staticMemberName(parent.expression);
  return (name === 'test' || name === 'exec') && endAnchoredRegex(parent.expression.expression, scan)
    ? parent
    : undefined;
}

function forOfLineReferences(outer: Node, scan: Scan): Identifier[] {
  const loop = outer.parent;
  if (!ts.isForOfStatement(loop) || loop.expression !== outer) return [];
  const list = loop.initializer;
  if (!ts.isVariableDeclarationList(list)) return [];
  const [declaration] = list.declarations;
  if (!declaration || !ts.isIdentifier(declaration.name)) return [];
  const found = references(declaration.name, declaration, loop, scan);
  return found.some(isWritten) ? [] : found;
}

function fixedIndex(node: Expression | undefined, scan: Scan): string | undefined {
  const value = unwrapExpression(node);
  if (!value) return;
  const key = ts.isNumericLiteral(value) ? String(Number(value.text)) : staticString(value, scan.checker);
  return key !== undefined && /^(?:0|[1-9]\d*)$/.test(key) ? key : undefined;
}

// Only direct sibling statements establish execution order for a guaranteed replacement.
function isEarlierStatement(before: Node, after: Node): boolean {
  const first = ts.findAncestor(before, ts.isStatement);
  const second = ts.findAncestor(after, ts.isStatement);
  return !!first && !!second && first.parent === second.parent && first.end <= second.getStart();
}

function replacementPrecedesUse(replacement: Node, use: Node): boolean {
  const first = ts.findAncestor(replacement, ts.isStatement);
  let capture = ts.findAncestor(use, ts.isStatement);
  while (first && capture) {
    if (first.parent === capture.parent && !ts.isIfStatement(capture.parent)) return first.end <= capture.getStart();
    capture = enclosingCaptureStatement(capture);
  }
  return false;
}

function enclosingCaptureStatement(capture: Statement): Statement | undefined {
  const parent = capture.parent;
  // An earlier sibling of an if runs before either branch. Keep the replacement in its own scope.
  if (ts.isIfStatement(parent)) return parent;
  if (!ts.isBlock(parent)) return;
  const container = parent.parent;
  if (ts.isIfStatement(container)) return container;
  if (ts.isTryStatement(container)) return container;
  if (ts.isCatchClause(container) && ts.isTryStatement(container.parent)) return container.parent;
  if (ts.isBlock(container) || ts.isSourceFile(container)) return parent;
}

interface LineSources {
  eachLine: { line: Identifier; use: Node }[];
  indexed: { line: Expression; index: string | undefined; use: Node }[];
  searches: CallExpression[];
  derived: CallExpression[];
  writtenIndexes: Map<string | undefined, ElementAccessExpression[]>;
  fills: CallExpression[];
  limit?: number;
}

function collectDestructuredLines(declaration: VariableDeclaration, scan: Scan, sources: LineSources): void {
  if (!ts.isArrayBindingPattern(declaration.name) || !isConstDeclaration(declaration)) return;
  for (const [index, element] of declaration.name.elements.entries()) {
    if (sources.limit !== undefined && index >= sources.limit) break;
    if (
      !ts.isBindingElement(element) ||
      !ts.isIdentifier(element.name) ||
      element.dotDotDotToken ||
      element.initializer
    )
      continue;
    for (const line of references(element.name, element, scan.sourceFile, scan)) {
      sources.indexed.push({ line, index: String(index), use: declaration });
    }
  }
}

// How one occurrence of the lines array hands out its lines.
function collectLines(array: Expression, scan: Scan, sources: LineSources): void {
  const outer = outermost(array);
  const parent = outer.parent;
  sources.eachLine.push(...forOfLineReferences(outer, scan).map((line) => ({ line, use: parent })));
  if (ts.isVariableDeclaration(parent) && parent.initializer === outer) collectDestructuredLines(parent, scan, sources);
  if (ts.isElementAccessExpression(parent) && parent.expression === outer) {
    const key = parent.argumentExpression;
    const index = fixedIndex(key, scan);
    if (isWritten(parent)) {
      const writes = sources.writtenIndexes.get(index) ?? [];
      writes.push(parent);
      sources.writtenIndexes.set(index, writes);
    } else if (index !== undefined || (scan.checker.getTypeAtLocation(key).flags & ts.TypeFlags.NumberLike) !== 0) {
      sources.indexed.push({ line: parent, index, use: parent });
    }
  }
  const call = methodCall(outer);
  const name = call && methodName(call);
  if (!call || name === undefined) return;
  if (name === 'at') {
    sources.indexed.push({ line: call, index: fixedIndex(call.arguments[0], scan), use: call });
  } else if (
    name === 'fill' &&
    call.arguments.length <= 1 &&
    !call.arguments.some(ts.isSpreadElement) &&
    ts.isExpressionStatement(call.parent)
  ) {
    sources.fills.push(call);
  } else if (lineSearchMethods.has(name)) sources.searches.push(call);
  else if (lineCallbacks.has(name)) {
    const fn = localFunction(call.arguments.at(0), scan);
    if (fn) sources.eachLine.push(...parameterReferences(fn, 0, scan).map((line) => ({ line, use: call })));
  }
  if (elementPreservingMethods.has(name)) sources.derived.push(call);
}

function directLineAssignment(write: ElementAccessExpression) {
  const assignment = outermost(write).parent;
  if (
    ts.isBinaryExpression(assignment) &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isExpressionStatement(assignment.parent)
  )
    return assignment;
}

function isDirectConstAlias(alias: Node, binding: Node, scope: Node, checker: CheckerAdapter): boolean {
  if (!ts.isVariableDeclaration(alias) || !isConstDeclaration(alias)) return false;
  if (!ts.isVariableDeclaration(binding) || !isConstDeclaration(binding)) return false;
  if (alias.parent.parent.parent !== scope || binding.parent.parent.parent !== scope) return false;
  const initializer = unwrapExpression(alias.initializer);
  return (
    !!initializer &&
    ts.isIdentifier(initializer) &&
    identifierBinding(initializer, checker)?.declarations?.includes(binding) === true
  );
}

function includesGuaranteedMatch(call: CallExpression, needle: string, sources: LineSources, scan: Scan): boolean {
  if (methodName(call) !== 'includes' || call.arguments.length !== 1 || !isAccess(call.expression)) return false;
  const receiver = unwrapExpression(call.expression.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const binding = identifierBinding(receiver, scan.checker)?.declarations?.[0];
  if (!binding) return false;
  const outer = outermost(call);
  const declaration = outer.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== outer) return false;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || list.declarations.length !== 1 || !ts.isVariableStatement(list.parent))
    return false;
  const statement = list.parent;
  const scope = statement.parent;
  if (!ts.isSourceFile(scope) && !ts.isBlock(scope)) return false;
  const previous = scope.statements[scope.statements.indexOf(statement) - 1];
  if (!previous) return false;
  return (
    sources.writtenIndexes.get('0')?.some((write) => {
      const target = unwrapExpression(write.expression);
      if (!ts.isIdentifier(target)) return false;
      const targetBinding = identifierBinding(target, scan.checker)?.declarations?.[0];
      if (
        !targetBinding ||
        (targetBinding !== binding && !isDirectConstAlias(targetBinding, binding, scope, scan.checker))
      )
        return false;
      const assignment = directLineAssignment(write);
      return assignment?.parent === previous && staticString(assignment.right, scan.checker) === needle;
    }) ?? false
  );
}

function allLinesOverwritten(use: Node, sources: LineSources): boolean {
  if (sources.fills.some((fill) => replacementPrecedesUse(fill, use))) return true;
  const { limit, writtenIndexes } = sources;
  if (limit === undefined || writtenIndexes.size < limit) return false;
  let covered = 0;
  for (const [index, writes] of writtenIndexes) {
    if (index === undefined || Number(index) >= limit) continue;
    if (writes.some((write) => directLineAssignment(write) && replacementPrecedesUse(write, use))) covered++;
  }
  return covered === limit;
}

function compareArrayLines(sources: LineSources, scan: Scan): Node | undefined {
  const search = sources.searches.find((call) => {
    const needle = lineLiteral(call.arguments.at(0), scan);
    return (
      needle !== undefined &&
      !allLinesOverwritten(call, sources) &&
      !includesGuaranteedMatch(call, needle, sources, scan)
    );
  });
  if (search) return search;
  for (const { line, index, use } of sources.indexed) {
    if (allLinesOverwritten(use, sources)) continue;
    const writes =
      index === undefined ? [...sources.writtenIndexes.values()].flat() : sources.writtenIndexes.get(index);
    if (writes?.some((write) => !isEarlierStatement(use, write))) continue;
    for (const value of sameValues(line, scan)) {
      const comparison = exactComparison(value, scan, false);
      if (comparison) return comparison;
    }
  }
  for (const { line: root, use } of sources.eachLine) {
    if (allLinesOverwritten(use, sources)) continue;
    for (const line of sameValues(root, scan)) {
      const comparison = exactComparison(line, scan, true);
      if (comparison) return comparison;
    }
  }
}

// A helper can receive both file text and an object with its own string-only split method.
// An unresolved Node import is often typed as any, but the file read still proves that source.
function supportsRegexDelimiter(split: CallExpression, checker: CheckerAdapter): boolean {
  if (!isAccess(split.expression)) return false;
  const receiver = unwrapExpression(split.expression.expression);
  const type = checker.getTypeAtLocation(receiver);
  if (type.flags & ts.TypeFlags.Any) {
    let value = receiver;
    for (let depth = 0; depth <= maxFollowDepth && ts.isIdentifier(value); depth++) {
      const initializer = constInitializer(value, checker);
      if (!initializer) return false;
      value = unwrapExpression(initializer);
    }
    return ts.isCallExpression(value) || ts.isAwaitExpression(value);
  }
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.every((member) => Boolean(member.flags & ts.TypeFlags.StringLike));
}

function firstExactMatch(split: CallExpression, scan: Scan): Node | undefined {
  const arrays = [split];
  for (let index = 0; index < arrays.length && index < maxDerivedArrays; index++) {
    const count = index === 0 ? unwrapExpression(split.arguments[1]) : undefined;
    const sources: LineSources = {
      eachLine: [],
      indexed: [],
      searches: [],
      derived: [],
      writtenIndexes: new Map(),
      fills: [],
      limit: count && ts.isNumericLiteral(count) ? Number(count.text) >>> 0 : undefined,
    };
    for (const value of sameValues(arrays[index], scan)) collectLines(value, scan, sources);
    // A computed write may normalize the entire array.
    if (sources.writtenIndexes.has(undefined)) continue;
    const comparison = compareArrayLines(sources, scan);
    if (comparison) return comparison;
    arrays.push(...sources.derived.filter((derived) => !allLinesOverwritten(derived, sources)));
  }
}

function checkCrlfLineSplit(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  const text = sourceFile.text;
  if (!text.includes('readFile') || !text.includes('split') || isIgnoredSource(sourceFile, file)) return [];
  const scan: Scan = { sourceFile, checker, referencesByName: new Map() };
  const splits = new Set<CallExpression>();
  walkNodes(sourceFile, (node) => {
    if (!ts.isCallExpression(node)) return;
    for (const read of readText(node, scan)) {
      for (const value of sameValues(read, scan)) {
        const split = newlineSplit(value, scan);
        if (split) splits.add(split);
      }
    }
  });
  const findings: Finding[] = [];
  for (const split of splits) {
    const comparison = firstExactMatch(split, scan);
    if (!comparison) continue;
    const position = sourceFile.getLineAndCharacterOfPosition(split.getStart(sourceFile));
    const comparedLine = sourceFile.getLineAndCharacterOfPosition(comparison.getStart(sourceFile)).line + 1;
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId: 'crlf-unsafe-line-split',
      ...(!supportsRegexDelimiter(split, checker) && { fixable: false }),
      message: `This file text is split on '\\n' alone, so in a file with CRLF line endings terminated lines keep a trailing '\\r' which can change the result of the exact comparison on line ${comparedLine} in this file. Split on /\\r?\\n/ or normalize the line endings first.`,
      contextualReason:
        'Only files with CRLF line endings are affected, such as a Windows checkout with Git core.autocrlf; LF-only files compare as intended.',
    });
  }
  return findings.sort(
    (left, right) => (left.line ?? 0) - (right.line ?? 0) || (left.column ?? 0) - (right.column ?? 0),
  );
}

export { checkCrlfLineSplit };
