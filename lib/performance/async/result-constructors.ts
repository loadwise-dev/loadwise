import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import { skipParentheses } from '../analysis/call-syntax.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const EITHER_CONSTRUCTORS = new Set(['left', 'right']);
const OPTION_CONSTRUCTORS = new Set(['some']);

// fp-ts builds these values synchronously as plain tagged objects, never thenables. Without the
// package installed their calls read as `any`, which is otherwise treated as a possible thenable.
const RESULT_CONSTRUCTORS = new Map([
  ['fp-ts/Either', EITHER_CONSTRUCTORS],
  ['fp-ts/lib/Either', EITHER_CONSTRUCTORS],
  ['fp-ts/Option', OPTION_CONSTRUCTORS],
  ['fp-ts/lib/Option', OPTION_CONSTRUCTORS],
]);

// `E.right(value)` with `import * as E from 'fp-ts/Either'`, or `right(value)` imported by name.
function isResultConstructorCall(expression: Expression, checker: CheckerAdapter): boolean {
  const call = skipParentheses(expression);
  if (!ts.isCallExpression(call)) return false;
  const callee = skipParentheses(call.expression);
  const namespaced = ts.isPropertyAccessExpression(callee);
  const binding = importedFrom(namespaced ? skipParentheses(callee.expression) : callee, checker);
  if (!binding || (binding.exported === '*') !== namespaced) return false;
  const constructor = namespaced ? callee.name.text : binding.exported;
  return constructor !== undefined && (RESULT_CONSTRUCTORS.get(binding.module)?.has(constructor) ?? false);
}

export { isResultConstructorCall };
