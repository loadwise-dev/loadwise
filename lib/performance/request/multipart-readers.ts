// upload-without-size-limit for body readers that buffer a whole multipart request and take no
// size option: h3 `readMultipartFormData(event)`.
import { ts } from '../engine/compiler.js';
import { resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const H3_MODULE = 'h3';
const H3_READER = 'readMultipartFormData';
// A handler that reads this header is taken to check the request size itself before parsing.
const CONTENT_LENGTH = /content-length/i;

function readsContentLength(call: CallExpression): boolean {
  const handler = ts.findAncestor(call.parent, ts.isFunctionLike);
  return CONTENT_LENGTH.test((handler ?? call.getSourceFile()).getText());
}

// Nuxt auto-imports the reader with no import to resolve, so only an explicit `h3` import counts.
function checkMultipartReader(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = unwrapExpression(call.expression);
  if (!ts.isIdentifier(callee) || !call.getSourceFile().text.includes(H3_READER)) return;
  const binding = resolveImportedBinding(callee, context.checker);
  if (binding?.module !== H3_MODULE || binding.exported !== H3_READER) return;
  if (readsContentLength(call)) return;
  context.report(
    callee,
    'upload-without-size-limit',
    `\`${callee.text}\` buffers the whole multipart body in memory, and h3 applies no size limit to it. Reject requests above a byte limit first (for example from the \`content-length\` header), or parse the upload with a streaming parser that enforces \`limits.fileSize\`.`,
  );
}

export { checkMultipartReader };
