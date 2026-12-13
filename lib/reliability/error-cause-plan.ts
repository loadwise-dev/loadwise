import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal, staticPropertyName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, Finding, TextEdit } from '../shared/types.js';

export const errorCausePlan = Symbol('errorCausePlan');

export interface CauseFinding extends Finding {
  [errorCausePlan]?: { source: string; edit: TextEdit };
}

export function planErrorCause(thrown: Expression, caughtName: string, checker: CheckerAdapter): TextEdit | undefined {
  const formed = unwrapExpression(thrown);
  if (!ts.isCallExpression(formed) && !ts.isNewExpression(formed)) return;
  const constructor = unwrapExpression(formed.expression);
  if (!isUnshadowedGlobal(constructor, 'Error', checker)) return;
  const args = formed.arguments;
  if (!args || args.length < 1 || args.length > 2 || args.some(ts.isSpreadElement)) return;
  if (args.length === 1) {
    const end = args[0].end;
    return { start: end, end, text: `, { cause: ${caughtName} }` };
  }
  const options = unwrapExpression(args[1]);
  if (!ts.isObjectLiteralExpression(options)) return;
  for (const property of options.properties) {
    const key = staticPropertyName(property.name);
    if (!key || key === 'cause' || key === '__proto__') return;
  }
  const start = options.getStart() + 1;
  const suffix = options.properties.length ? ',' : options.getText()[1] === '}' ? ' ' : '';
  return { start, end: start, text: ` cause: ${caughtName}${suffix}` };
}
