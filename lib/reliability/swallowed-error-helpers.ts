import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import type { Block, CallExpression, Expression, Node, SourceFile, Statement } from 'typescript';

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

// A failed cleanup in a finally or catch block must not hide the error that is already propagating.
function insideCleanupPath(node: Node) {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) return false;
    if (ts.isCatchClause(parent) || (ts.isTryStatement(parent) && parent.finallyBlock === child)) return true;
  }
  return false;
}

function nextStatement(statement: Statement): Statement | undefined {
  const parent = statement.parent;
  if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) return;
  return parent.statements[parent.statements.indexOf(statement) + 1];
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

const explanatoryComment =
  /\b(?:error|errors|exception|exceptions|fails?|failed|failing|failure|failures|throw|throws|thrown|reject|rejects|rejected|safe|ignore|ignored|ignoring|fall back|fallback|optional|best[- ]effort|non[- ]blocking|without blocking|never block|retry|retries|swallow|swallowed|expected|benign|harmless|no[- ]?op|will recover|defaults?|missing|continu\w*|skipp\w*|lint|eslint|loadwise)\b/i;

function hasExplanatoryLeadingComment(sourceFile: SourceFile, pos: number): boolean {
  const ranges = ts.getLeadingCommentRanges(sourceFile.text, pos);
  return Boolean(ranges?.some((range) => explanatoryComment.test(sourceFile.text.slice(range.pos, range.end))));
}

const advice =
  ' The failure is hidden from the caller, so the code carries on as if it had succeeded. Rethrow, return an error value, record a failure status, or add a comment saying why ignoring the error is safe.';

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

export {
  loggerNames,
  cleanupMethods,
  callOf,
  withoutWrappers,
  calleeNames,
  isLoggingCall,
  isCleanupCall,
  hasComment,
  insideCleanupPath,
  nextStatement,
  fallbackWording,
  messageText,
  logExplainsFallback,
  hasExplanatoryLeadingComment,
  advice,
  reportsFailure,
};
