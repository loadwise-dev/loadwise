// svelte-load-fetch-waterfall: a SvelteKit `load` function awaits one GET before starting another with an
// independent URL, so every navigation to the route pays both round trips in a row.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { ts, withSyntax } from '../../engine/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../../shared/types.js';
import type { Block, Declaration, Expression, FunctionLikeDeclaration, SourceFile } from 'typescript';
import { checkSequentialFetches } from '../next-fetch-waterfall.js';
import { packageDependsOn, readText } from './component-pages.js';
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
function exportedLoadName(sourceFile: SourceFile, includeReexports = false): string | undefined {
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name?.text === 'load' && isExported(statement)) return 'load';
    if (
      ts.isVariableStatement(statement) &&
      statement.declarationList.declarations.some(
        (declaration) =>
          ts.isIdentifier(declaration.name) && declaration.name.text === 'load' && isExported(declaration),
      )
    )
      return 'load';
    if (
      ts.isExportDeclaration(statement) &&
      !statement.isTypeOnly &&
      (includeReexports || !statement.moduleSpecifier) &&
      statement.exportClause !== undefined &&
      ts.isNamedExports(statement.exportClause)
    ) {
      const exported = statement.exportClause.elements.find(
        (element) => element.name.text === 'load' && !element.isTypeOnly,
      );
      if (exported) return (exported.propertyName ?? exported.name).text;
    }
  }
}

function resolveReexportSource(fromFile: string, specifier: string, program: ProgramAdapter): SourceFile | undefined {
  if (!specifier.startsWith('.')) return;
  const base = path.resolve(path.dirname(fromFile), specifier);
  const candidates = [
    base,
    ...['.ts', '.mts', '.js', '.mjs', '/index.ts', '/index.js'].map((suffix) => `${base}${suffix}`),
  ];
  const target = candidates.find((candidate) => fs.existsSync(candidate) && fs.statSync(candidate).isFile());
  if (!target) return;
  const targetKey = process.platform === 'win32' ? target.toLowerCase() : target;
  const sourceFiles = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const programMatch = sourceFiles.find((file) => {
    const resolved = path.resolve(file.fileName);
    return (process.platform === 'win32' ? resolved.toLowerCase() : resolved) === targetKey;
  });
  if (programMatch) return programMatch;
  const text = readText(target);
  if (text === undefined) return;
  return withSyntax(bundled, () => bundled.createSourceFile(target, text, bundled.ScriptTarget.Latest, true));
}

function exportedLoadFunction(sourceFile: SourceFile, program: ProgramAdapter): FunctionLikeDeclaration | undefined {
  const localName = exportedLoadName(sourceFile, false);
  if (localName) return topLevelFunction(sourceFile, localName);
  for (const statement of sourceFile.statements) {
    if (
      !ts.isExportDeclaration(statement) ||
      statement.isTypeOnly ||
      !statement.moduleSpecifier ||
      !ts.isStringLiteralLike(statement.moduleSpecifier) ||
      !statement.exportClause ||
      !ts.isNamedExports(statement.exportClause)
    )
      continue;
    const exported = statement.exportClause.elements.find(
      (element) => element.name.text === 'load' && !element.isTypeOnly,
    );
    if (!exported) continue;
    const target = resolveReexportSource(sourceFile.fileName, statement.moduleSpecifier.text, program);
    if (!target) continue;
    return topLevelFunction(target, (exported.propertyName ?? exported.name).text);
  }
}

function checkSvelteLoadWaterfall(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  if (!LOAD_FILE.test(packagePath(sourceFile.fileName)) || !packageDependsOn(sourceFile.fileName, '@sveltejs/kit'))
    return;
  const load = exportedLoadFunction(sourceFile, context.program);
  if (!load?.body || !ts.isBlock(load.body)) return;
  const body: Block = load.body;
  checkSequentialFetches('This `load` function', body, context, {
    ruleId: 'svelte-load-fetch-waterfall',
    isFetch: (callee) => isLoadFetch(callee, load, context.checker),
    rootRelative: true,
  });
}

export { checkSvelteLoadWaterfall, exportedLoadName };
