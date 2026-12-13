import { ts } from '../../shared/analysis/compiler.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { describeCall, isDefaultAxios, isGlobalFetch } from '../request/http-timeouts.js';
import { checkQueueRetryConfig } from './queue-retry-config.js';
import type {
  CallExpression,
  DoStatement,
  Expression,
  ForStatement,
  Identifier,
  Node,
  TryStatement,
  WhileStatement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import { checkSuperagentRetry } from './superagent-retry.js';

const RULE_ID = 'retry-without-backoff';
const BACKOFF_ADVICE =
  'Add exponential backoff with jitter (for example `delay = base * 2 ** attempt + random jitter`)';
const HTTP_PACKAGES = new Set(['got', 'ky', 'undici', 'axios', 'node-fetch', 'superagent']);
// Whole words of a camelCase or snake_case name, so `maxRetries` and `ATTEMPTS_LEFT` count while
// `entries`, `countries` and `registry` do not.
const RETRY_WORDS = new Set([
  'retry',
  'retries',
  'retried',
  'retrying',
  'attempt',
  'attempts',
  'try',
  'tries',
  'trying',
]);
// A word written without boundaries, such as `MAXRETRIES` or `retrycount`, counts when it starts or ends with one of
// these. The short `try` and `tries` are left out because plurals such as `entries` and `countries` end in them.
const RETRY_AFFIXES = ['retry', 'retries', 'retried', 'retrying', 'attempt', 'attempts', 'trying'];
const CAMEL_BOUNDARY = /([a-z\d])([A-Z])/g;
const WORD_SEPARATOR = /[_$\d]+/;
const AXIOS_RETRY_PACKAGE = 'axios-retry';
const AXIOS_RETRY_EXPORTS = new Set(['default', 'axiosRetry']);
const DELAY_NAME = /sleep|delay|backoff|^wait|settimeout|^pause|throttle/i;
type RetryLoop = ForStatement | WhileStatement | DoStatement;

function isRetryLoopKind(node: Node): node is RetryLoop {
  return ts.isForStatement(node) || ts.isWhileStatement(node) || ts.isDoStatement(node);
}

function rootIdentifier(expression: Expression): Identifier | undefined {
  let current = ts.skipOuterExpressions(expression);
  while (
    ts.isPropertyAccessExpression(current) ||
    ts.isElementAccessExpression(current) ||
    ts.isCallExpression(current)
  ) {
    current = ts.skipOuterExpressions(current.expression);
  }
  return ts.isIdentifier(current) ? current : undefined;
}

function importedPackage(identifier: Identifier, checker: CheckerAdapter): string | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!declaration) return;
  const importDeclaration = ts.findAncestor(declaration, ts.isImportDeclaration);
  return importDeclaration && ts.isStringLiteral(importDeclaration.moduleSpecifier)
    ? importDeclaration.moduleSpecifier.text
    : undefined;
}

function isNetworkCall(node: CallExpression, context: PerformanceRuleContext): boolean {
  const described = describeCall(node);
  if (described?.library === 'fetch') return isGlobalFetch(described.receiver, context);
  if (described) return isDefaultAxios(described.receiver, context);
  const root = rootIdentifier(node.expression);
  if (!root) return false;
  const packageName = importedPackage(root, context.checker);
  return packageName !== undefined && HTTP_PACKAGES.has(packageName);
}

function isRetryWord(word: string): boolean {
  const lowered = word.toLowerCase();
  return (
    RETRY_WORDS.has(lowered) || RETRY_AFFIXES.some((affix) => lowered.startsWith(affix) || lowered.endsWith(affix))
  );
}

function isRetryName(name: string): boolean {
  return name.replaceAll(CAMEL_BOUNDARY, '$1_$2').split(WORD_SEPARATOR).some(isRetryWord);
}

function mentionsRetryName(expression: Expression): boolean {
  let found = false;
  (function visit(child: Node): void {
    if (ts.isIdentifier(child) && isRetryName(child.text)) found = true;
    else ts.forEachChild(child, visit);
  })(expression);
  return found;
}

// `for (let attempt = 0; attempt < 3; ...)`, `for (;;)`, `while (true)` and `while (retries-- > 0)`
// retry; `while (queue.length)` does not.
function isRetryLoop(loop: RetryLoop): boolean {
  if (ts.isForStatement(loop)) return !loop.condition || mentionsRetryName(loop.condition);
  const condition = loop.expression;
  return condition.kind === ts.SyntaxKind.TrueKeyword || mentionsRetryName(condition);
}

// A retry loop leaves through the successful attempt; a loop that never returns or breaks is a
// batch, not a retry.
function containsExit(block: Node): boolean {
  let found = false;
  (function visit(child: Node): void {
    if (ts.isFunctionLike(child)) return;
    if (ts.isReturnStatement(child) || ts.isBreakStatement(child)) found = true;
    else ts.forEachChild(child, visit);
  })(block);
  return found;
}

function callName(call: CallExpression): string {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
  return ts.isIdentifier(callee) ? callee.text : '';
}

function waitsInside(loop: RetryLoop): boolean {
  let found = false;
  (function visit(child: Node): void {
    if (found) return;
    if (ts.isCallExpression(child) && DELAY_NAME.test(callName(child))) found = true;
    else ts.forEachChild(child, visit);
  })(loop.statement);
  return found;
}

// `continue` with no label targets the nearest loop, so one inside a nested loop restarts that loop instead.
function continuesLoop(block: Node, loop: RetryLoop): boolean {
  const label = ts.isLabeledStatement(loop.parent) ? loop.parent.label.text : undefined;
  let found = false;
  (function visit(child: Node, insideNestedLoop: boolean): void {
    if (found || ts.isFunctionLike(child)) return;
    if (ts.isContinueStatement(child)) {
      found = child.label ? child.label.text === label : !insideNestedLoop;
      return;
    }
    const nested = insideNestedLoop || ts.isIterationStatement(child, false);
    ts.forEachChild(child, (grandchild) => visit(grandchild, nested));
  })(block, false);
  return found;
}

// A catch that ends in `throw`, `return` or `break` gives up instead of starting another attempt, unless it can
// `continue` the loop first, as in `if (attempt < max) continue; throw error;`.
function catchStartsNextAttempt(tryStatement: TryStatement, loop: RetryLoop): boolean {
  const catchBlock = tryStatement.catchClause?.block;
  const last = catchBlock?.statements.at(-1);
  if (!catchBlock || !last) return true;
  if (!(ts.isThrowStatement(last) || ts.isReturnStatement(last) || ts.isBreakStatement(last))) return true;
  return continuesLoop(catchBlock, loop);
}

// The loop that retries `node` after the catch of the try that holds it, within the same function.
function retryLoopOf(node: Node): RetryLoop | undefined {
  let child = node;
  let tryStatement: TryStatement | undefined;
  for (let parent = node.parent; parent && !ts.isFunctionLike(parent); child = parent, parent = parent.parent) {
    if (!tryStatement && ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause) {
      tryStatement = parent;
    }
    if (tryStatement && isRetryLoopKind(parent)) {
      return containsExit(tryStatement.tryBlock) && catchStartsNextAttempt(tryStatement, parent) && isRetryLoop(parent)
        ? parent
        : undefined;
    }
  }
}

function checkRetryLoop(node: CallExpression, context: PerformanceRuleContext): void {
  const loop = retryLoopOf(node);
  if (!loop || waitsInside(loop)) return;
  if (!isNetworkCall(node, context)) return;
  context.report(
    node,
    RULE_ID,
    `This request is retried in a loop with no wait between attempts, so a struggling server is hit again at full speed. ${BACKOFF_ADVICE} before the next attempt.`,
  );
}

function lacksRetryDelay(options: Expression | undefined): boolean {
  if (!options) return true;
  const literal = ts.skipOuterExpressions(options);
  if (!ts.isObjectLiteralExpression(literal)) return false;
  if (literal.properties.some((property) => ts.isSpreadAssignment(property))) return false;
  return !literal.properties.some((property) => staticPropertyName(property.name) === 'retryDelay');
}

// The configuring function itself, not a named helper such as `exponentialDelay`, which takes no options.
function isAxiosRetryFunction(callee: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(callee)?.declarations?.[0];
  if (!declaration) return false;
  if (ts.isImportClause(declaration)) return true;
  return (
    ts.isImportSpecifier(declaration) && AXIOS_RETRY_EXPORTS.has((declaration.propertyName ?? declaration.name).text)
  );
}

function checkAxiosRetry(node: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isIdentifier(callee) || !lacksRetryDelay(node.arguments[1])) return;
  if (importedPackage(callee, context.checker) !== AXIOS_RETRY_PACKAGE) return;
  if (!isAxiosRetryFunction(callee, context.checker)) return;
  context.report(
    node,
    RULE_ID,
    `axios-retry waits 0 ms between attempts unless \`retryDelay\` is set. ${BACKOFF_ADVICE}: pass \`retryDelay: axiosRetry.exponentialDelay\`.`,
    'Another interceptor or a custom adapter may already delay retries, which this check cannot see.',
  );
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  checkAxiosRetry(node, context);
  checkQueueRetryConfig(node, context);
  checkRetryLoop(node, context);
  checkSuperagentRetry(node, context);
}

export { check };
