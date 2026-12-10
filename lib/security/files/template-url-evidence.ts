// Component-level script evidence for template URL binding analysis: SvelteKit `$app/*` imports
// (respecting module vs. instance script shadowing) and Vue `useRoute()` bindings.
import ts from 'typescript';
import { templateDocument } from '../../accessibility/template-elements.js';
import type { MarkupAttribute, TemplateObservers } from '../../accessibility/markup.js';

const sveltePathExports = new Set(['asset', 'assets', 'base', 'resolve', 'resolveRoute']);
const vueRouteDeclaration = /\b(?:const|let|var)\s+([$A-Z_a-z][$\w]*)\s*=\s*useRoute\s*\(\s*\)/g;

interface ComponentEvidence {
  isSvelte: boolean;
  routeNames: ReadonlySet<string>;
  pathHelpers: ReadonlySet<string>;
  svelteAssetNames: ReadonlySet<string>;
  sveltePageNames: ReadonlySet<string>;
  svelteBaseNames: ReadonlySet<string>;
}

// One `<script>` block of a Svelte component, before the TypeScript parse that reads its imports and declarations.
interface SvelteScriptBlock {
  isModule: boolean;
  body: string;
}

// Records the Svelte script blocks a template parse visits, so a caller that already parses the markup can hand the
// evidence pass its blocks instead of tokenizing the file a second time.
function svelteScriptObserver(blocks: SvelteScriptBlock[]): NonNullable<TemplateObservers['script']> {
  return (body: string, attributes: readonly MarkupAttribute[]) => {
    if (attributes.some(({ name }) => name === 'src')) return;
    const isModule =
      attributes.some(({ name }) => name === 'module') ||
      attributes.some(
        ({ name, value }) => name === 'context' && value.kind === 'static' && value.text.trim() === 'module',
      );
    blocks.push({ isModule, body });
  };
}

function collectBindingNames(binding: ts.BindingName, names: Set<string>): void {
  if (ts.isIdentifier(binding)) {
    names.add(binding.text);
    return;
  }
  for (const element of binding.elements) {
    if (!ts.isOmittedExpression(element)) collectBindingNames(element.name, names);
  }
}

function addImportDeclaredNames(clause: ts.ImportClause, names: Set<string>): void {
  if (clause.isTypeOnly) return;
  if (clause.name) names.add(clause.name.text);
  const bindings = clause.namedBindings;
  if (!bindings) return;
  if (ts.isNamespaceImport(bindings)) {
    names.add(bindings.name.text);
    return;
  }
  for (const binding of bindings.elements) {
    if (!binding.isTypeOnly) names.add(binding.name.text);
  }
}

function scriptDeclaredNames(source: ts.SourceFile): Set<string> {
  const names = new Set<string>();
  for (const statement of source.statements) {
    if (ts.isVariableStatement(statement)) {
      for (const decl of statement.declarationList.declarations) collectBindingNames(decl.name, names);
    } else if (
      (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement) || ts.isEnumDeclaration(statement)) &&
      statement.name
    ) {
      names.add(statement.name.text);
    } else if (ts.isImportDeclaration(statement) && statement.importClause) {
      addImportDeclaredNames(statement.importClause, names);
    }
  }
  return names;
}

function* sourceNamedImports(source: ts.SourceFile) {
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const { importClause, moduleSpecifier } = statement;
    const bindings = importClause?.namedBindings;
    if (importClause?.isTypeOnly || !bindings || !ts.isNamedImports(bindings)) continue;
    for (const binding of bindings.elements) {
      if (!binding.isTypeOnly) {
        yield {
          module: moduleSpecifier.text,
          exported: (binding.propertyName ?? binding.name).text,
          local: binding.name.text,
        };
      }
    }
  }
}

function svelteScriptBlocks(
  file: string,
  text: string,
  collected?: readonly SvelteScriptBlock[],
): { isModule: boolean; source: ts.SourceFile }[] {
  if (!text.includes('$app/')) return [];
  const blocks = collected ?? collectSvelteScriptBlocks(file, text);
  const moduleBlocks = blocks.filter((block) => block.isModule);
  const instanceBlocks = blocks.filter((block) => !block.isModule);
  return [...moduleBlocks, ...instanceBlocks].map((block, index) => ({
    isModule: block.isModule,
    source: ts.createSourceFile(`${file}.${index}.ts`, block.body, ts.ScriptTarget.Latest),
  }));
}

// Standalone fallback when the caller did not collect the blocks while parsing the markup.
function collectSvelteScriptBlocks(file: string, text: string): SvelteScriptBlock[] {
  const blocks: SvelteScriptBlock[] = [];
  try {
    templateDocument(file, text, 'svelte', { observers: { script: svelteScriptObserver(blocks) } });
  } catch {
    // Template URL findings can still be contextual when a component's script cannot be parsed.
  }
  return blocks;
}

function componentEvidence(file: string, text: string, scriptBlocks?: readonly SvelteScriptBlock[]): ComponentEvidence {
  const isSvelte = file.toLowerCase().endsWith('.svelte');
  const pathHelpers = new Set<string>();
  const svelteAssetNames = new Set<string>();
  const sveltePageNames = new Set<string>();
  const svelteBaseNames = new Set<string>();
  for (const { isModule, source } of isSvelte ? svelteScriptBlocks(file, text, scriptBlocks) : []) {
    if (!isModule) {
      for (const name of scriptDeclaredNames(source)) {
        pathHelpers.delete(name);
        svelteAssetNames.delete(name);
        svelteBaseNames.delete(name);
        sveltePageNames.delete(name);
        sveltePageNames.delete(`$${name}`);
      }
    }
    for (const { module, exported, local } of sourceNamedImports(source)) {
      if (module === '$app/paths' && sveltePathExports.has(exported)) pathHelpers.add(local);
      if (module === '$app/paths' && exported === 'asset') svelteAssetNames.add(local);
      if (module === '$app/paths' && (exported === 'base' || exported === 'assets')) svelteBaseNames.add(local);
      if (exported === 'page' && module === '$app/state') sveltePageNames.add(local);
      if (exported === 'page' && module === '$app/stores') sveltePageNames.add(`$${local}`);
    }
  }
  return {
    isSvelte,
    routeNames: isSvelte ? new Set() : new Set(Array.from(text.matchAll(vueRouteDeclaration), (match) => match[1])),
    pathHelpers,
    svelteAssetNames,
    sveltePageNames,
    svelteBaseNames,
  };
}

export { componentEvidence, svelteScriptObserver, type ComponentEvidence, type SvelteScriptBlock };
