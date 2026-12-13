// ky requests: `ky(url, options)` and `ky.get(url, options)` through the default export. Instances from
// `ky.create()`/`ky.extend()` are left out because their defaults are set elsewhere.
import { ts } from '../../shared/analysis/compiler.js';
import { resolveImportedBinding, staticMemberName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const kyExports = new Set(['default', '*']);
const kyMethods = new Set(['get', 'post', 'put', 'patch', 'head', 'delete']);

export function isKyCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  const isMethod = ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee);
  if (isMethod && !kyMethods.has(staticMemberName(callee) ?? '')) return false;
  const binding = resolveImportedBinding(isMethod ? unwrapExpression(callee.expression) : callee, checker);
  return binding?.module === 'ky' && kyExports.has(binding.exported ?? '');
}
