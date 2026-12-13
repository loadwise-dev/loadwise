// Nuxt auto-imports its composables (`useFetch`, `onMounted`, `ref`) and declares `$fetch` globally. The declarations
// live in the generated `.nuxt` folder, which is usually not checked in, so in a Nuxt project an unresolved name is
// read as Nuxt's own. A name the project declares or imports from another package is not.
import { ts } from '../../../shared/analysis/compiler.js';
import type { CheckerAdapter } from '../../../shared/types.js';
import type { Node } from 'typescript';
import { importedName } from '../frontend-helpers.js';

const NUXT_MODULES = ['#imports', '#app', 'nuxt/app'];

/** Whether `expression` is Nuxt's `name`: imported from Nuxt, or a global only declaration files declare. */
function isNuxtGlobal(expression: Node, checker: CheckerAdapter, name: string): boolean {
  const target = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(target)) return false;
  if (importedName(target, checker, NUXT_MODULES) === name) return true;
  if (target.text !== name) return false;
  const declarations = checker.getSymbolAtLocation(target)?.declarations ?? [];
  return declarations.every((declaration: Node) => declaration.getSourceFile().isDeclarationFile);
}

export { isNuxtGlobal, NUXT_MODULES };
