// Where a Solid, Angular, Vue or Svelte reactive value comes from, so the signal rules can tell a reactive read from an
// ordinary call or property access. Each source is recognised by its import, or for Svelte runes by the rune call in a
// rune-enabled file, never by name alone.
import { ts } from '../shared/analysis/compiler.js';
import { ANGULAR_MODULES, importedName, isVueImport } from '../performance/frontend/frontend-helpers.js';
import { isGlobalIdentifier } from '../shared/analysis/ast-helpers.js';
import { isAssignmentOperator } from './source-helpers.js';
import type { ArrayBindingPattern, CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

type SignalFramework = 'angular' | 'solid' | 'svelte' | 'vue';

const SOLID_MODULES = ['solid-js'];
// Svelte 5 compiles runes in components (whose script Loadwise reads as `X.svelte.loadwise-script.ts`) and in
// `.svelte.js`/`.svelte.ts` modules.
const runeFile = /\.svelte(?:\.loadwise-script)?\.[cm]?[jt]sx?$/i;
const angularSignalFactories = new Set(['signal', 'computed', 'linkedSignal', 'input', 'model']);
const vueRefFactories = new Set(['ref', 'shallowRef', 'computed', 'customRef', 'toRef']);
const vueReactiveFactories = new Set(['reactive', 'shallowReactive']);
const svelteReactiveRunes = new Set(['$state', '$state.raw', '$derived', '$derived.by']);
// Array, Map and Set methods that change the collection they are called on.
const mutatingMethods = new Set([
  'push',
  'pop',
  'shift',
  'unshift',
  'splice',
  'sort',
  'reverse',
  'fill',
  'copyWithin',
  'set',
  'add',
  'delete',
  'clear',
]);

function isRuneFile(file: string): boolean {
  return runeFile.test(file);
}

function declarationOf(node: Node, checker: CheckerAdapter): Node | undefined {
  const symbol = checker.getSymbolAtLocation(node);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

// The call a variable or class field is initialised with: `items = signal([])`, `const count = ref(0)`.
function initializerCall(declaration: Node | undefined): CallExpression | undefined {
  if (!declaration || !(ts.isVariableDeclaration(declaration) || ts.isPropertyDeclaration(declaration))) return;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  return initializer && ts.isCallExpression(initializer) ? initializer : undefined;
}

// `$state`, `$state.raw`, `$derived.by`: a rune is a global the project does not declare itself.
function runeName(callee: Expression, checker: CheckerAdapter): string | undefined {
  const target = ts.skipOuterExpressions(callee);
  const root = ts.isPropertyAccessExpression(target) ? target.expression : target;
  if (!ts.isIdentifier(root) || !root.text.startsWith('$') || !isGlobalIdentifier(root, checker)) return;
  if (ts.isIdentifier(target)) return target.text;
  return ts.isPropertyAccessExpression(target) ? `${root.text}.${target.name.text}` : undefined;
}

// The solid-js `createSignal` call a destructured name comes from, and its position: 0 is the getter, 1 the setter.
function solidSignalBinding(
  declaration: Node | undefined,
  checker: CheckerAdapter,
): { call: CallExpression; index: number; pattern: ArrayBindingPattern } | undefined {
  if (!declaration || !ts.isBindingElement(declaration) || !ts.isArrayBindingPattern(declaration.parent)) return;
  const call = initializerCall(declaration.parent.parent);
  if (!call || importedName(call.expression, checker, SOLID_MODULES) !== 'createSignal') return;
  return { call, index: declaration.parent.elements.indexOf(declaration), pattern: declaration.parent };
}

// A getter call: `count()` or `this.count()`, with no arguments.
function getterCallee(node: Node): Expression | undefined {
  if (!ts.isCallExpression(node) || node.arguments.length > 0) return;
  const callee = ts.skipOuterExpressions(node.expression);
  if (ts.isIdentifier(callee)) return callee;
  if (ts.isPropertyAccessExpression(callee) && callee.expression.kind === ts.SyntaxKind.ThisKeyword) return callee.name;
}

function isSolidRead(node: Node, checker: CheckerAdapter): boolean {
  const callee = getterCallee(node);
  if (!callee || !ts.isIdentifier(callee)) return false;
  const declaration = declarationOf(callee, checker);
  if (solidSignalBinding(declaration, checker)?.index === 0) return true;
  const call = initializerCall(declaration);
  return Boolean(call && importedName(call.expression, checker, SOLID_MODULES) === 'createMemo');
}

// The @angular/core factory behind a signal: `signal`, `computed`, `input` (also `input.required`).
function angularFactory(call: CallExpression | undefined, checker: CheckerAdapter): string | undefined {
  if (!call) return;
  const callee = ts.skipOuterExpressions(call.expression);
  const direct = importedName(callee, checker, ANGULAR_MODULES);
  if (direct) return direct;
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'required')
    return importedName(callee.expression, checker, ANGULAR_MODULES);
}

function angularSignalCall(node: Node, checker: CheckerAdapter): CallExpression | undefined {
  const callee = getterCallee(node);
  const call = callee && initializerCall(declarationOf(callee, checker));
  const factory = angularFactory(call, checker);
  return factory && angularSignalFactories.has(factory) ? call : undefined;
}

// `count.value` on a ref, or `filters.page` / `filters[key]` on a reactive object.
function isVueRead(node: Node, checker: CheckerAdapter): boolean {
  const isAccess = ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node);
  if (!isAccess || !ts.isIdentifier(node.expression)) return false;
  const call = initializerCall(declarationOf(node.expression, checker));
  if (!call) return false;
  const readsValue = ts.isPropertyAccessExpression(node) && node.name.text === 'value';
  const factories = readsValue ? [...vueRefFactories, ...vueReactiveFactories] : vueReactiveFactories;
  return [...factories].some((factory) => isVueImport(call.expression, checker, factory));
}

// A `count` variable or a `this.count` / `store.count` class field declared with a reactive rune.
function isSvelteRead(node: Node, checker: CheckerAdapter): boolean {
  let declaration: Node | undefined;
  if (ts.isPropertyAccessExpression(node)) {
    declaration = declarationOf(node.name, checker);
    if (!declaration || !ts.isPropertyDeclaration(declaration)) return false;
  } else {
    // `typeof count` in a type runs nothing.
    if (!ts.isIdentifier(node) || ts.isTypeQueryNode(node.parent) || ts.isQualifiedName(node.parent)) return false;
    declaration = declarationOf(node, checker);
    if (!declaration || !ts.isVariableDeclaration(declaration) || declaration.name === node) return false;
  }
  const call = initializerCall(declaration);
  const rune = call && runeName(call.expression, checker);
  return Boolean(rune && svelteReactiveRunes.has(rune));
}

function propertyNameText(name: Node): string | undefined {
  return ts.isIdentifier(name) || ts.isStringLiteral(name) ? name.text : undefined;
}

// A signal keeps the default reference equality unless its options may change it: options that only name the signal
// (`{ name }`, `{ debugName }`) keep it, while `equals: false`, a custom `equal`, a spread or a variable may not.
function keepsDefaultEquality(
  call: CallExpression,
  equalityKey: 'equal' | 'equals' | 'hasChanged',
  checker: CheckerAdapter,
  optionsIndex = 1,
): boolean {
  const argument = call.arguments[optionsIndex];
  if (!argument) return true;
  const options = ts.skipOuterExpressions(argument);
  if (!ts.isObjectLiteralExpression(options)) return false;
  return options.properties.every((property) => {
    const name = property.name && propertyNameText(property.name);
    if (name === undefined) return false;
    if (name !== equalityKey) return true;
    if (equalityKey !== 'equal' || !ts.isPropertyAssignment(property)) return false;
    // Angular keeps its default comparator for undefined. Solid uses an explicitly undefined comparator as-is.
    const value = ts.skipOuterExpressions(property.initializer);
    return ts.isIdentifier(value) && value.text === 'undefined' && isGlobalIdentifier(value, checker);
  });
}

// The node is written or mutated rather than read for its value: `x.value = 1`, `count++`, `items.push(x)`.
function isWrittenInPlace(target: Node): boolean {
  const parent = target.parent;
  if (ts.isBinaryExpression(parent) && parent.left === target) return isAssignmentOperator(parent.operatorToken.kind);
  if (ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent))
    return parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken;
  return ts.isDeleteExpression(parent);
}

// The node is written or mutated rather than read for its value: `x.value = 1`, `count++`, `items.push(x)`, or a
// deeper write through it such as `user.profile.name = name`.
function isWriteTarget(node: Node): boolean {
  if (isWrittenInPlace(node)) return true;
  let outermost = node;
  while (
    (ts.isPropertyAccessExpression(outermost.parent) || ts.isElementAccessExpression(outermost.parent)) &&
    outermost.parent.expression === outermost
  )
    outermost = outermost.parent;
  if (outermost === node) return false;
  if (isWrittenInPlace(outermost)) return true;
  const call = outermost.parent;
  return (
    ts.isCallExpression(call) &&
    call.expression === outermost &&
    ts.isPropertyAccessExpression(outermost) &&
    mutatingMethods.has(outermost.name.text)
  );
}

// A read the framework tracks when it happens synchronously inside an effect.
function isReactiveRead(node: Node, framework: SignalFramework, checker: CheckerAdapter): boolean {
  if (isWriteTarget(node)) return false;
  if (framework === 'solid') return isSolidRead(node, checker);
  if (framework === 'angular') return Boolean(angularSignalCall(node, checker));
  if (framework === 'vue') return isVueRead(node, checker);
  return isSvelteRead(node, checker);
}

export type { SignalFramework };
export {
  SOLID_MODULES,
  angularFactory,
  angularSignalCall,
  declarationOf,
  getterCallee,
  isReactiveRead,
  initializerCall,
  isRuneFile,
  keepsDefaultEquality,
  mutatingMethods,
  runeName,
  solidSignalBinding,
};
