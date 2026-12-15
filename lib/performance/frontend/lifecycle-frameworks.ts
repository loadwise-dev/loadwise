// Where Svelte, Solid, Lit and React Native lifecycle code comes from: the modules, the hooks that start
// per-component work and the hooks that tear it down. Every hook is resolved through its import.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import { importedName, isBrowserGlobal } from './frontend-helpers.js';
import { importsModule } from '../request/request-heavy-work.js';
import type { CallExpression, ClassLikeDeclaration, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

type MountFramework = 'svelte' | 'solid';

const SVELTE_MODULES = ['svelte'];
const SOLID_MODULES = ['solid-js'];
const LIT_MODULES = ['lit', 'lit-element', '@lit/reactive-element'];
const REACT_NATIVE_MODULE = 'react-native';

const SVELTE_MOUNT_HOOKS = new Set(['onMount']);
const SOLID_MOUNT_HOOKS = new Set(['onMount', 'createEffect', 'createRenderEffect']);
const SVELTE_UNMOUNT_HOOKS = new Set(['onDestroy']);
const SOLID_UNMOUNT_HOOKS = new Set(['onCleanup']);
const LIT_BASE_CLASSES = new Set(['LitElement', 'ReactiveElement']);
// Lit runs these once per attach to the document; disconnectedCallback is their teardown.
const LIT_SETUP_METHODS = new Set(['connectedCallback', 'firstUpdated']);
// Svelte 5 runes are compiler globals that exist in component scripts and rune modules.
const SVELTE_RUNE_MODULE = /\.svelte(?:\.loadwise-script)?\.[cm]?[jt]sx?$/i;
const SVELTE_EFFECT_RUNES = new Set(['$effect', '$effect.pre']);

// A global from a declaration file that no import or local function shadows.
function isAmbientGlobal(callee: Expression, checker: CheckerAdapter): boolean {
  const target = ts.skipOuterExpressions(callee);
  if (!ts.isIdentifier(target) || importedFrom(target, checker)) return false;
  const declarations = checker.getSymbolAtLocation(target)?.declarations ?? [];
  return declarations.length > 0 && declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

// React Native declares its own timer globals instead of lib.dom, so `setInterval` there resolves to
// an ambient declaration rather than the browser's.
function isTimerGlobal(callee: Expression, checker: CheckerAdapter): boolean {
  if (isBrowserGlobal(callee, checker)) return true;
  return importsModule(callee.getSourceFile(), REACT_NATIVE_MODULE) && isAmbientGlobal(callee, checker);
}

// `onMount(...)` from svelte, `onMount`/`createEffect`/`createRenderEffect` from solid-js.
function frameworkMountHook(
  call: CallExpression,
  checker: CheckerAdapter,
): { framework: MountFramework; hook: string } | undefined {
  const svelteHook = importedName(call.expression, checker, SVELTE_MODULES);
  if (svelteHook && SVELTE_MOUNT_HOOKS.has(svelteHook)) return { framework: 'svelte', hook: svelteHook };
  const solidHook = importedName(call.expression, checker, SOLID_MODULES);
  if (solidHook && SOLID_MOUNT_HOOKS.has(solidHook)) return { framework: 'solid', hook: solidHook };
}

function isFrameworkUnmountHook(call: CallExpression, checker: CheckerAdapter): boolean {
  const svelteHook = importedName(call.expression, checker, SVELTE_MODULES);
  if (svelteHook && SVELTE_UNMOUNT_HOOKS.has(svelteHook)) return true;
  const solidHook = importedName(call.expression, checker, SOLID_MODULES);
  return solidHook !== undefined && SOLID_UNMOUNT_HOOKS.has(solidHook);
}

// `$effect(() => ...)` or `$effect.pre(() => ...)` in a Svelte rune module.
function svelteEffectRune(call: CallExpression, checker: CheckerAdapter): string | undefined {
  if (!SVELTE_RUNE_MODULE.test(call.getSourceFile().fileName)) return;
  const callee = ts.skipOuterExpressions(call.expression);
  const rune = ts.isPropertyAccessExpression(callee) ? callee.expression : callee;
  const name = callee.getText();
  // An imported `$effect` is some other package's function, not the compiler rune.
  if (!SVELTE_EFFECT_RUNES.has(name) || !ts.isIdentifier(rune) || importedFrom(rune, checker)) return;
  const declarations = checker.getSymbolAtLocation(rune)?.declarations ?? [];
  // Unresolved when the project has no svelte types, ambient when it does; a local function is not the rune.
  return declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile) ? name : undefined;
}

// `class Panel extends LitElement`: a mixin or a base class from elsewhere is not proven to be Lit.
function isLitElementClass(classNode: ClassLikeDeclaration, checker: CheckerAdapter): boolean {
  const heritage = classNode.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword);
  const base = heritage?.types[0]?.expression;
  const name = base && importedName(base, checker, LIT_MODULES);
  return name !== undefined && LIT_BASE_CLASSES.has(name);
}

export {
  LIT_SETUP_METHODS,
  frameworkMountHook,
  isFrameworkUnmountHook,
  isLitElementClass,
  isTimerGlobal,
  svelteEffectRune,
  type MountFramework,
};
