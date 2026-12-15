// Frontend rules that read one JSX element and its attributes:
// - frontend-render-blocking-script
// - react-unthrottled-input-fetch
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { initializerOf } from '../schema/ts-helpers.js';
import { REACT_MODULES, importedName, walkSkippingFunctions } from './frontend-helpers.js';
import type { Expression, JsxAttribute, JsxOpeningLikeElement, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

// `type` values that still run as a classic script; anything else (module, JSON, templates) never blocks parsing.
const CLASSIC_SCRIPT_TYPES = new Set(['', 'text/javascript', 'application/javascript']);
// `next/head` exports its component as the default; `next/document` exports `Head`.
const NEXT_HEAD_EXPORTS = new Map([
  ['next/head', 'default'],
  ['next/document', 'Head'],
]);
// Input types the user types into, one change event per keystroke. Checkboxes, radios, files and
// pickers change once per deliberate action.
const TYPED_INPUT_TYPES = new Set(['text', 'search', 'email', 'url', 'tel', 'number', 'password']);
const TYPED_CHANGE_EVENTS = new Set(['onChange', 'onInput']);
// React Native's `TextInput` fires both on every keystroke; `onEndEditing` and `onSubmitEditing` fire once.
const NATIVE_TEXT_CHANGE_EVENTS = new Set(['onChange', 'onChangeText']);

function attributeNamed(element: JsxOpeningLikeElement, name: string): JsxAttribute | undefined {
  return element.attributes.properties.find(
    (attribute): attribute is JsxAttribute =>
      ts.isJsxAttribute(attribute) && ts.isIdentifier(attribute.name) && attribute.name.text === name,
  );
}

function hasSpread(element: JsxOpeningLikeElement): boolean {
  return element.attributes.properties.some(ts.isJsxSpreadAttribute);
}

// `async`, `async=""` or any expression but a literal `false`: a computed `async={isProd}` may be set.
function mayBeSetFlag(attribute: JsxAttribute | undefined): boolean {
  if (!attribute) return false;
  const value = attribute.initializer;
  if (!value || ts.isStringLiteral(value)) return true;
  return ts.isJsxExpression(value) && unwrapExpression(value.expression)?.kind !== ts.SyntaxKind.FalseKeyword;
}

// undefined when the attribute is absent, the literal text when it is a string, null when computed.
function literalAttribute(attribute: JsxAttribute | undefined): string | null | undefined {
  if (!attribute) return undefined;
  const value = attribute.initializer;
  if (!value) return '';
  if (ts.isStringLiteral(value)) return value.text;
  const expression = ts.isJsxExpression(value) && value.expression && unwrapExpression(value.expression);
  return expression && ts.isStringLiteralLike(expression) ? expression.text : null;
}

// React omits `src={null}`, `src={undefined}` and an empty `src`, so no URL is fetched.
function hasScriptUrl(attribute: JsxAttribute | undefined): boolean {
  const value = attribute?.initializer;
  if (!value) return false;
  if (ts.isStringLiteral(value)) return value.text.trim() !== '';
  const expression = ts.isJsxExpression(value) && value.expression && unwrapExpression(value.expression);
  if (!expression) return false;
  if (ts.isStringLiteralLike(expression)) return expression.text.trim() !== '';
  if (expression.kind === ts.SyntaxKind.NullKeyword) return false;
  return !(ts.isIdentifier(expression) && expression.text === 'undefined');
}

// The element the script is rendered inside, skipping fragments, conditionals and other expressions.
function enclosingElementTag(element: JsxOpeningLikeElement): Node | undefined {
  const own: Node = ts.isJsxOpeningElement(element) ? element.parent : element;
  for (let node = own.parent; node && !ts.isFunctionLike(node) && !ts.isSourceFile(node); node = node.parent) {
    if (ts.isJsxElement(node)) return node.openingElement.tagName;
  }
}

function isDocumentHead(tag: Node | undefined, checker: CheckerAdapter): boolean {
  if (!tag || !(ts.isIdentifier(tag) || ts.isPropertyAccessExpression(tag))) return false;
  if (ts.isIdentifier(tag) && tag.text === 'head') return true;
  for (const [module, exported] of NEXT_HEAD_EXPORTS) {
    if (importedName(tag, checker, [module]) === exported) return true;
  }
  return false;
}

function requiresNonProduction(expression: Expression, checker: CheckerAdapter): boolean {
  const condition = unwrapExpression(expression);
  if (!ts.isBinaryExpression(condition)) return false;
  const operator = condition.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken)
    return requiresNonProduction(condition.left, checker) || requiresNonProduction(condition.right, checker);
  const variable = unwrapExpression(condition.left);
  const value = unwrapExpression(condition.right);
  if (!ts.isPropertyAccessExpression(variable) || !ts.isStringLiteralLike(value)) return false;
  const env = variable.expression;
  if (
    !ts.isPropertyAccessExpression(env) ||
    env.name.text !== 'env' ||
    !isUnshadowedGlobal(env.expression, 'process', checker)
  )
    return false;
  if (variable.name.text !== 'NODE_ENV' && variable.name.text !== 'VERCEL_ENV') return false;
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken) return value.text === 'production';
  return (
    operator === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    (value.text === 'development' || (variable.name.text === 'VERCEL_ENV' && value.text === 'preview'))
  );
}

function scriptContext(element: JsxOpeningLikeElement, checker: CheckerAdapter): string | undefined {
  const own = ts.isJsxOpeningElement(element) ? element.parent : element;
  for (
    let child: Node = own;
    child.parent && !ts.isJsxElement(child.parent) && !ts.isFunctionLike(child.parent);
    child = child.parent
  ) {
    const parent = child.parent;
    if (
      ts.isBinaryExpression(parent) &&
      parent.right === child &&
      parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken &&
      requiresNonProduction(parent.left, checker)
    )
      return 'This script only blocks rendering in a non-production environment.';
  }
}

function checkRenderBlockingScript(element: JsxOpeningLikeElement, context: PerformanceRuleContext) {
  if (!ts.isIdentifier(element.tagName) || element.tagName.text !== 'script' || hasSpread(element)) return;
  if (!hasScriptUrl(attributeNamed(element, 'src'))) return;
  // Browsers that run modules skip a `noModule` script entirely, so it blocks only legacy browsers.
  const nonBlockingFlags = ['async', 'defer', 'noModule'];
  if (nonBlockingFlags.some((flag) => mayBeSetFlag(attributeNamed(element, flag)))) return;
  const type = literalAttribute(attributeNamed(element, 'type'));
  if (type === null || (type !== undefined && !CLASSIC_SCRIPT_TYPES.has(type.trim().toLowerCase()))) return;
  if (!isDocumentHead(enclosingElementTag(element), context.checker)) return;
  context.report(
    element,
    'frontend-render-blocking-script',
    'This `<script src>` in the document head has no `async` or `defer`, so the browser stops parsing the page and paints nothing until the script has downloaded and run, on every page load. Add `defer` (keeps execution order) or `async`, or load it with `next/script` and a non-blocking `strategy`.',
    scriptContext(element, context.checker),
  );
}

// The function a handler attribute runs: inline, a local function, or a local `useCallback(fn)`.
function handlerFunction(expression: Expression, checker: CheckerAdapter): Node | undefined {
  const target = unwrapExpression(expression);
  if (ts.isArrowFunction(target) || ts.isFunctionExpression(target)) return target;
  if (!ts.isIdentifier(target)) return;
  const declaration = checker.getSymbolAtLocation(target)?.declarations?.[0];
  if (declaration && ts.isFunctionDeclaration(declaration) && declaration.body) return declaration;
  const initializer = initializerOf(target, checker);
  if (!initializer || ts.isClassDeclaration(initializer)) return;
  const value = unwrapExpression(initializer);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return value;
  if (!ts.isCallExpression(value) || importedName(value.expression, checker, REACT_MODULES) !== 'useCallback') return;
  const callback = value.arguments[0] && unwrapExpression(value.arguments[0]);
  return callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) ? callback : undefined;
}

// A `fetch()` the handler itself makes; one inside a timer or another callback is deferred, not per keystroke.
function callsFetchDirectly(handler: Node, checker: CheckerAdapter): boolean {
  let calls = false;
  walkSkippingFunctions(handler, (node) => {
    if (ts.isCallExpression(node) && isUnshadowedGlobal(unwrapExpression(node.expression), 'fetch', checker))
      calls = true;
  });
  return calls;
}

// `Date.now()`, `performance.now()` or `event.timeStamp`: the handler compares times, which is how a hand-written
// rate limit (`if (now - last.current < 300) return;`) looks, so it may not fetch on every keystroke.
function readsClock(handler: Node): boolean {
  let reads = false;
  walkSkippingFunctions(handler, (node) => {
    if (!ts.isPropertyAccessExpression(node)) return;
    const owner = ts.isIdentifier(node.expression) ? node.expression.text : undefined;
    const isNow = node.name.text === 'now' && (owner === 'Date' || owner === 'performance');
    if (isNow || node.name.text === 'timeStamp') reads = true;
  });
  return reads;
}

function isTypedField(element: JsxOpeningLikeElement): boolean {
  if (!ts.isIdentifier(element.tagName) || hasSpread(element)) return false;
  if (element.tagName.text === 'textarea') return true;
  if (element.tagName.text !== 'input') return false;
  const type = literalAttribute(attributeNamed(element, 'type'));
  return type === undefined || (type !== null && TYPED_INPUT_TYPES.has(type.trim().toLowerCase()));
}

function isNativeTextInput(element: JsxOpeningLikeElement, checker: CheckerAdapter): boolean {
  const tag = element.tagName;
  if (hasSpread(element) || !(ts.isIdentifier(tag) || ts.isPropertyAccessExpression(tag))) return false;
  return importedName(tag, checker, ['react-native']) === 'TextInput';
}

// The per-keystroke change events of the element, or undefined when it is not a text field.
function textChangeEvents(element: JsxOpeningLikeElement, checker: CheckerAdapter): Set<string> | undefined {
  if (isTypedField(element)) return TYPED_CHANGE_EVENTS;
  if (isNativeTextInput(element, checker)) return NATIVE_TEXT_CHANGE_EVENTS;
}

function checkInputFetch(element: JsxOpeningLikeElement, context: PerformanceRuleContext) {
  const changeEvents = textChangeEvents(element, context.checker);
  if (!changeEvents) return;
  for (const attribute of element.attributes.properties) {
    if (!ts.isJsxAttribute(attribute) || !ts.isIdentifier(attribute.name)) continue;
    if (!changeEvents.has(attribute.name.text)) continue;
    const value = attribute.initializer;
    const expression = value && ts.isJsxExpression(value) ? value.expression : undefined;
    const handler = expression && handlerFunction(expression, context.checker);
    if (!handler || readsClock(handler) || !callsFetchDirectly(handler, context.checker)) continue;
    context.report(
      attribute,
      'react-unthrottled-input-fetch',
      `This \`${attribute.name.text}\` handler calls \`fetch()\` on every keystroke, so typing a word sends one request per character and responses can arrive out of order. Debounce the request (about 300 ms) or keep the text in state and fetch from an effect that aborts the previous request.`,
    );
  }
}

function checkJsxElement(element: JsxOpeningLikeElement, context: PerformanceRuleContext) {
  checkRenderBlockingScript(element, context);
  checkInputFetch(element, context);
}

export { checkJsxElement };
