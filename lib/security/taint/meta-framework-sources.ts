// SvelteKit and Nuxt/h3 entry points, recognised from file conventions and how handlers are exported
// or registered. The request containers they read stay in sources.ts.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import type { CallExpression, Expression, Identifier, Node, SignatureDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// The local binding an export-list entry names: the specifier's own symbol is an alias.
function exportedLocal(reference: Node, checker: CheckerAdapter) {
  const symbol = checker.getSymbolAtLocation(reference);
  return symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
}

// The name and declaration of `function name() {}` or `const name = () => {}`.
function localBinding(fn: SignatureDeclaration): { name: Identifier; declaration: Node } | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name && { name: fn.name, declaration: fn };
  const declaration = fn.parent;
  if (ts.isVariableDeclaration(declaration) && declaration.initializer === fn && ts.isIdentifier(declaration.name))
    return { name: declaration.name, declaration };
}

// Names under which `export { local }` or `export { local as name }` publishes the declaration.
function listedExportNames(name: Identifier, declaration: Node, checker: CheckerAdapter): string[] {
  const names: string[] = [];
  for (const statement of name.getSourceFile().statements) {
    if (!ts.isExportDeclaration(statement) || statement.moduleSpecifier || statement.isTypeOnly) continue;
    const clause = statement.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const element of clause.elements) {
      if (element.isTypeOnly) continue;
      const local = element.propertyName ?? element.name;
      if (
        ts.isIdentifier(local) &&
        local.text === name.text &&
        exportedLocal(local, checker)?.valueDeclaration === declaration
      )
        names.push(element.name.text);
    }
  }
  return names;
}

// Every identifier of the file that refers to the binding, other than its own name.
function someReference(binding: { name: Identifier; declaration: Node }, matches: (reference: Identifier) => boolean) {
  const visit = (node: Node): boolean =>
    (ts.isIdentifier(node) && node !== binding.name && node.text === binding.name.text && matches(node)) ||
    !!ts.forEachChild(node, visit);
  return visit(binding.name.getSourceFile());
}

// SvelteKit server modules: `+server` exports verb handlers, `+page.server` and `+layout.server`
// export `load`, and `+page.server` exports form `actions`. A universal `+page.ts` or `+layout.ts`
// `load` is also bundled for the browser, so it is reported apart: only rules whose sink it can
// reach on the server during the first render read it.
const svelteKitFile = /(?:^|[/\\])\+(server|page\.server|layout\.server|page|layout)\.[cm]?[jt]s$/;
const svelteKitEndpointNames = new Set(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS', 'fallback']);

// Whether the object literal is the module's `actions` export, possibly with `satisfies Actions`.
function isActionsObject(literal: Node, checker: CheckerAdapter): boolean {
  if (!ts.isObjectLiteralExpression(literal)) return false;
  let value: Node = literal;
  while (
    ts.isSatisfiesExpression(value.parent) ||
    ts.isAsExpression(value.parent) ||
    ts.isParenthesizedExpression(value.parent)
  )
    value = value.parent;
  const declaration = value.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== value) return false;
  if (!ts.isIdentifier(declaration.name)) return false;
  if (declaration.name.text === 'actions' && ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export)
    return true;
  return listedExportNames(declaration.name, declaration, checker).includes('actions');
}

// Follow a named handler through expression wrappers without changing the referenced binding.
function wrappedReference(reference: Identifier): Node {
  let value: Node = reference;
  while (value.parent && ts.skipOuterExpressions(value.parent) === reference) value = value.parent;
  return value;
}

// An entry of the `actions` export: written inline, or a function declared apart and named there
// (`{ default: save }` or `{ save }`).
function isSvelteKitAction(fn: SignatureDeclaration, checker: CheckerAdapter): boolean {
  const member = ts.isMethodDeclaration(fn) ? fn : fn.parent;
  if (ts.isMethodDeclaration(member) || (ts.isPropertyAssignment(member) && member.initializer === fn))
    return isActionsObject(member.parent, checker);
  const binding = localBinding(fn);
  return (
    !!binding &&
    someReference(binding, (reference) => {
      const value = wrappedReference(reference);
      const parent = value.parent;
      const shorthand = ts.isShorthandPropertyAssignment(parent);
      if (!shorthand && !(ts.isPropertyAssignment(parent) && parent.initializer === value)) return false;
      const symbol = shorthand
        ? checker.getShorthandAssignmentValueSymbol(parent)
        : checker.getSymbolAtLocation(reference);
      return symbol?.valueDeclaration === binding.declaration && isActionsObject(parent.parent, checker);
    })
  );
}

// `'server'` for a handler of a SvelteKit server module, `'universal'` for the `load` of a universal
// page or layout module, or undefined. `exported` is the name an `export` modifier gives it; an
// export list (`export { handler as GET }`) counts too.
function svelteKitHandler(
  fn: SignatureDeclaration,
  exported: string | undefined,
  checker: CheckerAdapter,
): 'server' | 'universal' | undefined {
  const module = svelteKitFile.exec(fn.getSourceFile().fileName)?.[1];
  if (!module) return;
  const binding = exported === undefined ? localBinding(fn) : undefined;
  const names = binding ? listedExportNames(binding.name, binding.declaration, checker) : [exported];
  if (module === 'page' || module === 'layout') return names.includes('load') ? 'universal' : undefined;
  if (module === 'server') return names.some((name) => name && svelteKitEndpointNames.has(name)) ? 'server' : undefined;
  if (names.includes('load')) return 'server';
  return module === 'page.server' && isSvelteKitAction(fn, checker) ? 'server' : undefined;
}

const nuxtServerFile = /(?:^|[/\\])server[/\\](?:api|routes|middleware)[/\\]/;
const eventHandlerFactories = new Set(['defineEventHandler', 'eventHandler', 'defineCachedEventHandler']);
const h3Modules = new Set(['h3', 'nitropack']);

// Nuxt and Nitro auto-import h3 helpers, so the name has no import (or comes from `#imports`). The
// name must not be declared in the project's own code, the file must be a Nitro server route or
// middleware, and the call must sit inside an event handler.
function isNuxtAutoImport(identifier: Identifier, module: string | undefined, checker: CheckerAdapter): boolean {
  if (module !== undefined && module !== '#imports') return false;
  if (!nuxtServerFile.test(identifier.getSourceFile().fileName)) return false;
  if (module === undefined && hasProjectDeclaration(identifier, checker)) return false;
  return insideEventHandler(identifier, checker);
}

const generatedTypesDirectory = /(?:^|[/\\])\.(?:nuxt|nitro)[/\\]/;

// Nuxt and Nitro generate the auto-import globals into `.d.ts` files under `.nuxt/` or `.nitro/`;
// any other declaration, including a project's own ambient one, is not h3's helper.
function hasProjectDeclaration(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declarations = checker.getSymbolAtLocation(identifier)?.declarations ?? [];
  return declarations.some((declaration) => {
    const file = declaration.getSourceFile();
    return !file.isDeclarationFile || !generatedTypesDirectory.test(file.fileName);
  });
}

// `defineEventHandler(...)` auto-imported, or imported from h3 under any local name.
function isEventHandlerFactory(callee: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(callee)) return false;
  const binding = importedFrom(callee, checker);
  if (binding)
    return (
      [...h3Modules, '#imports'].includes(binding.module) && eventHandlerFactories.has(binding.exported ?? callee.text)
    );
  return eventHandlerFactories.has(callee.text) && !hasProjectDeclaration(callee, checker);
}

function isEventHandlerCall(call: Node, checker: CheckerAdapter): call is CallExpression {
  return ts.isCallExpression(call) && isEventHandlerFactory(ts.skipOuterExpressions(call.expression), checker);
}

// A handler declared apart and passed by name: `export default defineEventHandler(handler)`.
function isPassedToEventHandler(fn: SignatureDeclaration, checker: CheckerAdapter): boolean {
  const binding = localBinding(fn);
  return (
    !!binding &&
    someReference(binding, (reference) => {
      const argument = wrappedReference(reference);
      const call = argument.parent;
      return (
        isEventHandlerCall(call, checker) &&
        call.arguments.some((item) => item === argument) &&
        checker.getSymbolAtLocation(reference)?.valueDeclaration === binding.declaration
      );
    })
  );
}

function insideEventHandler(node: Node, checker: CheckerAdapter): boolean {
  for (let current = node.parent; current; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    const call = current.parent;
    if (isEventHandlerCall(call, checker) && call.arguments.some((argument) => argument === current)) return true;
    if (isPassedToEventHandler(current, checker)) return true;
  }
  return false;
}

// The h3 helper a call invokes: imported from `h3` or `nitropack` (by name or through a namespace
// import such as `h3.getQuery`), or auto-imported by Nuxt.
function h3Helper(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    const namespace = importedFrom(ts.skipOuterExpressions(callee.expression), checker);
    return namespace?.exported === '*' && h3Modules.has(namespace.module) ? callee.name.text : undefined;
  }
  if (!ts.isIdentifier(callee)) return;
  const binding = importedFrom(callee, checker);
  const explicit = binding !== undefined && h3Modules.has(binding.module);
  if (!explicit && !isNuxtAutoImport(callee, binding?.module, checker)) return;
  return binding?.exported ?? callee.text;
}

export { exportedLocal, h3Helper, svelteKitHandler };
