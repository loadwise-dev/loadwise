// Constants and helpers shared by the frontend performance rule modules: where a name comes from
// (its import, or the lib.dom declaration behind it) and the AST walks the rules use.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

const REACT_MODULES = ['react', 'preact', 'preact/hooks', 'preact/compat'];
const VUE_MODULES = ['vue', '@vue/runtime-core'];
const ANGULAR_MODULES = ['@angular/core'];
// Nuxt re-exports Vue's API from its virtual modules, and declares the auto-imported names as globals typed
// `typeof import('vue')['onMounted']` in its generated declarations.
const NUXT_VUE_MODULES = [...VUE_MODULES, '#imports', '#app'];
const NUXT_AUTO_IMPORTS_FILE = /[\\/]\.nuxt[\\/](?:types[\\/])?imports\.d\.ts$/;
const NUXT_VUE_GLOBAL_TYPE =
  /^typeof\s+import\(\s*['"](?:vue|@vue\/runtime-core)['"]\s*\)\s*\[\s*['"]([\w$]+)['"]\s*\]$/;

const REACT_EFFECTS = new Set(['useEffect', 'useLayoutEffect']);
const DOM_LIB_FILE = /[\\/]lib\.(?:dom|webworker)(?:\.[a-z]+)*\.d\.ts$/;

function calleeName(call: CallExpression): string | undefined {
  const expression = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(expression)) return expression.text;
  if (ts.isPropertyAccessExpression(expression)) return expression.name.text;
}

// `useState` in `const { useState } = React`, where `React` is a whole-module import binding.
function destructuredImportBinding(identifier: Node, checker: CheckerAdapter) {
  const element = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!element || !ts.isBindingElement(element) || element.dotDotDotToken || element.initializer) return;
  if (!ts.isObjectBindingPattern(element.parent)) return;
  const variable = element.parent.parent;
  if (!ts.isVariableDeclaration(variable) || !variable.initializer) return;
  const blockScope = variable.parent.flags & ts.NodeFlags.BlockScoped;
  if (blockScope !== ts.NodeFlags.Const) return;
  const owner = importedFrom(ts.skipOuterExpressions(variable.initializer), checker);
  if (owner?.exported !== '*' && owner?.exported !== 'default') return;
  const member = element.propertyName ?? element.name;
  if (ts.isIdentifier(member) || ts.isStringLiteral(member)) return { module: owner.module, exported: member.text };
}

// The export name `expression` refers to when it is imported from one of `modules`: `useEffect`,
// `React.useEffect`, `const { useEffect } = React`.
function importedName(expression: Expression, checker: CheckerAdapter, modules: readonly string[]): string | undefined {
  const target = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(target)) {
    const binding = importedFrom(target, checker) ?? destructuredImportBinding(target, checker);
    return binding && modules.includes(binding.module) ? binding.exported : undefined;
  }
  if (!ts.isPropertyAccessExpression(target)) return;
  const binding = importedFrom(target.expression, checker);
  const isWholeModule = binding && (binding.exported === '*' || binding.exported === 'default');
  return isWholeModule && modules.includes(binding.module) ? target.name.text : undefined;
}

function declaredInDomLibrary(symbol: SymbolAdapter | undefined): boolean {
  return Boolean(
    symbol?.declarations?.some((declaration: Node) => DOM_LIB_FILE.test(declaration.getSourceFile().fileName)),
  );
}

function domSymbolOf(node: Node, checker: CheckerAdapter) {
  return checker.getSymbolAtLocation(ts.isPropertyAccessExpression(node) ? node.name : node);
}

function hasName(node: Node): node is Node & { name: Node } {
  return 'name' in node && Boolean(node.name);
}

function ownerNameOf(symbol: SymbolAdapter | undefined): string | undefined {
  const owner = symbol?.declarations?.[0]?.parent;
  if (!owner || !hasName(owner)) return undefined;
  return ts.isIdentifier(owner.name) ? owner.name.text : undefined;
}

// `setInterval`, `window.setInterval`, `new WebSocket(...)`: the callee is the browser's own
// declaration.
function isBrowserGlobal(callee: Expression, checker: CheckerAdapter) {
  return declaredInDomLibrary(domSymbolOf(ts.skipOuterExpressions(callee), checker));
}

// `window`, `document`, `document.body`: targets that outlive any component.
function isGlobalEventTarget(expression: Expression, checker: CheckerAdapter) {
  let current = ts.skipOuterExpressions(expression);
  while (ts.isPropertyAccessExpression(current)) current = ts.skipOuterExpressions(current.expression);
  return ts.isIdentifier(current) && declaredInDomLibrary(checker.getSymbolAtLocation(current));
}

function isArrayValue(expression: Node, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(expression));
  const name = type.getSymbol()?.name;
  return name === 'Array' || name === 'ReadonlyArray';
}

function walkSkippingFunctions(root: Node, visit: (node: Node) => void): void {
  (function walk(node: Node): void {
    if (node !== root && ts.isFunctionLike(node)) return;
    visit(node);
    ts.forEachChild(node, walk);
  })(root);
}

function walkAll(root: Node, visit: (node: Node) => void): void {
  (function walk(node: Node): void {
    visit(node);
    ts.forEachChild(node, walk);
  })(root);
}

function effectCallback(call: CallExpression, checker: CheckerAdapter) {
  const callback = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  const isFunction = callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback));
  if (!isFunction || !ts.isBlock(callback.body)) return;
  const hook = importedName(call.expression, checker, REACT_MODULES);
  if (!hook || !REACT_EFFECTS.has(hook)) return;
  return { hook, body: callback.body };
}

// An unimported name resolves to the global Nuxt generated for it.
function isNuxtAutoImport(expression: Expression, checker: CheckerAdapter, exportName: string): boolean {
  const target = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(target)) return false;
  const declarations = checker.getSymbolAtLocation(target)?.declarations ?? [];
  return declarations.some((declaration: Node) => {
    if (!ts.isVariableDeclaration(declaration) || !declaration.type) return false;
    if (!NUXT_AUTO_IMPORTS_FILE.test(declaration.getSourceFile().fileName)) return false;
    return NUXT_VUE_GLOBAL_TYPE.exec(declaration.type.getText())?.[1] === exportName;
  });
}

function isVueImport(expression: Expression, checker: CheckerAdapter, exportName: string): boolean {
  return (
    importedName(expression, checker, NUXT_VUE_MODULES) === exportName ||
    isNuxtAutoImport(expression, checker, exportName)
  );
}

export {
  ANGULAR_MODULES,
  REACT_EFFECTS,
  REACT_MODULES,
  VUE_MODULES,
  calleeName,
  declaredInDomLibrary,
  destructuredImportBinding,
  domSymbolOf,
  effectCallback,
  importedName,
  isArrayValue,
  isBrowserGlobal,
  isGlobalEventTarget,
  isVueImport,
  ownerNameOf,
  walkAll,
  walkSkippingFunctions,
};
