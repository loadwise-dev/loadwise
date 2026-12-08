// svelte-load-fetch-waterfall: a SvelteKit `load` function awaits one GET before starting another with an
// independent URL, so every navigation to the route pays both round trips in a row.
import { ts } from '../../engine/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type { Block, Declaration, Expression, FunctionLikeDeclaration, SourceFile } from 'typescript';
import { checkSequentialFetches } from '../next-fetch-waterfall.js';
import { packageDependsOn } from './component-pages.js';
import { packagePath, topLevelFunction } from './next-routes.js';

const LOAD_FILE = /^src\/routes\/(?:.*\/)?\+(?:page|layout)(?:\.server)?\.[cm]?[jt]s$/i;

// The event's `fetch`: destructured from the first parameter (`{ fetch }`) or read as `event.fetch`. A server
// `load` may also call the global `fetch`.
function isLoadFetch(callee: Expression, load: FunctionLikeDeclaration, checker: CheckerAdapter): boolean {
  if (isUnshadowedGlobal(callee, 'fetch', checker)) return true;
  const event = load.parameters[0];
  if (!event) return false;
  if (ts.isIdentifier(callee) && callee.text === 'fetch') {
    const declaration = checker.getSymbolAtLocation(callee)?.declarations?.[0];
    return declaration !== undefined && ts.isBindingElement(declaration) && declaration.parent.parent === event;
  }
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'fetch') return false;
  const receiver = unwrapExpression(callee.expression);
  return ts.isIdentifier(receiver) && checker.getSymbolAtLocation(receiver)?.declarations?.[0] === event;
}

function isExported(node: Declaration): boolean {
  return (ts.getCombinedModifierFlags(node) & ts.ModifierFlags.Export) !== 0;
}

// SvelteKit calls only the module's exported `load`; a top-level helper of the same name never runs as one.
function exportsLoad(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some((statement) => {
    if (ts.isFunctionDeclaration(statement)) return statement.name?.text === 'load' && isExported(statement);
    if (ts.isVariableStatement(statement))
      return statement.declarationList.declarations.some(
        (declaration) =>
          ts.isIdentifier(declaration.name) && declaration.name.text === 'load' && isExported(declaration),
      );
    return (
      ts.isExportDeclaration(statement) &&
      !statement.moduleSpecifier &&
      statement.exportClause !== undefined &&
      ts.isNamedExports(statement.exportClause) &&
      statement.exportClause.elements.some((element) => element.name.text === 'load' && !element.propertyName)
    );
  });
}

function checkSvelteLoadWaterfall(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  if (!LOAD_FILE.test(packagePath(sourceFile.fileName)) || !packageDependsOn(sourceFile.fileName, '@sveltejs/kit'))
    return;
  const load = exportsLoad(sourceFile) ? topLevelFunction(sourceFile, 'load') : undefined;
  if (!load?.body || !ts.isBlock(load.body)) return;
  const body: Block = load.body;
  checkSequentialFetches('This `load` function', body, context, {
    ruleId: 'svelte-load-fetch-waterfall',
    isFetch: (callee) => isLoadFetch(callee, load, context.checker),
    rootRelative: true,
  });
}

export { checkSvelteLoadWaterfall };
