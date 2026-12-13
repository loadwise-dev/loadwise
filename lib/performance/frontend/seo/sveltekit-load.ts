// svelte-load-fetch-waterfall: a SvelteKit `load` function awaits one GET before starting another with an
// independent URL, so every navigation to the route pays both round trips in a row.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { ts, withSyntax } from '../../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../../shared/types.js';
import type { Block, Declaration, Expression, FunctionLikeDeclaration, Node, SourceFile } from 'typescript';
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
function exportedLoadName(sourceFile: SourceFile, includeReexports = false, exportName = 'load'): string | undefined {
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name?.text === exportName && isExported(statement))
      return exportName;
    if (
      ts.isVariableStatement(statement) &&
      statement.declarationList.declarations.some(
        (declaration) =>
          ts.isIdentifier(declaration.name) && declaration.name.text === exportName && isExported(declaration),
      )
    )
      return exportName;
    if (
      ts.isExportDeclaration(statement) &&
      !statement.isTypeOnly &&
      (includeReexports || !statement.moduleSpecifier) &&
      statement.exportClause !== undefined &&
      ts.isNamedExports(statement.exportClause)
    ) {
      const exported = statement.exportClause.elements.find(
        (element) => element.name.text === exportName && !element.isTypeOnly,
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
  const target = candidates.find((candidate) => {
    try {
      return fs.statSync(candidate).isFile();
    } catch {
      return false;
    }
  });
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

function exportedLoadFunction(
  sourceFile: SourceFile,
  program: ProgramAdapter,
  exportName = 'load',
  visited = new Set<string>(),
): { fn: FunctionLikeDeclaration; anchor?: Node } | undefined {
  const key = `${path.resolve(sourceFile.fileName)}:${exportName}`;
  if (visited.has(key)) return;
  visited.add(key);
  const localName = exportedLoadName(sourceFile, false, exportName);
  if (localName) {
    const fn = topLevelFunction(sourceFile, localName);
    return fn ? { fn } : undefined;
  }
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
      (element) => element.name.text === exportName && !element.isTypeOnly,
    );
    if (!exported) continue;
    const target = resolveReexportSource(sourceFile.fileName, statement.moduleSpecifier.text, program);
    if (!target) continue;
    const resolved = exportedLoadFunction(target, program, (exported.propertyName ?? exported.name).text, visited);
    if (resolved) return { fn: resolved.fn, anchor: statement };
  }
}

function checkSvelteLoadWaterfall(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  if (!LOAD_FILE.test(packagePath(sourceFile.fileName)) || !packageDependsOn(sourceFile.fileName, '@sveltejs/kit'))
    return;
  const resolved = exportedLoadFunction(sourceFile, context.program);
  const load = resolved?.fn;
  if (!load?.body || !ts.isBlock(load.body)) return;
  const body: Block = load.body;
  const anchor = resolved?.anchor;
  const reportContext: PerformanceRuleContext =
    anchor && load.getSourceFile() !== sourceFile
      ? {
          ...context,
          report(_node, ruleId, message, contextualReason, details) {
            context.report(anchor, ruleId, message, contextualReason, details);
          },
        }
      : context;
  checkSequentialFetches('This `load` function', body, reportContext, {
    ruleId: 'svelte-load-fetch-waterfall',
    isFetch: (callee) => isLoadFetch(callee, load, context.checker),
    rootRelative: true,
  });
}

export { checkSvelteLoadWaterfall, exportedLoadName };
