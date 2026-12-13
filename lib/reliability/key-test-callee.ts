// Which callees test whether a key is present, as `'user' in req.body` does.
import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import { importedFrom } from '../security/bindings.js';
import { requiredMemberBinding } from './required-member.js';
import { constInitializer, MAX_ALIAS_DEPTH } from './source-helpers.js';
import type { Expression, Identifier } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

const keyTestFunctions = new Set(['has', 'hasIn']);
const keyTestModules = new Set(['lodash', 'lodash-es', 'underscore']);
// `lodash/has`, `lodash-es/hasIn` and `lodash.has` export the one function.
const keyTestFunctionModule = /^(?:lodash(?:-es)?\/(?:has|hasIn)(?:\.js)?|lodash\.(?:has|hasin))$/;
const isWholeModule = (exported: string | undefined) => exported === '*' || exported === 'default';

// `const has = lodashHas;` keeps the guard of the binding it names. Only immutable aliases are followed, and
// only a few hops, so a local function that happens to be called `has` still ends at itself.
function followConstAliases(identifier: Identifier, checker: CheckerAdapter): Identifier {
  let current = identifier;
  for (let hop = 0; hop < MAX_ALIAS_DEPTH; hop++) {
    const initializer = constInitializer(current, checker);
    const target = initializer && ts.skipOuterExpressions(initializer);
    if (!target || !ts.isIdentifier(target)) break;
    current = target;
  }
  return current;
}

// `_.has` from lodash or underscore, an imported lodash `has`, `Object.hasOwn` or `Reflect.has`. Any other
// function named `has` may answer something else than whether the key is there.
function isKeyTestCallee(callee: Expression, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(callee)) {
    const origin = followConstAliases(callee, checker);
    const binding = importedFrom(origin, checker) ?? requiredMemberBinding(origin, checker);
    if (!binding) return false;
    if (keyTestFunctionModule.test(binding.module)) return isWholeModule(binding.exported);
    return keyTestModules.has(binding.module) && keyTestFunctions.has(binding.exported ?? '');
  }
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const method = callee.name.text;
  if (method === 'hasOwn') return isUnshadowedGlobal(receiver, 'Object', checker);
  if (method === 'has' && isUnshadowedGlobal(receiver, 'Reflect', checker)) return true;
  const binding = importedFrom(followConstAliases(receiver, checker), checker);
  return Boolean(
    binding && isWholeModule(binding.exported) && keyTestModules.has(binding.module) && keyTestFunctions.has(method),
  );
}

export { isKeyTestCallee };
