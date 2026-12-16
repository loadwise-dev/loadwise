import { posix, win32 } from 'node:path';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { sourceRelativePath } from './manifest-boundary.js';
import { constInitializer, isAccess, isIgnoredSource } from './source-helpers.js';
import {
  forEachExecutedNode,
  isUnshadowedGlobal,
  staticFalsy,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import type {
  BindingName,
  CallExpression,
  ConciseBody,
  Expression,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  SourceFile,
  TryStatement,
} from 'typescript';
import {
  collectWrites,
  executedOwner,
  isConstDeclaration,
  isCopy,
  isParser,
  isProcessExit,
  memberOf,
  namedFunction,
  outermost,
  parsedReadPath,
  pathKeys,
  readKind,
  referencesOf,
  within,
} from './parse-failure-files.js';
import { followsFailure } from './parse-failure-flow.js';
import { directoryChangeSites, stableDirectoryBetween } from './working-directory.js';
import type { Scan, Site } from './types/parse-failure.js';

// What a `catch` block or a `.catch()` handler does with the failure.
interface Fallback {
  readonly returns: boolean;
  readonly assigned: readonly Expression[];
  // Targets set to a falsy value that later code can distinguish from data.
  readonly cleared: readonly Expression[];
}

const transientWords = new Set(['cache', 'cached', 'caches', 'temp', 'temporary', 'tmp', 'tmpdir']);

function unwrapAwait(expression: Expression): Expression {
  const value = unwrapExpression(expression);
  return ts.isAwaitExpression(value) ? unwrapExpression(value.expression) : value;
}

function isPromiseRejection(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapAwait(expression);
  if (!ts.isCallExpression(value)) return false;
  const callee = unwrapExpression(value.expression);
  return (
    isAccess(callee) &&
    staticMemberName(callee) === 'reject' &&
    isUnshadowedGlobal(unwrapExpression(callee.expression), 'Promise', checker)
  );
}

function preservesInput(call: CallExpression, path: Expression, scan: Scan): boolean {
  if (!isCopy(call, scan.checker)) return false;
  const [source, destination] = call.arguments;
  if (!source || !destination) return false;
  const keys = pathKeys(path, scan, false);
  const isInput = (value: Expression) => pathKeys(value, scan, false).some((key) => keys.includes(key));
  if (!isInput(source)) return false;
  const target = unwrapExpression(destination);
  if (ts.isStringLiteralLike(target)) return keys.some((key) => key.startsWith('s:') && key !== 's:' + target.text);
  return (
    ts.isBinaryExpression(target) &&
    target.operatorToken.kind === ts.SyntaxKind.PlusToken &&
    isInput(target.left) &&
    ts.isStringLiteralLike(target.right) &&
    target.right.text.length > 0
  );
}

// The error only reaches a statement-level call such as `console.warn(error)` or `logger.error({ err: error }, ...)`:
// it is reported, not inspected.
function isReportOnly(reference: Identifier, checker: CheckerAdapter): boolean {
  let node: Node = reference;
  for (;;) {
    const parent = node.parent;
    if (
      (isAccess(parent) && parent.expression === node) ||
      ts.isTemplateSpan(parent) ||
      ts.isTemplateExpression(parent) ||
      ts.isArrayLiteralExpression(parent) ||
      ts.isObjectLiteralExpression(parent) ||
      ts.isShorthandPropertyAssignment(parent) ||
      (ts.isPropertyAssignment(parent) && parent.initializer === node) ||
      (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.PlusToken) ||
      unwrapExpression(parent) !== parent ||
      ts.isParenthesizedExpression(parent)
    ) {
      node = parent;
      continue;
    }
    if (!ts.isCallExpression(parent) || parent.expression === node) return false;
    if (isUnshadowedGlobal(unwrapExpression(parent.expression), 'String', checker)) {
      node = parent;
      continue;
    }
    const statement = ts.isAwaitExpression(parent.parent) ? parent.parent.parent : parent.parent;
    return ts.isExpressionStatement(statement);
  }
}

// What the handler does when every error lands in it, or undefined when it rethrows, inspects the error (an ENOENT or
// SyntaxError check), exits, leaves the loop, keeps a copy of the file or gives back no default.
function fallbackOf(
  body: ConciseBody,
  variable: BindingName | undefined,
  path: Expression,
  scan: Scan,
): Fallback | undefined {
  if (variable && !ts.isIdentifier(variable)) return;
  if (variable) {
    const declaration = scan.checker.getSymbolAtLocation(variable)?.declarations?.[0];
    const used = declaration ? referencesOf(declaration, variable, scan, body) : [];
    if (!used.every((reference) => isReportOnly(reference, scan.checker))) return;
  }
  if (!ts.isBlock(body)) {
    const value = unwrapExpression(body);
    if (staticFalsy(value, scan.checker) || isPromiseRejection(value, scan.checker)) return;
    const call = unwrapAwait(value);
    if (ts.isCallExpression(call) && (isProcessExit(call, scan.checker) || preservesInput(call, path, scan))) return;
    return { returns: true, assigned: [], cleared: [] };
  }
  let swallows = true;
  let returns = false;
  let defaulted = false;
  const cleared: Expression[] = [];
  const assigned: Expression[] = [];
  const first = body.statements.at(0);
  forEachExecutedNode(body, (node) => {
    if (ts.isThrowStatement(node) || ts.isBreakStatement(node) || ts.isContinueStatement(node)) swallows = false;
    else if (
      ts.isCallExpression(node) &&
      (isProcessExit(node, scan.checker) ||
        (first &&
          ts.isExpressionStatement(first) &&
          unwrapAwait(first.expression) === node &&
          preservesInput(node, path, scan)))
    )
      swallows = false;
    else if (ts.isReturnStatement(node)) {
      returns = true;
      if (
        node.expression &&
        !staticFalsy(node.expression, scan.checker) &&
        !isPromiseRejection(node.expression, scan.checker)
      )
        defaulted = true;
    } else if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const value = unwrapExpression(node.right);
      const target = unwrapExpression(node.left);
      if (value.kind === ts.SyntaxKind.TrueKeyword) return;
      if (staticFalsy(value, scan.checker)) cleared.push(target);
      else assigned.push(target);
    }
  });
  if (!swallows || (returns && !defaulted)) return;
  return { returns, assigned, cleared };
}

function booleanValue(value: Expression): boolean | undefined {
  const { kind } = unwrapExpression(value);
  if (kind === ts.SyntaxKind.TrueKeyword) return true;
  if (kind === ts.SyntaxKind.FalseKeyword) return false;
}

function failureGuards(
  site: Node,
  failure: Node,
  scan: Scan,
  success?: { statement: TryStatement; parse: CallExpression },
): ReadonlyMap<Node, boolean> {
  const values = new Map<Node, boolean>();
  if (!ts.isBlock(failure)) return values;
  const firstControlStatement = failure.statements.findIndex(
    (action) => !ts.isExpressionStatement(action) && !ts.isVariableStatement(action),
  );
  const actions = success
    ? [...success.statement.tryBlock.statements, ...failure.statements]
    : failure.statements.slice(0, firstControlStatement < 0 ? undefined : firstControlStatement);
  for (const action of actions) {
    if (!ts.isExpressionStatement(action)) continue;
    const assignment = unwrapExpression(action.expression);
    if (
      !ts.isBinaryExpression(assignment) ||
      assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
      !ts.isIdentifier(assignment.left)
    )
      continue;
    const flag = scan.checker.getSymbolAtLocation(assignment.left)?.declarations?.[0];
    const value = booleanValue(assignment.right);
    if (
      value === undefined ||
      !flag ||
      !ts.isVariableDeclaration(flag) ||
      !ts.isIdentifier(flag.name) ||
      flag.end > site.getStart() ||
      executedOwner(flag) !== executedOwner(site) ||
      referencesOf(flag, flag.name, scan).some((use) => use !== assignment.left && ts.isAssignmentTarget(use))
    )
      continue;
    if (action.parent === failure) values.set(flag, value);
    else if (
      success &&
      action.getStart() > success.parse.end &&
      flag.initializer &&
      ts.findAncestor(flag, ts.isVariableStatement)?.parent === success.statement.parent &&
      ts.findAncestor(success.parse, (node) => ts.isStatement(node))?.parent === success.statement.tryBlock
    ) {
      const initial = booleanValue(flag.initializer);
      if (initial !== undefined) values.set(flag, initial);
    }
  }
  return values;
}

function rootDeclaration(target: Expression, checker: CheckerAdapter): Node | 'this' | undefined {
  let value = unwrapExpression(target);
  while (isAccess(value)) value = unwrapExpression(value.expression);
  if (value.kind === ts.SyntaxKind.ThisKeyword) return 'this';
  return ts.isIdentifier(value) ? checker.getSymbolAtLocation(value)?.declarations?.[0] : undefined;
}

function hasDefaultInitializer(target: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(target);
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.declarations?.[0];
  return (
    declaration !== undefined &&
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer !== undefined &&
    !staticFalsy(declaration.initializer, checker)
  );
}

function sameAssignmentTarget(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  const first = unwrapExpression(left);
  const second = unwrapExpression(right);
  if (first.kind === ts.SyntaxKind.ThisKeyword) return second.kind === first.kind;
  if (ts.isIdentifier(first) && ts.isIdentifier(second)) {
    const binding = checker.getSymbolAtLocation(first)?.declarations?.[0];
    return binding !== undefined && checker.getSymbolAtLocation(second)?.declarations?.[0] === binding;
  }
  if (!isAccess(first) || !isAccess(second)) return false;
  const member = staticMemberName(first);
  return (
    member !== undefined &&
    member === staticMemberName(second) &&
    sameAssignmentTarget(first.expression, second.expression, checker)
  );
}

function returnsAfter(
  owner: FunctionLikeDeclaration | undefined,
  position: number,
  matches: (value: Expression) => boolean,
): boolean {
  if (!owner?.body) return false;
  let found = false;
  forEachExecutedNode(owner.body, (node) => {
    if (!found && ts.isReturnStatement(node) && node.pos >= position && node.expression && matches(node.expression))
      found = true;
  });
  return found;
}

function functionName(fn: FunctionLikeDeclaration | undefined): string {
  if (!fn) return '';
  const named = namedFunction(fn);
  if (named) return named.name.text;
  return memberOf(fn)?.name ?? '';
}

// Where a default that stays in `owner` goes after `position`: kept in a variable (or property) the rest of the
// function or module reads, or returned.
function flowSite(
  base: Pick<Site, 'report' | 'path' | 'owner' | 'region' | 'fallback' | 'guards' | 'asyncFallback'>,
  target: Expression,
  position: number,
  scan: Scan,
): Site {
  const root = rootDeclaration(target, scan.checker);
  const owner = base.owner;
  const moduleState = root === 'this' || owner === undefined || (root !== undefined && !within(root, owner));
  const returnsDefault =
    root !== undefined &&
    root !== 'this' &&
    returnsAfter(owner, position, (value) => {
      const returned = unwrapExpression(value);
      return ts.isIdentifier(returned) && scan.checker.getSymbolAtLocation(returned)?.declarations?.[0] === root;
    });
  return {
    ...base,
    continues: true,
    returnsDefault,
    moduleState,
    names: [...pathTexts(base.path, scan), target.getText(scan.sourceFile), functionName(owner)],
  };
}

function assignedTarget(tryBlock: Node, parse: Node): Expression | undefined {
  let target: Expression | undefined;
  forEachExecutedNode(tryBlock, (node) => {
    if (
      target === undefined &&
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      within(parse, node.right)
    )
      target = node.left;
  });
  return target;
}

function trySite(statement: TryStatement, scan: Scan): Site | undefined {
  const clause = statement.catchClause;
  if (!clause) return;
  let parse: CallExpression | undefined;
  let path: Expression | undefined;
  forEachExecutedNode(statement.tryBlock, (node) => {
    if (path !== undefined || !ts.isCallExpression(node)) return;
    path = parsedReadPath(node, scan.checker);
    if (path) parse = node;
  });
  if (!parse || !path) return;
  const fallback = fallbackOf(clause.block, clause.variableDeclaration?.name, path, scan);
  if (!fallback) return;
  const owner = executedOwner(statement);
  const base = {
    report: parse,
    path,
    owner,
    region: statement.tryBlock,
    fallback: clause.block,
    guards: failureGuards(statement, clause.block, scan, { statement, parse }),
    asyncFallback:
      owner !== undefined &&
      ts.getModifiers(owner)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) === true,
  };
  const names = [...pathTexts(path, scan), functionName(owner)];
  const catchReplacement = clause.block.statements.some((action) => {
    if (!ts.isExpressionStatement(action)) return false;
    const candidate = unwrapAwait(action.expression);
    if (!ts.isCallExpression(candidate) || !isCopy(candidate, scan.checker)) return false;
    const keys = pathKeys(path, scan, false);
    return pathKeys(candidate.arguments.at(1), scan, false).some((key) => keys.includes(key));
  });
  const catchOnly = catchReplacement
    ? { ...base, continues: false, returnsDefault: false, moduleState: false, names }
    : undefined;
  if (fallback.returns) return { ...base, continues: false, returnsDefault: true, moduleState: false, names };
  if (
    ts.findAncestor(parse, (node) => node === statement.tryBlock || ts.isReturnStatement(node)) !== statement.tryBlock
  ) {
    const defaultReturned = returnsAfter(owner, statement.end, (value) => !staticFalsy(value, scan.checker));
    return defaultReturned ? { ...base, continues: false, returnsDefault: true, moduleState: false, names } : catchOnly;
  }
  const target = assignedTarget(statement.tryBlock, parse);
  if (!target) return catchOnly;
  const writesTarget = (assignment: Expression) => sameAssignmentTarget(assignment, target, scan.checker);
  if (
    !fallback.assigned.some(writesTarget) &&
    (fallback.cleared.some(writesTarget) || !hasDefaultInitializer(target, scan.checker))
  )
    return catchOnly;
  return flowSite(base, target, statement.end, scan);
}

// `readFile(path, 'utf8').then(JSON.parse).catch(() => ({}))`.
function parsesPromiseValue(handler: Expression | undefined, checker: CheckerAdapter): boolean {
  const parser = unwrapExpression(handler);
  if (!parser) return false;
  if (isParser(parser, checker)) return true;
  if (!ts.isArrowFunction(parser) && !ts.isFunctionExpression(parser)) return false;
  const parameter = parser.parameters.at(0);
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return false;
  const body = parser.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const result = unwrapExpression(
    ts.isBlock(body) ? (statement && ts.isReturnStatement(statement) ? statement.expression : undefined) : body,
  );
  if (!result || !ts.isCallExpression(result) || !isParser(result.expression, checker)) return false;
  const text = unwrapExpression(result.arguments.at(0));
  return (
    text !== undefined &&
    ts.isIdentifier(text) &&
    checker.getSymbolAtLocation(text)?.declarations?.includes(parameter) === true
  );
}

function promiseReadPath(chain: Expression, checker: CheckerAdapter): Expression | undefined {
  const parsed = unwrapExpression(chain);
  if (!ts.isCallExpression(parsed)) return;
  if (readKind(parsed, checker) === 'json') return parsed.arguments.at(0);
  const then = unwrapExpression(parsed.expression);
  if (!isAccess(then) || staticMemberName(then) !== 'then' || !parsesPromiseValue(parsed.arguments.at(0), checker))
    return;
  const read = unwrapExpression(then.expression);
  if (ts.isCallExpression(read) && readKind(read, checker) === 'text') return read.arguments.at(0);
}

function chainSite(call: CallExpression, scan: Scan): Site | undefined {
  const callee = unwrapExpression(call.expression);
  if (!isAccess(callee) || staticMemberName(callee) !== 'catch') return;
  const handler = unwrapExpression(call.arguments.at(0));
  if (!handler || (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler))) return;
  const chain = callee.expression;
  const path = promiseReadPath(chain, scan.checker);
  if (!path) return;
  const fallback = fallbackOf(handler.body, handler.parameters.at(0)?.name, path, scan);
  if (!fallback?.returns) return;
  const owner = executedOwner(call);
  const base = {
    report: call,
    path,
    owner,
    region: chain,
    fallback: handler,
    guards: failureGuards(call, handler.body, scan),
    asyncFallback: true,
  };
  let outer = outermost(call);
  const awaited = ts.isAwaitExpression(outer.parent);
  if (awaited) outer = outermost(outer.parent);
  const user = outer.parent;
  if (ts.isReturnStatement(user) || (ts.isArrowFunction(user) && user.body === outer))
    return {
      ...base,
      continues: false,
      returnsDefault: true,
      moduleState: false,
      names: [...pathTexts(path, scan), functionName(owner)],
    };
  if (!awaited) return;
  let target: Expression | undefined;
  if (ts.isVariableDeclaration(user) && user.initializer === outer && ts.isIdentifier(user.name)) target = user.name;
  else if (ts.isBinaryExpression(user) && user.right === outer && user.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    target = user.left;
  return target ? flowSite(base, target, call.end, scan) : undefined;
}

// The path as written, and what a `const` it names was set to.
function pathTexts(path: Expression, scan: Scan): string[] {
  const texts = [path.getText(scan.sourceFile)];
  const value = unwrapExpression(path);
  const declaration = ts.isIdentifier(value) ? scan.checker.getSymbolAtLocation(value)?.declarations?.[0] : undefined;
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    isConstDeclaration(declaration) &&
    declaration.initializer
  )
    texts.push(declaration.initializer.getText(declaration.getSourceFile()));
  return texts;
}

function hasTransientName(texts: readonly string[]): boolean {
  return texts.some((text) =>
    (text.match(/[A-Z]?[a-z]+|[A-Z]+(?![a-z])/g) ?? []).some((word) => transientWords.has(word.toLowerCase())),
  );
}

// A named settings path plus a loader returning defaults signals persistent
// preferences, unlike a generic read/write helper for rebuildable state.
function resetsPreferences(site: Site, checker: CheckerAdapter): boolean {
  const path = unwrapExpression(site.path);
  if (!site.returnsDefault || !ts.isIdentifier(path)) return false;
  const kind = /^(?:load|read)(config|settings|preferences)$/i.exec(functionName(site.owner))?.[1];
  const name = /^(config|settings|preferences)(?:path|file)$/i.exec(path.text.replaceAll('_', ''))?.[1];
  if (!kind || kind.toLowerCase() !== name?.toLowerCase()) return false;
  const initial = unwrapExpression(constInitializer(path, checker));
  if (!initial) return false;
  return ts.isStringLiteralLike(initial) ? initial.text.length > 0 : sourceRelativePath(initial, checker) !== undefined;
}

function absolutePathKey(key: string): boolean {
  if (!key.startsWith('s:')) return false;
  const path = key.slice(2);
  return posix.isAbsolute(path) || (win32.isAbsolute(path) && win32.parse(path).root.length > 1);
}

function checkParseFailureReset(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  const text = sourceFile.text;
  if (!text.includes('catch') || !/read(?:FileSync|File|Json|JSON)/.test(text) || isIgnoredSource(sourceFile, file))
    return [];
  const scan: Scan = {
    sourceFile,
    checker,
    ids: new Map(),
    references: new Map(),
    callSites: new Map(),
    wrappers: new Map(),
  };
  const sites: Site[] = [];
  walkNodes(sourceFile, (node) => {
    const site = ts.isTryStatement(node)
      ? trySite(node, scan)
      : ts.isCallExpression(node)
        ? chainSite(node, scan)
        : undefined;
    if (site && !hasTransientName(site.names)) sites.push(site);
  });
  if (sites.length === 0) return [];
  const directoryChanges = directoryChangeSites(scan);
  const writes = collectWrites(scan).filter((write) => !hasTransientName(pathTexts(write.path, scan)));
  const findings: Finding[] = [];
  for (const site of sites) {
    const readKeys = new Set(pathKeys(site.path, scan, true));
    const write = writes.find((candidate) => {
      const matchingKeys = [...candidate.keys].filter((key) => readKeys.has(key));
      if (matchingKeys.length === 0) return false;
      if (directoryChanges.length === 0 || matchingKeys.some(absolutePathKey))
        return followsFailure(site, candidate, scan);
      const stableTo = (call: CallExpression, readCall?: CallExpression) =>
        stableDirectoryBetween(site.path, call, directoryChanges, readCall);
      return followsFailure(site, candidate, scan, stableTo);
    });
    if (!write) continue;
    const position = sourceFile.getLineAndCharacterOfPosition(site.report.getStart(sourceFile));
    const writeLine = sourceFile.getLineAndCharacterOfPosition(write.call.getStart(sourceFile)).line + 1;
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId: 'parse-failure-resets-file',
      message: `After a read or parse failure, line ${writeLine} can write to the same path and replace unreadable contents. Fall back only when the error code is ENOENT, or skip the write when parsing failed.`,
      contextualReason: resetsPreferences(site, scan.checker)
        ? undefined
        : 'Resetting is harmless when the file only holds state the program can rebuild; it loses data when the file holds user edits or records that cannot be recreated.',
    });
  }
  return findings.sort(
    (left, right) => (left.line ?? 0) - (right.line ?? 0) || (left.column ?? 0) - (right.column ?? 0),
  );
}

export { checkParseFailureReset };
