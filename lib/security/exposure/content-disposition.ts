import { ts } from '../../performance/engine/compiler.js';
import { stripExpression } from '../bindings.js';
import { isHttpResponse } from '../express-registration.js';
import { initializerOf, reportTraced } from '../injection/shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const headerSetters = new Set(['setHeader', 'header', 'set', 'append']);
const maxAliasDepth = 5;

function parts(expression: Expression, context: SecurityRuleContext, depth = 0): (string | Expression)[] {
  const value = stripExpression(expression);
  if (ts.isStringLiteralLike(value)) return [value.text];
  if (ts.isTemplateExpression(value)) {
    return [value.head.text, ...value.templateSpans.flatMap(({ expression, literal }) => [expression, literal.text])];
  }
  if (depth < maxAliasDepth && ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    return [...parts(value.left, context, depth + 1), ...parts(value.right, context, depth + 1)];
  }
  if (depth < maxAliasDepth && ts.isIdentifier(value)) {
    const initializer = initializerOf(value, context.checker);
    if (initializer && initializer.getSourceFile() === value.getSourceFile()) {
      const initialParts = parts(initializer, context, depth + 1);
      if (initialParts.some((part) => typeof part === 'string')) return initialParts;
    }
  }
  return [value];
}

// A semicolon inside a preceding quoted parameter does not begin another parameter.
function currentParameter(prefix: string): string {
  let quoted = false;
  let start = 0;
  for (let index = 0; index < prefix.length; index++) {
    if (quoted && prefix[index] === '\\') index++;
    else if (prefix[index] === '"') quoted = !quoted;
    else if (!quoted && prefix[index] === ';') start = index + 1;
  }
  return prefix.slice(start);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const callee = stripExpression(call.expression);
  const [name, value] = call.arguments;
  if (!name || !value || !ts.isPropertyAccessExpression(callee) || !headerSetters.has(callee.name.text)) return;
  const headerName = parts(name, context);
  if (
    headerName.some((part) => typeof part !== 'string') ||
    headerName.join('').toLowerCase() !== 'content-disposition'
  )
    return;
  if (!isHttpResponse(callee.expression, context)) return;

  let prefix = '';
  for (const part of parts(value, context)) {
    if (typeof part === 'string') {
      prefix += part;
      continue;
    }
    const parameter = /^\s*filename\*?\s*=(.*)$/is.exec(currentParameter(prefix));
    if (parameter) {
      const filename = parameter[1].trimStart();
      const openQuote = /^"(?:[^"\\]|\\.)*$/.test(filename);
      const alreadyClosed = filename.startsWith('"') && !openQuote;
      const trace = alreadyClosed ? undefined : context.taint.trace(part, 'header');
      if (trace) {
        reportTraced(
          context,
          part,
          'raw-content-disposition-filename',
          'Request data is inserted into a raw Content-Disposition filename parameter. Use a disposition builder or a framework attachment API.',
          trace,
          'Review filename parameter encoding and any validation performed before this response.',
        );
        return;
      }
    }
    prefix += 'x';
  }
}

export { check };
