// upload-without-size-limit for body readers that buffer a whole multipart request and take no
// size option: h3 `readMultipartFormData(event)`, imported by name or through `import * as h3`.
import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node, SourceFile, Statement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const H3_MODULE = 'h3';
const H3_READER = 'readMultipartFormData';
// h3 2.x: throws 413 when the declared or streamed body is larger than the limit.
const H3_SIZE_ASSERTION = 'assertBodySize';
const CONTENT_LENGTH = 'content-length';
const MAX_VALUE_HOPS = 5;

// The h3 export a callee names: `readMultipartFormData` imported by name, or `h3.readMultipartFormData`.
function h3Export(callee: Expression, checker: CheckerAdapter): string | undefined {
  if (ts.isIdentifier(callee)) {
    const binding = resolveImportedBinding(callee, checker);
    return binding?.module === H3_MODULE ? binding.exported : undefined;
  }
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const binding = resolveImportedBinding(unwrapExpression(callee.expression), checker);
  return binding?.module === H3_MODULE && binding.exported === '*' ? staticMemberName(callee) : undefined;
}

// Resolve a short local chain, including const aliases around a numeric conversion.
function readsContentLength(expression: Expression, checker: CheckerAdapter, hops = MAX_VALUE_HOPS): boolean {
  if (hops === 0) return false;
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    return initializer !== undefined && readsContentLength(initializer, checker, hops - 1);
  }
  if (ts.isElementAccessExpression(value))
    return isHeaders(value.expression) && isContentLengthKey(value.argumentExpression, checker);
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.PlusToken)
    return readsContentLength(value.operand, checker, hops - 1);
  if (!ts.isCallExpression(value)) return false;
  const callee = unwrapExpression(value.expression);
  const [argument, radix] = value.arguments;
  if (
    argument &&
    (isUnshadowedGlobal(callee, 'Number', checker) ||
      (isUnshadowedGlobal(callee, 'parseInt', checker) &&
        (!radix || (ts.isNumericLiteral(radix) && radix.text === '10'))))
  )
    return readsContentLength(argument, checker, hops - 1);
  const exported = h3Export(callee, checker);
  if (exported === 'getHeader' || exported === 'getRequestHeader')
    return isContentLengthKey(value.arguments[1], checker);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'get' &&
    isHeaders(callee.expression) &&
    isContentLengthKey(value.arguments[0], checker)
  );
}

function isHeaders(expression: Expression): boolean {
  const value = unwrapExpression(expression);
  return (
    (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) &&
    staticMemberName(value) === 'headers'
  );
}

function isContentLengthKey(expression: Expression | undefined, checker: CheckerAdapter): boolean {
  let value = expression && unwrapExpression(expression);
  for (let hops = 0; value && ts.isIdentifier(value) && hops < MAX_VALUE_HOPS; hops++)
    value = constInitializer(value, checker);
  return !!value && ts.isStringLiteralLike(value) && value.text.toLowerCase() === CONTENT_LENGTH;
}

function checksOversizedBody(condition: Expression, checker: CheckerAdapter): boolean {
  const expression = unwrapExpression(condition);
  if (!ts.isBinaryExpression(expression)) return false;
  switch (expression.operatorToken.kind) {
    case ts.SyntaxKind.GreaterThanToken:
    case ts.SyntaxKind.GreaterThanEqualsToken:
      return readsContentLength(expression.left, checker) && !readsContentLength(expression.right, checker);
    case ts.SyntaxKind.LessThanToken:
    case ts.SyntaxKind.LessThanEqualsToken:
      return readsContentLength(expression.right, checker) && !readsContentLength(expression.left, checker);
    default:
      return false;
  }
}

function exits(statement: Statement): boolean {
  if (ts.isThrowStatement(statement) || ts.isReturnStatement(statement)) return true;
  return ts.isBlock(statement) && statement.statements.some(exits);
}

// `if (Number(getHeader(event, 'content-length')) > MAX) throw createError(...)`, or h3 2.x
// `assertBodySize(event, MAX)`: a check that rejects a large request before it is parsed.
function rejectsLargeBody(statement: Statement, checker: CheckerAdapter): boolean {
  if (ts.isIfStatement(statement))
    return exits(statement.thenStatement) && checksOversizedBody(statement.expression, checker);
  if (!ts.isExpressionStatement(statement)) return false;
  let expression = unwrapExpression(statement.expression);
  if (ts.isAwaitExpression(expression)) expression = unwrapExpression(expression.expression);
  return (
    ts.isCallExpression(expression) && h3Export(unwrapExpression(expression.expression), checker) === H3_SIZE_ASSERTION
  );
}

// Whether a statement before the reader, in its block or an enclosing one of the same handler,
// rejects large requests.
function guardedBeforeParsing(call: CallExpression, checker: CheckerAdapter): boolean {
  const handler = ts.findAncestor(call.parent, ts.isFunctionLike);
  let child: Node = call;
  for (let parent = call.parent; parent && parent !== handler; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && parent.elseStatement === child && rejectsLargeBody(parent, checker)) return true;
    if (!ts.isBlock(parent) && !ts.isSourceFile(parent) && !ts.isCaseClause(parent) && !ts.isDefaultClause(parent))
      continue;
    for (const statement of parent.statements) {
      if (statement === child) break;
      if (rejectsLargeBody(statement, checker)) return true;
    }
  }
  return false;
}

// Whether a file names the reader at all, cached because the check runs on every call.
const mentionsReader = new WeakMap<SourceFile, boolean>();

function fileMentionsReader(sourceFile: SourceFile): boolean {
  let mentions = mentionsReader.get(sourceFile);
  if (mentions === undefined) mentionsReader.set(sourceFile, (mentions = sourceFile.text.includes(H3_READER)));
  return mentions;
}

// Nuxt auto-imports the reader with no import to resolve, so only an explicit `h3` import counts.
function checkMultipartReader(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = unwrapExpression(call.expression);
  if (!fileMentionsReader(call.getSourceFile())) return;
  if (h3Export(callee, context.checker) !== H3_READER) return;
  if (guardedBeforeParsing(call, context.checker)) return;
  const name = ts.isIdentifier(callee) ? callee.text : H3_READER;
  context.report(
    callee,
    'upload-without-size-limit',
    `\`${name}\` buffers the whole multipart body in memory, and h3 applies no size limit to it. Reject requests above a byte limit first (for example from the \`content-length\` header), or parse the upload with a streaming parser that enforces \`limits.fileSize\`.`,
  );
}

export { checkMultipartReader };
