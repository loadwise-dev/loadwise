import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal, outermostExpression, referencesOf } from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import { testPathKind, testPathKindInProject } from '../shared/analysis/execution-context.js';
import { generatedSource } from '../maintainability/quality/duplicates.js';
import { vendoredFolder } from './source-helpers.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  CatchClause,
  Expression,
  FunctionExpression,
  Node,
  ParameterDeclaration,
  SignatureDeclaration,
  SourceFile,
  Statement,
  TypeNode,
  TryStatement,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import { enclosingFunction } from '../shared/analysis/ast-helpers.js';

const javaScriptFile = /\.[cm]?jsx?$/i;
const bundleVersion = /^\/\*+!?\s*(?:\*\s*)?(?:@license\s+)?[\w@][\w@./-]*[ \t]+v?\d+\.\d+\.\d+\b/i;
// The whole comment webpack's minifier writes when it extracts licenses; the same words in prose are authored.
const bundleLicenseNotice = /^\/\*! For license information please see \S+\.LICENSE\.txt(?:\?\S*)? \*\/$/;
const loggerNames = new Set(['console', 'logger', 'log']);
const loggingMethods = new Set(['log', 'info', 'warn', 'error', 'debug', 'trace', 'fatal', 'dir', 'table']);
const cleanupMethods = new Set([
  'close',
  'destroy',
  'release',
  'rollback',
  'disconnect',
  'end',
  'unlink',
  'rm',
  'kill',
]);

function callOf(statement: Statement): CallExpression | undefined {
  if (!ts.isExpressionStatement(statement)) return;
  const expression = ts.isAwaitExpression(statement.expression)
    ? statement.expression.expression
    : statement.expression;
  return ts.isCallExpression(expression) ? expression : undefined;
}

// Parentheses, casts and non-null assertions do not change which function is called.
function withoutWrappers(expression: Expression): Expression {
  while (
    ts.isParenthesizedExpression(expression) ||
    ts.isAsExpression(expression) ||
    ts.isNonNullExpression(expression) ||
    ts.isTypeAssertionExpression(expression) ||
    ts.isSatisfiesExpression(expression)
  )
    expression = expression.expression;
  return expression;
}

// Names along a call's receiver chain, base first: `this.logger.warn(...)` gives ['this', 'logger',
// 'warn'].
function calleeNames(call: CallExpression): string[] {
  const names: string[] = [];
  let receiver = withoutWrappers(call.expression);
  while (ts.isPropertyAccessExpression(receiver)) {
    names.unshift(receiver.name.text);
    receiver = withoutWrappers(receiver.expression);
  }
  if (ts.isIdentifier(receiver)) names.unshift(receiver.text);
  else if (receiver.kind === ts.SyntaxKind.ThisKeyword) names.unshift('this');
  return names;
}

function isLoggingCall(statement: Statement | CallExpression) {
  const call = ts.isCallExpression(statement) ? statement : callOf(statement);
  if (!call) return false;
  const names = calleeNames(call);
  const [base, owner] = names;
  const method = names.at(-1) ?? '';
  if (!loggingMethods.has(method)) return false;
  return loggerNames.has(base) || (base === 'this' && /^_?(?:logger|log)$/i.test(owner ?? ''));
}

function isCleanupCall(statement: Statement) {
  const call = callOf(statement);
  return call !== undefined && cleanupMethods.has(calleeNames(call).at(-1) ?? '');
}

// Comments can follow the opening brace or any statement, on the same line or the next.
function hasComment(sourceFile: SourceFile, block: Block): boolean {
  const text = sourceFile.text;
  const positions = [block.getStart(sourceFile) + 1, ...block.statements.map((statement: Statement) => statement.end)];
  return positions.some(
    (position) =>
      ts.getLeadingCommentRanges(text, position)?.length || ts.getTrailingCommentRanges(text, position)?.length,
  );
}

// `try { require('optional-dependency') } catch {}` is how an optional feature is detected.
function probesOptionalModule(tryBlock: Block): boolean {
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const callee = node.expression;
    if (callee.kind === ts.SyntaxKind.ImportKeyword || (ts.isIdentifier(callee) && callee.text === 'require'))
      found = true;
  });
  return found;
}

// A failed cleanup in a finally or catch block must not hide the error that is already propagating.
function insideCleanupPath(node: Node) {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) return false;
    if (ts.isCatchClause(parent) || (ts.isTryStatement(parent) && parent.finallyBlock === child)) return true;
  }
  return false;
}

// A per-item log inside a loop is a common way to keep going, so only a later statement in the same
// block counts.
function continuesAfter(tryStatement: TryStatement): boolean {
  const parent = tryStatement.parent;
  if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) return false;
  return parent.statements.indexOf(tryStatement) < parent.statements.length - 1;
}

function declaresWithDefault(statement: Statement, name: string): boolean {
  return (
    ts.isVariableStatement(statement) &&
    statement.declarationList.declarations.some(
      (declaration) => ts.isIdentifier(declaration.name) && declaration.name.text === name && declaration.initializer,
    )
  );
}

// Statements of a try block, looking through blocks and ifs, when nothing but plain assignments to
// names happen.
function plainAssignments(statements: readonly Statement[]): string[] | undefined {
  const assignments: string[] = [];
  for (const statement of statements) {
    if (ts.isBlock(statement)) {
      const inner = plainAssignments(statement.statements);
      if (!inner) return;
      assignments.push(...inner);
    } else if (ts.isIfStatement(statement) && !statement.elseStatement) {
      const inner = plainAssignments([statement.thenStatement]);
      if (!inner) return;
      assignments.push(...inner);
    } else if (
      ts.isExpressionStatement(statement) &&
      ts.isBinaryExpression(statement.expression) &&
      statement.expression.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(statement.expression.left)
    )
      assignments.push(statement.expression.left.text);
    else return;
  }
  return assignments;
}

// `let font = fallback; try { font = load(); } catch {}`: the failure leaves the declared fallback
// in place.
function assignsOverDefault(tryStatement: TryStatement): boolean {
  const targets = plainAssignments(tryStatement.tryBlock.statements);
  if (!targets?.length || !ts.isBlock(tryStatement.parent)) return false;
  const earlier = tryStatement.parent.statements.slice(0, tryStatement.parent.statements.indexOf(tryStatement));
  return targets.every((target) => earlier.some((statement: Statement) => declaresWithDefault(statement, target)));
}

function nextStatement(statement: Statement): Statement | undefined {
  const parent = statement.parent;
  if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) return;
  return parent.statements[parent.statements.indexOf(statement) + 1];
}

// `try { ... } catch {} return null;`: the caller receives a typed fallback result.
function returnsEmptyAfter(tryStatement: TryStatement): boolean {
  const next = nextStatement(tryStatement);
  if (!next || !ts.isReturnStatement(next)) return false;
  const value = next.expression && withoutWrappers(next.expression);
  return (
    !value ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    (ts.isNumericLiteral(value) && value.text === '0') ||
    (ts.isStringLiteralLike(value) && value.text === '') ||
    (ts.isArrayLiteralExpression(value) && value.elements.length === 0) ||
    (ts.isObjectLiteralExpression(value) && value.properties.length === 0) ||
    (ts.isIdentifier(value) && (value.text === 'undefined' || /(?:fallback|default)/i.test(value.text)))
  );
}

function returnsOnSuccess(tryBlock: Block): boolean {
  const owner = enclosingFunction(tryBlock);
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isReturnStatement(node) && enclosingFunction(node) === owner) found = true;
  });
  return found;
}

function allowsUndefinedFallback(owner: SignatureDeclaration): boolean {
  let returnType = owner.type;
  if (
    returnType &&
    ts.isTypeReferenceNode(returnType) &&
    ts.isIdentifier(returnType.typeName) &&
    returnType.typeName.text === 'Promise' &&
    ts.canHaveModifiers(owner) &&
    ts.getModifiers(owner)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  ) {
    returnType = returnType.typeArguments?.[0];
  }
  return Boolean(
    returnType &&
    ts.isUnionTypeNode(returnType) &&
    returnType.types.some((member) => member.kind === ts.SyntaxKind.UndefinedKeyword),
  );
}

// The declared return type allows the empty catch to fall through to undefined.
function hasDeclaredFallback(tryStatement: TryStatement): boolean {
  const { parent, tryBlock, finallyBlock } = tryStatement;
  if (finallyBlock || !ts.isBlock(parent) || continuesAfter(tryStatement)) return false;
  const owner = parent.parent;
  if (!ts.isFunctionLike(owner) || !allowsUndefinedFallback(owner)) return false;
  const last = tryBlock.statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression) return false;
  const value = withoutWrappers(last.expression);
  return !ts.isVoidExpression(value) && !(ts.isIdentifier(value) && value.text === 'undefined');
}

// `try { return parse(); } catch {} throw new Error()`, or a loop that tries each server and throws
// once all have
// failed: the failure still reaches the caller.
function throwsAfter(tryStatement: TryStatement): boolean {
  const body = tryStatement.parent;
  const loop =
    ts.isBlock(body) && ts.isIterationStatement(body.parent, false) && returnsOnSuccess(tryStatement.tryBlock)
      ? body.parent
      : undefined;
  return [tryStatement, loop].some((statement) => {
    const next = statement && nextStatement(statement);
    return next !== undefined && ts.isThrowStatement(next);
  });
}

// `while (true)` / `for (;;)`: the loop can only be left by returning, so no failure falls through
// to later code.
function isEndlessLoop(loop: Node): boolean {
  if (ts.isForStatement(loop)) return !loop.condition;
  return ts.isWhileStatement(loop) && loop.expression.kind === ts.SyntaxKind.TrueKeyword;
}

// A polling loop that returns from the try retries after a failure, so the log is the per-attempt
// record.
function retriesInLoop(tryStatement: TryStatement): boolean {
  const body = tryStatement.parent;
  return ts.isBlock(body) && isEndlessLoop(body.parent) && returnsOnSuccess(tryStatement.tryBlock);
}

// `(req, res, next) => { try { prepare(); } catch { log } next(); }`: middleware that cannot
// prepare its extra work still passes the request on.
function passesToNext(tryStatement: TryStatement): boolean {
  const next = nextStatement(tryStatement);
  const call = next && callOf(next);
  if (!call || !ts.isIdentifier(call.expression) || call.expression.text !== 'next') return false;
  const owner = enclosingFunction(tryStatement);
  return Boolean(owner?.parameters.some((parameter: ParameterDeclaration) => parameter.name.getText() === 'next'));
}

// A cache read or write that fails falls back to the source of truth, so only cache calls may be
// awaited.
function onlyAwaitsCache(tryBlock: Block, checker?: CheckerAdapter): boolean {
  const awaited: Expression[] = [];
  let otherCall = false;
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isCallExpression(node) && !calleeNames(node).some((name) => /cache/i.test(name))) {
      // Cache entries often carry an expiration timestamp.
      const callee = node.expression;
      if (
        !checker ||
        !ts.isPropertyAccessExpression(callee) ||
        callee.name.text !== 'now' ||
        !isUnshadowedGlobal(callee.expression, 'Date', checker)
      )
        otherCall = true;
    }
    if (ts.isAwaitExpression(node)) awaited.push(withoutWrappers(node.expression));
  });
  return (
    !otherCall &&
    awaited.length > 0 &&
    awaited.every(
      (expression) => ts.isCallExpression(expression) && calleeNames(expression).some((name) => /cache/i.test(name)),
    )
  );
}

const fallbackWording =
  /\b(?:continu|without\b|will recover|fall(?:ing|s)? ?back|skipp|best[- ]effort|ignor|non[- ]blocking|will retry|waiting for|deferred\b[^.\n]*\bto (?:the )?\w+ job\b)/i;

function messageText(call: CallExpression): string {
  const parts: string[] = [];
  walkNodes(call, (node: Node) => {
    if (ts.isStringLiteralLike(node) || ts.isTemplateLiteralToken(node)) parts.push(node.text);
  });
  return parts.join(' ');
}

// `logger.warn('refresh failed, the existing token will continue to work')` explains the fallback
// like a comment.
function logExplainsFallback(statements: readonly Statement[]): boolean {
  return statements.some((statement: Statement) => {
    const call = callOf(statement);
    return call !== undefined && fallbackWording.test(messageText(call));
  });
}

function onlySerializesTelemetry(tryBlock: Block): boolean {
  if (!tryBlock.statements.length) return false;
  let hasStringify = false;
  let hasOtherCall = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const names = calleeNames(node);
    if (names.join('.') === 'JSON.stringify') hasStringify = true;
    else if (!loggerNames.has(names[0]) && !(names[0] === 'this' && /^_?(?:logger|log)$/i.test(names[1] ?? '')))
      hasOtherCall = true;
  });
  return hasStringify && !hasOtherCall;
}

const explanatoryComment =
  /\b(?:error|errors|exception|exceptions|fails?|failed|failing|failure|failures|throw|throws|thrown|reject|rejects|rejected|safe|ignore|ignored|ignoring|fall back|fallback|optional|best[- ]effort|non[- ]blocking|without blocking|never block|retry|retries|swallow|swallowed|expected|benign|harmless|no[- ]?op|will recover|defaults?|missing|continu\w*|skipp\w*|lint|eslint|loadwise)\b/i;

function hasExplanatoryLeadingComment(sourceFile: SourceFile, pos: number): boolean {
  const ranges = ts.getLeadingCommentRanges(sourceFile.text, pos);
  return Boolean(ranges?.some((range) => explanatoryComment.test(sourceFile.text.slice(range.pos, range.end))));
}

function swallowKind(
  sourceFile: SourceFile,
  clause: CatchClause,
  checker?: CheckerAdapter,
): 'empty' | 'logs' | undefined {
  const tryStatement = clause.parent;
  const statements = clause.block.statements;
  if (hasComment(sourceFile, clause.block)) return;
  // A comment directly above the try, such as "non-blocking", explains the catch only when it mentions error/fallback handling.
  if (hasExplanatoryLeadingComment(sourceFile, tryStatement.pos)) return;
  if (probesOptionalModule(tryStatement.tryBlock) || insideCleanupPath(tryStatement)) return;
  if (tryStatement.tryBlock.statements.length && tryStatement.tryBlock.statements.every(isCleanupCall)) return;
  if (assignsOverDefault(tryStatement) || throwsAfter(tryStatement) || returnsEmptyAfter(tryStatement)) return;
  if (retriesInLoop(tryStatement) || passesToNext(tryStatement)) return;
  if (onlyAwaitsCache(tryStatement.tryBlock, checker) || onlySerializesTelemetry(tryStatement.tryBlock)) return;
  if (!statements.length) return hasDeclaredFallback(tryStatement) ? undefined : 'empty';
  if (statements.every(isLoggingCall) && continuesAfter(tryStatement) && !logExplainsFallback(statements))
    return 'logs';
}

// Input that is not valid JSON or base64 usually just means "no value supplied", so the default
// stays in use.
function parsesInput(tryBlock: Block): boolean {
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const names = calleeNames(node);
    if (names.join('.') === 'JSON.parse' || ['atob', 'decodeURIComponent'].includes(names[0])) found = true;
  });
  return found;
}

// Preserved version banners and bundler license references identify copied builds. A plain license
// comment or mention is also common in authored JavaScript, so it is insufficient by itself.
function hasBundleBanner(sourceFile: SourceFile, file: string): boolean {
  if (!javaScriptFile.test(file)) return false;
  const text = sourceFile.text;
  const [first] = ts.getLeadingCommentRanges(text, text.startsWith('#!') ? text.indexOf('\n') + 1 : 0) ?? [];
  if (!first) return false;
  const comment = text.slice(first.pos, first.end);
  return (
    bundleLicenseNotice.test(comment) ||
    (bundleVersion.test(comment) && (comment.startsWith('/*!') || /@license\b/.test(comment)))
  );
}

const advice =
  ' The failure is hidden from the caller, so the code carries on as if it had succeeded. Rethrow, return an error value, record a failure status, or add a comment saying why ignoring the error is safe.';

function swallowedErrorApplies(sourceFile: SourceFile, file: string, isGenerated?: boolean): boolean {
  return (
    !testPathKind(file) &&
    !testPathKindInProject(sourceFile.fileName) &&
    !vendoredFolder.test(normalizeSlashes(file)) &&
    !hasBundleBanner(sourceFile, file) &&
    !(isGenerated ?? generatedSource(sourceFile, file))
  );
}

function isPromiseTypeNode(type: TypeNode | undefined): boolean {
  return (
    type !== undefined &&
    ts.isTypeReferenceNode(type) &&
    ts.isIdentifier(type.typeName) &&
    (type.typeName.text === 'Promise' || type.typeName.text === 'PromiseLike')
  );
}

function declaresPromiseParameter(node: Node, name: string): boolean {
  if (!ts.isFunctionLike(node)) return false;
  return node.parameters.some(
    (param) => ts.isIdentifier(param.name) && param.name.text === name && isPromiseTypeNode(param.type),
  );
}

function isPromiseTypedName(name: string, scopeNode: Node): boolean {
  for (let current: Node | undefined = scopeNode; current; current = current.parent) {
    if (ts.isFunctionLike(current)) {
      const param = current.parameters.find((entry) => ts.isIdentifier(entry.name) && entry.name.text === name);
      if (param) return isPromiseTypeNode(param.type);
    }
    if (!ts.isBlock(current) && !ts.isSourceFile(current)) continue;
    for (const statement of current.statements) {
      if (!ts.isVariableStatement(statement)) continue;
      const declaration = statement.declarationList.declarations.find(
        (entry) => ts.isIdentifier(entry.name) && entry.name.text === name,
      );
      if (declaration)
        return (
          isPromiseTypeNode(declaration.type) ||
          !!(declaration.initializer && isPromiseReceiver(declaration.initializer, false))
        );
    }
  }
  return false;
}

function isRejectionHandler(receiver: Expression, checker?: CheckerAdapter): boolean {
  if (isPromiseReceiver(receiver)) return true;
  if (!checker) return false;
  const type = checker.getTypeAtLocation(receiver);
  if (!type.getProperty('then')) return false;
  const awaited = checker.getAwaitedType(type);
  return !!awaited && awaited !== type;
}

function isPromiseReceiver(expression: Expression, allowLookup = true): boolean {
  const receiver = withoutWrappers(expression);
  if (ts.isNewExpression(receiver) && ts.isIdentifier(receiver.expression) && receiver.expression.text === 'Promise') {
    return true;
  }
  if (ts.isCallExpression(receiver)) {
    const callee = withoutWrappers(receiver.expression);
    if (ts.isPropertyAccessExpression(callee)) {
      const target = withoutWrappers(callee.expression);
      if (ts.isIdentifier(target) && target.text === 'Promise') return true;
      if (['then', 'catch', 'finally'].includes(callee.name.text)) return true;
    }
    if (ts.isIdentifier(callee) && callee.text === 'fetch') return true;
  }
  if (allowLookup && ts.isIdentifier(receiver)) {
    return isPromiseTypedName(receiver.text, receiver);
  }
  return false;
}

function promiseSwallowKind(sourceFile: SourceFile, body: Block | Expression): 'empty' | 'logs' | undefined {
  if (!ts.isBlock(body)) {
    if (
      ts.getLeadingCommentRanges(sourceFile.text, body.pos)?.length ||
      ts.getTrailingCommentRanges(sourceFile.text, body.pos)?.length ||
      ts.getTrailingCommentRanges(sourceFile.text, body.end)?.length
    )
      return;
    const expression = withoutWrappers(body);
    const call = ts.isAwaitExpression(expression) ? withoutWrappers(expression.expression) : expression;
    if (ts.isCallExpression(call) && isLoggingCall(call) && !fallbackWording.test(messageText(call))) return 'logs';
    return;
  }
  if (hasComment(sourceFile, body)) return;
  if (!body.statements.length) return 'empty';
  if (body.statements.every(isLoggingCall) && !logExplainsFallback(body.statements)) return 'logs';
}

function returnsCatchResult(call: CallExpression): boolean {
  const parent = outermostExpression(call).parent;
  const owner = ts.isAwaitExpression(parent) ? outermostExpression(parent).parent : parent;
  return ts.isReturnStatement(owner) || ts.isArrowFunction(owner);
}

function reportsFailure(statement: Statement): boolean {
  if (ts.isBlock(statement)) return statement.statements.length === 1 && reportsFailure(statement.statements[0]);
  if (ts.isThrowStatement(statement)) return true;
  if (!ts.isReturnStatement(statement) || !statement.expression) return false;
  const result = withoutWrappers(statement.expression);
  if (result.kind === ts.SyntaxKind.FalseKeyword) return true;
  if (!ts.isCallExpression(result) || calleeNames(result).join('.') !== 'Response.json') return false;
  const options = result.arguments[1];
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  const status = options.properties.at(-1);
  return (
    !!status &&
    ts.isPropertyAssignment(status) &&
    ts.isIdentifier(status.name) &&
    status.name.text === 'status' &&
    ts.isNumericLiteral(status.initializer) &&
    /^[45]\d\d$/.test(status.initializer.text)
  );
}

// An empty or log-only block resolves to undefined. The next guard handles precisely that result.
function guardsMissingResult(call: CallExpression): boolean {
  const awaited = outermostExpression(call).parent;
  if (!ts.isAwaitExpression(awaited)) return false;
  const declaration = outermostExpression(awaited).parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || list.declarations.length !== 1 || !ts.isVariableStatement(list.parent))
    return false;
  const guard = nextStatement(list.parent);
  if (!guard || !ts.isIfStatement(guard)) return false;
  const condition = withoutWrappers(guard.expression);
  if (!ts.isPrefixUnaryExpression(condition) || condition.operator !== ts.SyntaxKind.ExclamationToken) return false;
  const target = withoutWrappers(condition.operand);
  return ts.isIdentifier(target) && target.text === declaration.name.text && reportsFailure(guard.thenStatement);
}

function observesPendingField(call: CallExpression, receiver: Expression, checker?: CheckerAdapter): boolean {
  if (!checker || !ts.isExpressionStatement(outermostExpression(call).parent)) return false;
  if (
    !ts.isPropertyAccessExpression(receiver) ||
    receiver.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    !ts.isIdentifier(receiver.name)
  )
    return false;
  const owner = ts.findAncestor(call, ts.isClassLike);
  if (!owner || !/\bsuppress unhandled rejection\b/i.test(call.getFullText().slice(0, call.getLeadingTriviaWidth())))
    return false;
  return referencesOf(receiver.name, owner, checker).some(
    ({ parent }) =>
      ts.isPropertyAccessExpression(parent) &&
      parent.expression.kind === ts.SyntaxKind.ThisKeyword &&
      ts.isAwaitExpression(outermostExpression(parent).parent),
  );
}

function finalizerCleanup(call: CallExpression, receiver: Expression): boolean {
  if (
    !ts.isCallExpression(receiver) ||
    !/^(?:cleanup|dispose|unlink|rm|close)$/.test(calleeNames(receiver).at(-1) ?? '')
  )
    return false;
  const callback = outermostExpression(call).parent;
  if (!ts.isArrowFunction(callback)) return false;
  const finalizer = callback.parent;
  return (
    ts.isCallExpression(finalizer) &&
    finalizer.arguments[0] === callback &&
    ts.isPropertyAccessExpression(finalizer.expression) &&
    finalizer.expression.name.text === 'finally'
  );
}

// A terminal background task has no success continuation. Require an explicit discard or a
// timer callback and a logger that actually receives the rejection.
function observesRejection(
  call: CallExpression,
  receiver: Expression,
  callback: ArrowFunction | FunctionExpression,
  checker?: CheckerAdapter,
): boolean {
  if (!logsRejection(callback)) return false;
  const parent = outermostExpression(call).parent;
  const statement = ts.isVoidExpression(parent) ? outermostExpression(parent).parent : parent;
  if (!ts.isExpressionStatement(statement)) return false;
  const body = statement.parent;
  if (!ts.isBlock(body) || body.statements.at(-1) !== statement) return false;
  const owner = body.parent;
  if (!ts.isFunctionLike(owner)) return false;
  if (ts.isVoidExpression(parent)) return true;
  // Observing a caller-supplied promise leaves the original rejection visible to the caller.
  if (body.statements.length === 1 && ts.isIdentifier(receiver) && owner.type?.kind === ts.SyntaxKind.VoidKeyword)
    return declaresPromiseParameter(owner, receiver.text);
  const timer = owner.parent;
  return (
    !!checker &&
    ts.isCallExpression(timer) &&
    timer.arguments[0] === owner &&
    isUnshadowedGlobal(timer.expression, 'setTimeout', checker)
  );
}

function logsRejection(callback: ArrowFunction | FunctionExpression): boolean {
  const error = callback.parameters[0]?.name;
  if (!error || !ts.isIdentifier(error) || ts.isBlock(callback.body)) return false;
  const logger = withoutWrappers(callback.body);
  if (!ts.isCallExpression(logger)) return false;
  return logger.arguments.some((argument) => {
    const value =
      ts.isPropertyAccessExpression(argument) && argument.name.text === 'stack' ? argument.expression : argument;
    return ts.isIdentifier(value) && value.text === error.text;
  });
}

function rejectionCallback(call: CallExpression, method: string): Expression | undefined {
  if (method === 'catch') return call.arguments[0];
  if (method === 'then') return call.arguments[1];
  return undefined;
}

function checkSwallowedErrors(
  sourceFile: SourceFile,
  file: string,
  isGenerated?: boolean,
  checker?: CheckerAdapter,
): Finding[] {
  if (!swallowedErrorApplies(sourceFile, file, isGenerated)) return [];
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node: Node) => {
    if (ts.isCatchClause(node)) {
      const kind = swallowKind(sourceFile, node, checker);
      if (!kind) return;
      const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      findings.push({
        file,
        line: position.line + 1,
        column: position.character + 1,
        ruleId: 'swallowed-error',
        message:
          (kind === 'empty'
            ? 'This catch block is empty.'
            : 'This catch block only logs the error and the code after it continues.') + advice,
        ...(kind === 'logs' &&
          parsesInput(node.parent.tryBlock) && {
            contextualReason:
              'The try block parses input, so the logged failure may just mean no valid value was supplied.',
          }),
      });
      return;
    }
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const callback = rejectionCallback(node, node.expression.name.text);
      if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
      if (insideCleanupPath(node)) return;
      // A terminal concise callback hands the logger's return value to the caller as a fallback.
      if (!ts.isBlock(callback.body) && returnsCatchResult(node)) return;
      const statement = ts.findAncestor(node.parent, (parent) =>
        ts.isFunctionLike(parent) ? 'quit' : ts.isStatement(parent),
      );
      if (hasExplanatoryLeadingComment(sourceFile, statement?.pos ?? node.pos)) return;
      const kind = promiseSwallowKind(sourceFile, callback.body);
      if (!kind || (kind === 'logs' && observesRejection(node, node.expression.expression, callback, checker))) return;
      const receiver = node.expression.expression;
      if (
        hasExplanatoryLeadingComment(sourceFile, callback.pos) ||
        hasExplanatoryLeadingComment(sourceFile, receiver.end)
      )
        return;
      if (!isRejectionHandler(receiver, checker)) return;
      if (
        node.expression.name.text === 'catch' &&
        ts.isBlock(callback.body) &&
        (guardsMissingResult(node) || observesPendingField(node, receiver, checker) || finalizerCleanup(node, receiver))
      )
        return;
      const position = sourceFile.getLineAndCharacterOfPosition(callback.getStart(sourceFile));
      findings.push({
        file,
        line: position.line + 1,
        column: position.character + 1,
        ruleId: 'swallowed-error',
        message:
          (kind === 'empty' ? 'This catch callback is empty.' : 'This catch callback only logs the error.') + advice,
      });
    }
  });
  return findings;
}

export { checkSwallowedErrors, swallowedErrorApplies };
