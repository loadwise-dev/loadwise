// DOM and bundle-size performance rules for browser code:
// - dom-layout-thrashing
// - dom-listener-without-cleanup
// - dom-unthrottled-scroll-resize
// - frontend-barrel-heavy-import Every rule rests on the lib.dom declaration behind a name (or on
// the import it comes from), never on the name alone.
import { isFunctionWithBody } from '../analysis/call-syntax.js';
import { ts } from '../../shared/analysis/compiler.js';
import { initializerOf, objectProperty, propertyName, resolvedSymbol } from '../schema/ts-helpers.js';
import {
  ANGULAR_MODULES,
  REACT_EFFECTS,
  REACT_MODULES,
  VUE_MODULES,
  calleeName,
  declaredInDomLibrary,
  domSymbolOf,
  importedName,
  isBrowserGlobal,
  isGlobalEventTarget,
  isVueImport,
  ownerNameOf,
  walkAll,
  walkSkippingFunctions,
} from './frontend-helpers.js';
import type {
  CallExpression,
  Expression,
  ForInStatement,
  ForOfStatement,
  ForStatement,
  ImportClause,
  ImportDeclaration,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  SourceFile,
  Statement,
  WhileStatement,
  DoStatement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import { proveBarrelSubpaths } from './barrel-subpaths.js';
import { isNextServerComponentRoute } from './next-fetch-waterfall.js';
import { isMeasuredTextBinaryProbe } from './layout-binary-probe.js';
import { frameworkMountHook, svelteEffectRune } from './lifecycle-frameworks.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';

type LoopStatement = ForStatement | ForOfStatement | ForInStatement | WhileStatement | DoStatement;

/**
 * An import of a package whose root import is heavy: what to do instead, and why the finding may be
 * a false alarm.
 */
interface HeavyBarrel {
  advice: string;
  reason?: string;
}

const CLIENT_FRAMEWORK_MODULES = new Set([...REACT_MODULES, ...VUE_MODULES, ...ANGULAR_MODULES, 'svelte', 'solid-js']);

const HEAVY_CLIENT_BARRELS = new Map([
  ['lodash', "Import individual functions (e.g. `import debounce from 'lodash/debounce'`) or use `lodash-es`."],
  ['moment', 'Switch to `date-fns`, `dayjs`, or native `Intl.DateTimeFormat` to avoid shipping all locales.'],
]);

const FONTAWESOME_ICON_PACKAGE = /^@fortawesome\/[^/]+-svg-icons$/;
const FONTAWESOME_NAMESPACE_ADVICE =
  'Import icons by name; a namespace import with dynamic lookups keeps every icon in the bundle.';
const MUI_ICONS_ROOT = '@mui/icons-material';
const MUI_ICONS_ADVICE = "Use path imports (e.g. `import Delete from '@mui/icons-material/Delete'`).";
const MUI_ICONS_NAMED_REASON =
  'Dev builds and some bundler setups load every icon module behind the root import, so prefer path imports.';

const HIGH_FREQ_EVENTS = new Set(['scroll', 'resize', 'mousemove', 'wheel', 'touchmove', 'touchstart']);
const BLOCKING_TOUCH_EVENTS = new Set(['wheel', 'touchmove', 'touchstart']);
const LAYOUT_READ_PROPS = new Set([
  'offsetTop',
  'offsetLeft',
  'offsetWidth',
  'offsetHeight',
  'clientTop',
  'clientLeft',
  'clientWidth',
  'clientHeight',
  'scrollTop',
  'scrollLeft',
  'scrollWidth',
  'scrollHeight',
]);
const COMPUTED_STYLE_GEOMETRY_PROP =
  /^(?:width|height|top|left|right|bottom|transform|margin(?:Top|Right|Bottom|Left)?|padding(?:Top|Right|Bottom|Left)?|border(?:Top|Right|Bottom|Left)?Width)$/;
const LAYOUT_READ_METHODS = new Set(['getBoundingClientRect', 'getClientRects']);
const DOM_WRITE_METHODS = new Set([
  'setAttribute',
  'add',
  'remove',
  'toggle',
  'replace',
  'appendChild',
  'insertBefore',
  'removeChild',
  'append',
  'prepend',
]);
// Newer lib.dom versions declare style properties on CSSStyleProperties instead of
// CSSStyleDeclaration.
const CSS_STYLE_OWNER = /^CSSStyle(?:Declaration|Properties)$/;
const DOM_WRITE_PROPS = new Set(['className', 'innerHTML', 'textContent']);
// Location.replace navigates away and is not a DOM mutation, so methods only count on these owners.
const DOM_MUTATION_OWNERS = new Set(['Element', 'Node', 'DOMTokenList', 'ChildNode', 'ParentNode']);
const SCHEDULING_CALLS = new Set(['requestAnimationFrame', 'setTimeout', 'clearTimeout']);
const ELEMENT_ITERABLES = new Set(['Array', 'ReadonlyArray', 'NodeList', 'NodeListOf']);

const LISTENER_REASON =
  'Fine when this runs once for the lifetime of the app (bootstrap code); a leak when the function runs per component or per navigation.';
const CHEAP_HANDLER_REASON =
  'The handler measures no layout, so it may be cheap enough to run on every event; dismiss it if it is.';
const UNKNOWN_HANDLER_REASON = 'The handler body is not visible here, so its cost could not be judged.';
const LODASH_NAMED_REASON =
  'A build-time plugin (babel-plugin-lodash, lodash-webpack-plugin) can rewrite named imports.';

// --- DOM
// -----------------------------------------------------------------------------------------------------

function isComputedStyleCall(node: Node, checker: CheckerAdapter): boolean {
  const call = ts.skipOuterExpressions(node);
  return (
    ts.isCallExpression(call) && calleeName(call) === 'getComputedStyle' && isBrowserGlobal(call.expression, checker)
  );
}

// `getComputedStyle(el).width` and `getComputedStyle(el).getPropertyValue(...)`; the bare call
// reads nothing.
function computedStyleReadOf(node: Node, checker: CheckerAdapter): Node | undefined {
  if (ts.isPropertyAccessExpression(node)) {
    const isGeometry = COMPUTED_STYLE_GEOMETRY_PROP.test(node.name.text);
    return isGeometry && isComputedStyleCall(node.expression, checker) ? node : undefined;
  }
  const callee = ts.isCallExpression(node) && ts.skipOuterExpressions(node.expression);
  const isValueLookup = callee && ts.isPropertyAccessExpression(callee) && callee.name.text === 'getPropertyValue';
  return isValueLookup && isComputedStyleCall(callee.expression, checker) ? node : undefined;
}

function layoutReadOf(node: Node, checker: CheckerAdapter): Node | undefined {
  const computedStyleRead = computedStyleReadOf(node, checker);
  if (computedStyleRead) return computedStyleRead;
  if (ts.isPropertyAccessExpression(node) && LAYOUT_READ_PROPS.has(node.name.text)) {
    return declaredInDomLibrary(domSymbolOf(node, checker)) ? node : undefined;
  }
  const callee = ts.isCallExpression(node) && ts.skipOuterExpressions(node.expression);
  const isLayoutMethod = callee && ts.isPropertyAccessExpression(callee) && LAYOUT_READ_METHODS.has(callee.name.text);
  return isLayoutMethod && declaredInDomLibrary(domSymbolOf(callee, checker)) ? node : undefined;
}

function isDomWrite(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    const target = ts.skipOuterExpressions(node.left);
    if (!ts.isPropertyAccessExpression(target)) return false;
    const symbol = domSymbolOf(target, checker);
    return (
      declaredInDomLibrary(symbol) &&
      (CSS_STYLE_OWNER.test(ownerNameOf(symbol) ?? '') || DOM_WRITE_PROPS.has(target.name.text))
    );
  }
  const callee = ts.isCallExpression(node) && ts.skipOuterExpressions(node.expression);
  if (!callee || !ts.isPropertyAccessExpression(callee) || !DOM_WRITE_METHODS.has(callee.name.text)) return false;
  const symbol = domSymbolOf(callee, checker);
  const owner = ownerNameOf(symbol);
  return declaredInDomLibrary(symbol) && owner !== undefined && DOM_MUTATION_OWNERS.has(owner);
}

function isLoop(node: Node): node is LoopStatement {
  return (
    ts.isForStatement(node) ||
    ts.isForOfStatement(node) ||
    ts.isForInStatement(node) ||
    ts.isWhileStatement(node) ||
    ts.isDoStatement(node)
  );
}

// The outer loop's walk already covers inner loops, so reporting both would duplicate the finding.
function hasEnclosingLoop(loopNode: LoopStatement): boolean {
  for (
    let current: Node | undefined = loopNode.parent;
    current && !ts.isFunctionLike(current);
    current = current.parent
  ) {
    if (isLoop(current)) return true;
  }
  return false;
}

function checkLayoutThrashing(loopNode: LoopStatement, context: PerformanceRuleContext): void {
  if (hasEnclosingLoop(loopNode)) return;
  // The enclosing forEach callback's walk already covers this loop.
  const callback = enclosingFunction(loopNode);
  // `cards.forEach(((card) => ...) as Handler)`: the call sits above any parentheses or type assertions.
  let caller = callback?.parent;
  while (caller && ts.isOuterExpression(caller)) caller = caller.parent;
  const scanned = caller && ts.isCallExpression(caller) ? forEachScan(caller, context.checker) : undefined;
  if (scanned?.some((node) => loopNode.pos >= node.pos && loopNode.end <= node.end)) return;
  reportLayoutThrashing(loopNode, repeatedParts(loopNode), context);
}

// The condition and incrementor run on every iteration too; `for...of` and `for...in` evaluate their expression once.
// The body comes first so a read in it stays the reported one.
function repeatedParts(loopNode: LoopStatement): Node[] {
  if (ts.isWhileStatement(loopNode) || ts.isDoStatement(loopNode)) return [loopNode.statement, loopNode.expression];
  if (!ts.isForStatement(loopNode)) return [loopNode.statement];
  return [loopNode.statement, loopNode.condition, loopNode.incrementor].filter((part) => part !== undefined);
}

// A function declared in the callback only waits when it is called, so its `await` does not end the prefix.
function hasAwait(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  let found = false;
  walkSkippingFunctions(node, (inner: Node) => {
    found ||= ts.isAwaitExpression(inner) || (ts.isForOfStatement(inner) && inner.awaitModifier !== undefined);
  });
  return found;
}

// An async callback runs synchronously up to its first `await`, and `forEach` starts the next element right after,
// so only the statements before the first one that may wait repeat like a loop body.
function synchronousPrefix(body: Node): Node[] {
  if (!ts.isBlock(body)) return hasAwait(body) ? [] : [body];
  const firstWait = body.statements.findIndex(hasAwait);
  return firstWait === -1 ? [...body.statements] : body.statements.slice(0, firstWait);
}

// `cards.forEach((card) => ...)` and `grid.querySelectorAll(...).forEach(...)` run their callback once per element,
// just like a loop body. A generator's body never runs, so only plain and async callbacks count. Returns the parts
// of the callback that run per element.
function forEachScan(call: CallExpression, checker: CheckerAdapter): Node[] | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'forEach') return;
  const callback = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!callback || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) return;
  if (ts.isFunctionExpression(callback) && callback.asteriskToken) return;
  const receiverType = checker.getNonNullableType(checker.getTypeAtLocation(callee.expression));
  if (!ELEMENT_ITERABLES.has(receiverType.getSymbol()?.name ?? '')) return;
  const isAsync = callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword);
  return isAsync ? synchronousPrefix(callback.body) : [callback.body];
}

function checkForEachLayoutThrashing(call: CallExpression, context: PerformanceRuleContext): void {
  // `(card) => () => { ... }` only returns a function, and a function declared in the body only runs when called.
  const scanned = forEachScan(call, context.checker)?.filter(
    (node) => !ts.isFunctionLike(ts.skipOuterExpressions(node)),
  );
  if (scanned?.length) reportLayoutThrashing(call, scanned, context);
}

function reportLayoutThrashing(
  loopNode: LoopStatement | CallExpression,
  body: readonly Node[],
  context: PerformanceRuleContext,
) {
  const found: { layoutRead?: Node; domWrite: boolean } = { domWrite: false };
  for (const part of body)
    walkSkippingFunctions(part, (node: Node) => {
      found.layoutRead ??= layoutReadOf(node, context.checker);
      found.domWrite ||= isDomWrite(node, context.checker);
    });
  const { layoutRead, domWrite } = found;
  if (!layoutRead || !domWrite) return;
  const measuredProbe = isMeasuredTextBinaryProbe(loopNode, layoutRead, context.checker);
  context.report(
    layoutRead,
    'dom-layout-thrashing',
    measuredProbe
      ? 'A binary text search forces layout while probing each candidate prefix.'
      : `Reading layout metric \`${layoutRead.getText()}\` inside a loop that also mutates DOM styles/classes forces synchronous layout recalculation (reflow) on every iteration. Batch all DOM reads before DOM writes.`,
    measuredProbe
      ? 'In this binary search, each layout measurement selects the next text prefix. Review whether an off-DOM metric can preserve the same result.'
      : undefined,
  );
}

function optionsOf(call: CallExpression): ObjectLiteralExpression | undefined {
  const options = call.arguments[2] && ts.skipOuterExpressions(call.arguments[2]);
  return options && ts.isObjectLiteralExpression(options) ? options : undefined;
}

function isPassive(call: CallExpression): boolean {
  return objectProperty(optionsOf(call), 'passive')?.kind === ts.SyntaxKind.TrueKeyword;
}

// The function a handler expression runs, 'wrapped' when it is already a debounce/throttle call,
// else undefined.
function resolveHandler(handler: Expression, checker: CheckerAdapter): FunctionWithBody | 'wrapped' | undefined {
  const target = ts.skipOuterExpressions(handler);
  if (ts.isArrowFunction(target) || ts.isFunctionExpression(target)) return target;
  if (ts.isCallExpression(target)) return 'wrapped';
  if (!ts.isIdentifier(target)) return;
  const initializer = initializerOf(target, checker);
  if (initializer) return ts.isCallExpression(initializer) ? 'wrapped' : functionOrUndefined(initializer);
  return functionOrUndefined(resolvedSymbol(target, checker)?.valueDeclaration);
}

function functionOrUndefined(node: Node | undefined): FunctionWithBody | undefined {
  return isFunctionWithBody(node) ? node : undefined;
}

function handlerSchedulesWork(handler: FunctionWithBody, checker: CheckerAdapter): boolean {
  let schedules = false;
  walkAll(handler.body, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const name = calleeName(node);
    if (name !== undefined && SCHEDULING_CALLS.has(name) && isBrowserGlobal(node.expression, checker)) schedules = true;
  });
  return schedules;
}

function handlerMeasuresLayout(handler: FunctionWithBody, checker: CheckerAdapter): boolean {
  let measures = false;
  walkAll(handler.body, (node: Node) => {
    if (layoutReadOf(node, checker)) measures = true;
  });
  return measures;
}

function handlerWritesDom(handler: FunctionWithBody, checker: CheckerAdapter): boolean {
  let writes = false;
  walkAll(handler.body, (node: Node) => {
    if (isDomWrite(node, checker)) writes = true;
  });
  return writes;
}

function handlerCallsPreventDefault(handler: FunctionWithBody): boolean {
  let calls = false;
  walkAll(handler.body, (node: Node) => {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'preventDefault'
    ) {
      calls = true;
    }
  });
  return calls;
}

const PASSIVE_SCROLL_REASON =
  'Runs a passive scroll/resize listener; verify whether throttling or requestAnimationFrame is needed.';
const STATE_ONLY_HANDLER_REASON = 'Handler only reads geometry to update state without writing to the DOM.';
const PREVENT_DEFAULT_REASON =
  'Handler calls preventDefault(), so it cannot be passive and throttling would delay cancellation.';

// undefined: nothing to report. Otherwise the contextual reason ('' when the finding is a firm
// one).
function unthrottledHandlerReason(
  call: CallExpression,
  eventName: string,
  passive: boolean,
  checker: CheckerAdapter,
): string | undefined {
  const handler = resolveHandler(call.arguments[1], checker);
  if (handler === 'wrapped') return;
  if (!handler) return UNKNOWN_HANDLER_REASON;
  if (handlerSchedulesWork(handler, checker)) return;
  if (BLOCKING_TOUCH_EVENTS.has(eventName) && handlerCallsPreventDefault(handler)) return PREVENT_DEFAULT_REASON;
  if (!handlerMeasuresLayout(handler, checker)) return CHEAP_HANDLER_REASON;
  if (!handlerWritesDom(handler, checker)) return STATE_ONLY_HANDLER_REASON;
  if (passive) return PASSIVE_SCROLL_REASON;
  return '';
}

function checkUnthrottledListener(call: CallExpression, eventName: string, context: PerformanceRuleContext): void {
  if (!HIGH_FREQ_EVENTS.has(eventName)) return;
  const passive = isPassive(call);
  if (BLOCKING_TOUCH_EVENTS.has(eventName) && passive) return;
  const reason = unthrottledHandlerReason(call, eventName, passive, context.checker);
  if (reason === undefined) return;
  if (passive && reason === CHEAP_HANDLER_REASON) return;
  const advice = BLOCKING_TOUCH_EVENTS.has(eventName)
    ? 'Pass `{ passive: true }` so the browser can scroll immediately without waiting for JS, and throttle heavy work with `requestAnimationFrame`.'
    : `Throttle or debounce the \`${eventName}\` handler (or schedule DOM work inside \`requestAnimationFrame\`) to avoid jank.`;
  context.report(
    call,
    'dom-unthrottled-scroll-resize',
    `Attaching an unthrottled \`${eventName}\` listener directly on the main thread can cause frame drops and scroll jank. ${advice}`,
    reason || undefined,
  );
}

function insideComponentLifecycle(node: Node, checker: CheckerAdapter): boolean {
  for (let current: Node | undefined = node.parent; current; current = current.parent) {
    if (!ts.isCallExpression(current)) continue;
    const reactName = importedName(current.expression, checker, REACT_MODULES);
    if (reactName !== undefined && REACT_EFFECTS.has(reactName)) return true;
    if (isVueImport(current.expression, checker, 'onMounted')) return true;
    // node-event-listener-leak reads listeners in Svelte and Solid mount hooks.
    if (frameworkMountHook(current, checker) || svelteEffectRune(current, checker)) return true;
  }
  return false;
}

function optionReleasesListener(call: CallExpression): boolean {
  const options = optionsOf(call);
  if (!options) return false;
  // `{ signal }` is as common as `{ signal: controller.signal }`.
  const passesSignal = options.properties.some(
    (property) =>
      ts.isSpreadAssignment(property) ||
      ((ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        propertyName(property) === 'signal'),
  );
  return passesSignal || objectProperty(options, 'once')?.kind === ts.SyntaxKind.TrueKeyword;
}

function checkListenerCleanup(
  call: CallExpression,
  callee: PropertyAccessExpression,
  eventName: string,
  context: PerformanceRuleContext,
): void {
  const handler = ts.skipOuterExpressions(call.arguments[1]);
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return;
  if (!isGlobalEventTarget(callee.expression, context.checker) || !enclosingFunction(call)) return;
  if (call.arguments[2] && !optionsOf(call)) return;
  if (optionReleasesListener(call) || insideComponentLifecycle(call, context.checker)) return;
  context.report(
    call,
    'dom-listener-without-cleanup',
    `\`${callee.expression.getText()}.addEventListener('${eventName}', ...)\` uses an inline anonymous function with no \`AbortSignal\` or \`{ once: true }\`, so it can never be removed with \`removeEventListener\`. Pass an \`AbortController\` \`signal\` or a named function reference and clean it up on teardown.`,
    LISTENER_REASON,
  );
}

function checkAddEventListener(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'addEventListener') return;
  if (!declaredInDomLibrary(domSymbolOf(callee, context.checker))) return;
  const eventArg = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!eventArg || !ts.isStringLiteralLike(eventArg) || !call.arguments[1]) return;
  checkUnthrottledListener(call, eventArg.text, context);
  checkListenerCleanup(call, callee, eventArg.text, context);
}

// --- Bundle size
// ---------------------------------------------------------------------------------------------

function isClientModule(sourceFile: SourceFile): boolean {
  if (isNextServerComponentRoute(sourceFile)) return false;
  if (/\.[jt]sx$/i.test(sourceFile.fileName)) return true;
  return sourceFile.statements.some(
    (statement: Statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteralLike(statement.moduleSpecifier) &&
      CLIENT_FRAMEWORK_MODULES.has(statement.moduleSpecifier.text),
  );
}

// { advice, reason } for an import that drags in a heavy barrel; reason is set when the finding is
// contextual.
function heavyBarrelOf(moduleName: string, clause: ImportClause): HeavyBarrel | undefined {
  const isNamedOnly = !clause.name && clause.namedBindings && ts.isNamedImports(clause.namedBindings);
  if (FONTAWESOME_ICON_PACKAGE.test(moduleName)) {
    const isNamespace = clause.namedBindings && ts.isNamespaceImport(clause.namedBindings);
    return isNamespace ? { advice: FONTAWESOME_NAMESPACE_ADVICE } : undefined;
  }
  if (moduleName === MUI_ICONS_ROOT) {
    if (isNamedOnly) return { advice: MUI_ICONS_ADVICE, reason: MUI_ICONS_NAMED_REASON };
    return clause.namedBindings && ts.isNamespaceImport(clause.namedBindings)
      ? { advice: MUI_ICONS_ADVICE }
      : undefined;
  }
  const advice = HEAVY_CLIENT_BARRELS.get(moduleName);
  return advice === undefined
    ? undefined
    : { advice, reason: moduleName === 'lodash' && isNamedOnly ? LODASH_NAMED_REASON : undefined };
}

function checkHeavyBarrelImport(node: ImportDeclaration, context: PerformanceRuleContext): void {
  const clause = node.importClause;
  if (!clause || clause.isTypeOnly || !ts.isStringLiteralLike(node.moduleSpecifier)) return;
  if (
    clause.namedBindings &&
    ts.isNamedImports(clause.namedBindings) &&
    clause.namedBindings.elements.length &&
    !clause.name &&
    clause.namedBindings.elements.every((specifier) => specifier.isTypeOnly)
  )
    return;
  const barrel = heavyBarrelOf(node.moduleSpecifier.text, clause);
  if (!barrel || !isClientModule(node.getSourceFile())) return;
  const subpaths = proveBarrelSubpaths(node, context.program.getCompilerOptions());
  context.report(
    node,
    'frontend-barrel-heavy-import',
    `Importing the root of \`${node.moduleSpecifier.text}\` pulls a large module graph into the client bundle and defeats tree-shaking. ${barrel.advice}`,
    barrel.reason,
    subpaths && { barrelPreview: { before: node.getText(), subpaths } },
  );
}

export { checkAddEventListener, checkForEachLayoutThrashing, checkHeavyBarrelImport, checkLayoutThrashing, isLoop };
