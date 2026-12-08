// upload-without-size-limit for body readers that buffer a whole multipart request and take no
// size option: h3 `readMultipartFormData(event)`, imported by name or through `import * as h3`.
import { ts } from '../engine/compiler.js';
import {
  constInitializer,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node, Statement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const H3_MODULE = 'h3';
const H3_READER = 'readMultipartFormData';
// h3 2.x: throws 413 when the declared or streamed body is larger than the limit.
const H3_SIZE_ASSERTION = 'assertBodySize';
const CONTENT_LENGTH = 'content-length';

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

// A `'content-length'` header name read in the expression, or in the `const` it reads it through.
function readsContentLength(expression: Node, checker: CheckerAdapter, followConst = true): boolean {
  if (ts.isStringLiteralLike(expression)) return expression.text.toLowerCase() === CONTENT_LENGTH;
  if (ts.isIdentifier(expression) && followConst) {
    const initializer = constInitializer(expression, checker);
    return initializer !== undefined && readsContentLength(initializer, checker, false);
  }
  if (ts.isFunctionLike(expression)) return false;
  return ts.forEachChild(expression, (child) => readsContentLength(child, checker, followConst) || undefined) === true;
}

function exits(statement: Statement): boolean {
  if (ts.isThrowStatement(statement) || ts.isReturnStatement(statement)) return true;
  return ts.isBlock(statement) && statement.statements.some(exits);
}

// `if (Number(getHeader(event, 'content-length')) > MAX) throw createError(...)`, or h3 2.x
// `assertBodySize(event, MAX)`: a check that rejects a large request before it is parsed.
function rejectsLargeBody(statement: Statement, checker: CheckerAdapter): boolean {
  if (ts.isIfStatement(statement))
    return exits(statement.thenStatement) && readsContentLength(statement.expression, checker);
  if (!ts.isExpressionStatement(statement)) return false;
  let expression = unwrapExpression(statement.expression);
  if (ts.isAwaitExpression(expression)) expression = unwrapExpression(expression.expression);
  return (
    ts.isCallExpression(expression) &&
    h3Export(unwrapExpression(expression.expression), checker) === H3_SIZE_ASSERTION
  );
}

// Whether a statement before the reader, in its block or an enclosing one of the same handler,
// rejects large requests.
function guardedBeforeParsing(call: CallExpression, checker: CheckerAdapter): boolean {
  const handler = ts.findAncestor(call.parent, ts.isFunctionLike);
  let child: Node = call;
  for (let parent = call.parent; parent && parent !== handler; child = parent, parent = parent.parent) {
    if (!ts.isBlock(parent) && !ts.isSourceFile(parent) && !ts.isCaseClause(parent) && !ts.isDefaultClause(parent))
      continue;
    for (const statement of parent.statements) {
      if (statement === child) break;
      if (rejectsLargeBody(statement, checker)) return true;
    }
  }
  return false;
}

// Nuxt auto-imports the reader with no import to resolve, so only an explicit `h3` import counts.
function checkMultipartReader(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = unwrapExpression(call.expression);
  if (!call.getSourceFile().text.includes(H3_READER)) return;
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
