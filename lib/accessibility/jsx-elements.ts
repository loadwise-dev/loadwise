// Translates the JSX of a TypeScript or JavaScript source file into the element model.
import { syntaxKindSet, ts } from '../shared/analysis/compiler.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  Expression,
  Identifier,
  JsxAttribute,
  JsxAttributeLike,
  JsxElement,
  JsxSelfClosingElement,
  Node,
  ParameterDeclaration,
  SourceFile,
  Statement,
} from 'typescript';
import { intrinsicTagPattern, keyboardHandlerNames } from './markup.js';
import type { MarkupAttribute, MarkupAttributeValue, MarkupDocument, MarkupElement } from './markup.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { identifiersByName, importedMember, isUnshadowedGlobal, symbolOf } from '../shared/analysis/ast-semantics.js';
import { decodeCharacterReferences } from './template-binding-scope.js';
import { cancelsDefaultFirst } from './jsx-prevent-default.js';
import { staticStyleText } from './jsx-style-text.js';

const htmlNameByJsxProp: Readonly<Record<string, string>> = { htmlFor: 'for', className: 'class' };
// Buttons, and the icon elements whose emptiness decides a button's name.
const textTrackedTags: ReadonlySet<string> = new Set(['button', 'i', 'span']);

/** Component names mapped to the native element each renders, from the "accessibility" config section. */
type ComponentElements = Readonly<Record<string, string>>;

type JsxElementNode = JsxElement | JsxSelfClosingElement;

function isElementNode(node: Node): node is JsxElementNode {
  return ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node);
}

function htmlAttributeName(jsxName: string): string {
  const name = htmlNameByJsxProp[jsxName] ?? jsxName.toLowerCase();
  const bubbling = name.endsWith('capture') ? name.slice(0, -'capture'.length) : name;
  return bubbling === 'onclick' || keyboardHandlerNames.has(bubbling) ? bubbling : name;
}

function unwrapExpression(expression: Expression): Expression {
  return ts.isParenthesizedExpression(expression) ? unwrapExpression(expression.expression) : expression;
}

function staticExpressionText(expression: Expression): string | undefined {
  const inner = unwrapExpression(expression);
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner) || ts.isNumericLiteral(inner)) {
    return inner.text;
  }
  if (ts.isPrefixUnaryExpression(inner) && ts.isNumericLiteral(inner.operand)) {
    if (inner.operator === ts.SyntaxKind.MinusToken) return `-${inner.operand.text}`;
    if (inner.operator === ts.SyntaxKind.PlusToken) return inner.operand.text;
  }
  return undefined;
}

const nativeBooleans = new Set(['autoplay', 'controls', 'disabled', 'hidden', 'inert', 'muted', 'open', 'readonly']);
const omittableProps = new Set([
  ...nativeBooleans,
  'alt',
  'title',
  'onchange',
  'oninput',
  'aria-label',
  'aria-labelledby',
]);

function attributeValue(attribute: JsxAttribute, name: string): MarkupAttributeValue {
  const initializer = attribute.initializer;
  // A valueless JSX attribute is `true`; React writes an ARIA one out as "true". Native booleans keep the empty
  // string, which the rules already read as present.
  if (!initializer) return { kind: 'static', text: name.startsWith('aria-') ? 'true' : '' };
  if (ts.isStringLiteral(initializer)) {
    const text =
      name === 'tabindex' && initializer.text.includes('&')
        ? decodeCharacterReferences(initializer.text)
        : initializer.text;
    return { kind: 'static', text };
  }
  if (!ts.isJsxExpression(initializer) || !initializer.expression) return { kind: 'dynamic' };
  const value = unwrapExpression(initializer.expression);
  const styleText = name === 'style' && staticStyleText(value, staticExpressionText);
  if (typeof styleText === 'string') return { kind: 'static', text: styleText };
  // Native boolean false is omitted below; ARIA booleans are serialized as explicit tokens.
  if (value.kind === ts.SyntaxKind.TrueKeyword) return { kind: 'static', text: 'true' };
  if (name.startsWith('aria-') && value.kind === ts.SyntaxKind.FalseKeyword) return { kind: 'static', text: 'false' };
  const text = staticExpressionText(value);
  return text === undefined ? { kind: 'dynamic' } : { kind: 'static', text };
}

// A bare React prop is true, while an explicit empty string or numeric zero switches autoplay off.
function isFalsyAutoplay(attribute: JsxAttribute): boolean {
  const initializer = attribute.initializer;
  if (!initializer) return false;
  const expression = ts.isJsxExpression(initializer) ? initializer.expression : initializer;
  if (!expression) return false;
  const literal = unwrapExpression(expression);
  const text = staticExpressionText(literal);
  if (ts.isStringLiteral(literal) || ts.isNoSubstitutionTemplateLiteral(literal)) return text === '';
  return text !== undefined && Number(text) === 0;
}

function inlineHandler(attribute: JsxAttribute) {
  const initializer = attribute.initializer;
  if (!initializer || !ts.isJsxExpression(initializer) || !initializer.expression) return;
  const handler = unwrapExpression(initializer.expression);
  if (ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) return handler;
}

function stateReset(expression: Expression, checker: CheckerAdapter) {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression) || call.arguments.length !== 1) return;
  if (call.arguments[0].kind !== ts.SyntaxKind.FalseKeyword) return;
  const setter = checker.getSymbolAtLocation(call.expression)?.valueDeclaration;
  return setter && ts.isBindingElement(setter) ? setter : undefined;
}

function reactClickReset(click: JsxAttribute, checker: CheckerAdapter) {
  const handler = inlineHandler(click);
  if (!handler || handler.asteriskToken || handler.parameters.length > 1) return;
  const [event] = handler.parameters;
  if (event && (!ts.isIdentifier(event.name) || event.initializer || event.dotDotDotToken)) return;
  const { body } = handler;
  const call = ts.isBlock(body)
    ? body.statements.length === 1 && ts.isExpressionStatement(body.statements[0]) && body.statements[0].expression
    : body;
  const setter = call && stateReset(call, checker);
  if (!setter || !ts.isArrayBindingPattern(setter.parent) || setter.parent.elements[1] !== setter) return;
  const declaration = setter.parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return;
  const initializer = declaration.initializer;
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const hook = importedMember(initializer.expression, checker);
  const state = setter.parent.elements[0];
  if (
    hook?.module !== 'react' ||
    hook.exported !== 'useState' ||
    !ts.isBindingElement(state) ||
    !ts.isIdentifier(state.name)
  )
    return;
  return { setter, state: state.name };
}

function presentationGuard(expression: Expression): boolean {
  if (ts.isIdentifier(expression)) return true;
  return (
    ts.isBinaryExpression(expression) &&
    (expression.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken ||
      expression.operatorToken.kind === ts.SyntaxKind.ExclamationEqualsEqualsToken) &&
    ts.isIdentifier(expression.left) &&
    staticExpressionText(expression.right) !== undefined
  );
}

// An enclosing component may control its open state while delegating its trigger to this wrapper.
// Do not accept arbitrary conditional JSX or calls on the right of a short circuit.
function controlsDelegatedHint(reference: Identifier, wrapper: JsxElement): boolean {
  const trigger = wrapper.parent;
  if (!ts.isJsxElement(trigger) || !ts.isJsxElement(trigger.parent)) return false;
  const delegates = trigger.openingElement.attributes.properties.some(
    (prop) => ts.isJsxAttribute(prop) && prop.name.getText() === 'asChild' && !prop.initializer,
  );
  if (!delegates) return false;
  const parent = reference.parent;
  const expression =
    ts.isBinaryExpression(parent) &&
    parent.left === reference &&
    parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken &&
    presentationGuard(parent.right)
      ? parent
      : reference;
  return trigger.parent.openingElement.attributes.properties.some(
    (prop) =>
      ts.isJsxAttribute(prop) &&
      prop.name.getText() === 'open' &&
      prop.initializer &&
      ts.isJsxExpression(prop.initializer) &&
      prop.initializer.expression === expression,
  );
}

function stylesOnly(state: Identifier, style: JsxAttribute, node: JsxElement, checker: CheckerAdapter): boolean {
  const classes = style.initializer && ts.isJsxExpression(style.initializer) && style.initializer.expression;
  if (!classes || !ts.isConditionalExpression(classes) || !ts.isIdentifier(classes.condition)) return false;
  const symbol = symbolOf(state, checker);
  if (!symbol || symbolOf(classes.condition, checker) !== symbol) return false;
  return (identifiersByName(state.getSourceFile()).get(state.text) ?? []).every((ref) => {
    if (ref === state || symbolOf(ref, checker) !== symbol) return true;
    const parent = ref.parent;
    if (!ts.isConditionalExpression(parent) || parent.condition !== ref) return controlsDelegatedHint(ref, node);
    const container = parent.parent;
    return (
      staticExpressionText(parent.whenTrue) !== undefined &&
      staticExpressionText(parent.whenFalse) !== undefined &&
      ts.isJsxExpression(container) &&
      ts.isJsxAttribute(container.parent) &&
      container.parent.name.getText() === 'className'
    );
  });
}

function childResetsState(attribute: JsxAttribute, setter: Node, checker: CheckerAdapter): boolean {
  const handler = inlineHandler(attribute);
  if (!handler || handler.asteriskToken) return false;
  if (!ts.isBlock(handler.body)) return stateReset(handler.body, checker) === setter;
  for (const statement of handler.body.statements) {
    if (!ts.isExpressionStatement(statement)) return false;
    if (stateReset(statement.expression, checker) === setter) return true;
  }
  return false;
}

// A wrapper which only clears a visual hint may duplicate an action reachable through its child.
// Require the same React setter (including its binding), not just similar callback names.
function repeatsChildStateChange(node: JsxElement, checker: CheckerAdapter): boolean {
  const props = node.openingElement.attributes.properties;
  const click = props.find(
    (prop): prop is JsxAttribute => ts.isJsxAttribute(prop) && prop.name.getText() === 'onClick',
  );
  const style = props.find(
    (prop): prop is JsxAttribute => ts.isJsxAttribute(prop) && prop.name.getText() === 'className',
  );
  if (!click || !style) return false;
  const reset = reactClickReset(click, checker);
  if (!reset) return false;
  const children = node.children.filter((child) => {
    if (ts.isJsxText(child)) return !!child.text.trim();
    return !ts.isJsxExpression(child) || !!child.expression;
  });
  if (children.length !== 1 || !isElementNode(children[0])) return false;
  const child = ts.isJsxElement(children[0]) ? children[0].openingElement : children[0];
  if (!ts.isIdentifier(child.tagName)) return false;
  const component = /^[A-Z]/.test(child.tagName.text);
  if (!component && child.tagName.text !== 'button') return false;
  if (child.attributes.properties.some(ts.isJsxSpreadAttribute)) return false;
  const repeated = child.attributes.properties.some(
    (prop) =>
      ts.isJsxAttribute(prop) &&
      (prop.name.getText() === 'onClick' || (component && /^on[A-Z]\w*Success$/.test(prop.name.getText()))) &&
      childResetsState(prop, reset.setter, checker),
  );
  return repeated && stylesOnly(reset.state, style, node, checker);
}

type HandlerEffect = 'activates' | 'inert' | 'cancels';

function isInertValue(value: Expression, checker: CheckerAdapter | undefined): boolean {
  return (
    staticExpressionText(value) !== undefined ||
    ts.isBigIntLiteral(value) ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    (!!checker && isUnshadowedGlobal(value, 'undefined', checker))
  );
}

function expressionEffect(
  expression: Expression,
  event: string | undefined,
  checker: CheckerAdapter | undefined,
): HandlerEffect {
  let value = ts.skipOuterExpressions(expression);
  while (ts.isVoidExpression(value)) value = ts.skipOuterExpressions(value.expression);
  if (isInertValue(value, checker)) return 'inert';
  if (!event || !ts.isCallExpression(value)) return 'activates';
  const method = value.expression;
  if (!ts.isPropertyAccessExpression(method)) return 'activates';
  const receiver = ts.skipOuterExpressions(method.expression);
  const owner =
    ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'nativeEvent'
      ? ts.skipOuterExpressions(receiver.expression)
      : receiver;
  if (!ts.isIdentifier(owner) || owner.text !== event) return 'activates';
  // Event methods ignore extra arguments, but evaluating them can still perform work.
  if (value.arguments.some((argument) => !isInertValue(ts.skipOuterExpressions(argument), checker))) return 'activates';
  if (method.name.text === 'preventDefault') return 'cancels';
  return method.name.text === 'stopPropagation' || method.name.text === 'stopImmediatePropagation'
    ? 'inert'
    : 'activates';
}

function keyTest(expression: Expression, event: string): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isBinaryExpression(value)) {
    const operator = value.operatorToken.kind;
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken || operator === ts.SyntaxKind.BarBarToken)
      return keyTest(value.left, event) && keyTest(value.right, event);
    if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsEqualsToken)
      return keyTest(value.left, event) && staticExpressionText(value.right) !== undefined;
  }
  return (
    ts.isPropertyAccessExpression(value) &&
    ts.isIdentifier(value.expression) &&
    value.expression.text === event &&
    ['key', 'code', 'keyCode', 'which'].includes(value.name.text)
  );
}

function passiveKeyBranch(statement: Statement, event: string, checker: CheckerAdapter | undefined): boolean {
  if (ts.isBlock(statement)) return statement.statements.every((child) => passiveKeyBranch(child, event, checker));
  if (ts.isIfStatement(statement))
    return (
      keyTest(statement.expression, event) &&
      passiveKeyBranch(statement.thenStatement, event, checker) &&
      (!statement.elseStatement || passiveKeyBranch(statement.elseStatement, event, checker))
    );
  if (ts.isReturnStatement(statement) || ts.isExpressionStatement(statement))
    return !statement.expression || expressionEffect(statement.expression, event, checker) !== 'activates';
  return ts.isEmptyStatement(statement);
}

function handlerEffect(attribute: JsxAttribute, checker: CheckerAdapter | undefined, keyboard: boolean): HandlerEffect {
  const handler = inlineHandler(attribute);
  // Parameter defaults and destructuring can do work even with an empty body.
  if (!handler?.parameters.every((parameter) => ts.isIdentifier(parameter.name) && !parameter.initializer))
    return 'activates';
  const first = handler.parameters[0];
  const event = first && !first.dotDotDotToken && ts.isIdentifier(first.name) ? first.name.text : undefined;
  if (!ts.isBlock(handler.body)) return expressionEffect(handler.body, event, checker);
  let effect: HandlerEffect = 'inert';
  for (const statement of handler.body.statements) {
    if (ts.isEmptyStatement(statement)) continue;
    if (keyboard && event && ts.isIfStatement(statement) && passiveKeyBranch(statement, event, checker)) continue;
    if (!ts.isExpressionStatement(statement) && !ts.isReturnStatement(statement)) return 'activates';
    if (!statement.expression) break;
    const next = expressionEffect(statement.expression, event, checker);
    if (next === 'activates') return next;
    if (next === 'cancels') effect = next;
    if (ts.isReturnStatement(statement)) break;
  }
  return effect;
}

// Reached only for a click handler that activates, so only whether it also always prevents the default is open.
function clickFlags(
  attribute: JsxAttribute,
  checker: CheckerAdapter | undefined,
): Pick<MarkupAttribute, 'preventsDefault'> {
  const effect = (call: Expression, event: string) => expressionEffect(call, event, checker);
  return cancelsDefaultFirst(inlineHandler(attribute), checker, effect) ? { preventsDefault: true } : {};
}

function isOmittedJsxAttribute(attribute: JsxAttribute, name: string, checker: CheckerAdapter | undefined): boolean {
  const initializer = attribute.initializer;
  const nativeBoolean = nativeBooleans.has(name);
  const aria = name.startsWith('aria-');
  if (!initializer) return !nativeBoolean && !aria;
  if (!ts.isJsxExpression(initializer) || !initializer.expression) return false;
  const value = unwrapExpression(initializer.expression);
  // React serializes ARIA booleans as tokens. Only nullish values remove these attributes.
  if (value.kind === ts.SyntaxKind.TrueKeyword) return !nativeBoolean && !aria;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return !aria;
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isVoidExpression(value) ||
    (checker !== undefined && isUnshadowedGlobal(value, 'undefined', checker))
  );
}

function position(sourceFile: SourceFile, node: Node): { line: number; column: number } {
  const { line, character } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
  return { line: line + 1, column: character + 1 };
}

function translateAttributes(
  sourceFile: SourceFile,
  attributeNodes: readonly JsxAttributeLike[],
  checker: CheckerAdapter | undefined,
): { attributes: MarkupAttribute[]; hasSpreadAttributes: boolean } {
  const attributes: MarkupAttribute[] = [];
  let hasSpreadAttributes = false;
  for (const attribute of attributeNodes) {
    if (!ts.isJsxAttribute(attribute)) {
      hasSpreadAttributes = true;
      continue;
    }
    const name = htmlAttributeName(attribute.name.getText(sourceFile));
    const activationHandler = name === 'onclick' || keyboardHandlerNames.has(name);
    if ((activationHandler || omittableProps.has(name)) && isOmittedJsxAttribute(attribute, name, checker)) continue;
    if (activationHandler) {
      const effect = handlerEffect(attribute, checker, name !== 'onclick');
      // Stopping propagation does not prevent an untyped form button from submitting.
      if (name === 'onclick' && effect === 'inert') {
        attributes.push({
          name,
          value: { kind: 'dynamic' },
          nonActivating: true,
          ...position(sourceFile, attribute.name),
        });
      }
      if (effect !== 'activates') continue;
    }
    if (name === 'autoplay' && isFalsyAutoplay(attribute)) continue;
    const flags = name === 'onclick' ? clickFlags(attribute, checker) : {};
    const located = position(sourceFile, attribute.name);
    attributes.push({ name, value: attributeValue(attribute, name), ...flags, ...located });
  }
  return { attributes, hasSpreadAttributes };
}

// Join the literal expressions and plain JSX text directly inside an element.
function staticChildText(children: readonly Node[]): string | undefined {
  let text = '';
  for (const child of children) {
    if (ts.isJsxText(child)) text += child.text;
    else if (ts.isJsxExpression(child) && !child.expression) continue;
    else if (ts.isJsxExpression(child) && child.expression) {
      const literal = staticExpressionText(child.expression);
      if (literal === undefined) return undefined;
      text += literal;
    } else return undefined;
  }
  return text;
}

function childMaySupplyText(child: Node): boolean {
  if (ts.isJsxText(child)) return !!child.text.trim();
  if (ts.isJsxExpression(child)) {
    if (!child.expression) return false;
    const literal = staticExpressionText(child.expression);
    return literal === undefined || !!literal.trim();
  }
  return !isElementNode(child);
}

const transparentContainers = new Set(['article', 'aside', 'div', 'footer', 'header', 'main', 'nav', 'section']);

function directChildExpression(container: JsxElement): Expression | undefined {
  let expression: Expression | undefined;
  for (const child of container.children) {
    if (ts.isJsxText(child) && !child.text.trim()) continue;
    if (expression || !ts.isJsxExpression(child) || !child.expression || child.dotDotDotToken) return;
    expression = unwrapExpression(child.expression);
  }
  return expression;
}

function isChildrenReference(
  expression: Expression,
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
): boolean {
  if (ts.isIdentifier(parameter.name)) {
    return (
      ts.isPropertyAccessExpression(expression) &&
      !expression.questionDotToken &&
      expression.name.text === 'children' &&
      checker.getSymbolAtLocation(expression.expression)?.valueDeclaration === parameter
    );
  }
  if (!ts.isObjectBindingPattern(parameter.name) || !ts.isIdentifier(expression)) return false;
  const [binding] = parameter.name.elements;
  return (
    parameter.name.elements.length === 1 &&
    !binding.dotDotDotToken &&
    !binding.initializer &&
    ts.isIdentifier(binding.name) &&
    (binding.propertyName ?? binding.name).getText() === 'children' &&
    checker.getSymbolAtLocation(expression)?.valueDeclaration === binding
  );
}

function passesChildrenThrough(opening: JsxElement['openingElement'], checker: CheckerAdapter | undefined): boolean {
  const { tagName, attributes } = opening;
  if (!checker || !ts.isIdentifier(tagName) || intrinsicTagPattern.test(tagName.text) || attributes.properties.length)
    return false;
  const declaration = checker.getSymbolAtLocation(tagName)?.valueDeclaration;
  if (
    !declaration ||
    declaration.getSourceFile() !== tagName.getSourceFile() ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
    !declaration.initializer
  )
    return false;
  const initializer = unwrapExpression(declaration.initializer);
  if (!ts.isArrowFunction(initializer) && !ts.isFunctionExpression(initializer)) return false;
  if (initializer.asteriskToken || initializer.modifiers?.some(({ kind }) => kind === ts.SyntaxKind.AsyncKeyword))
    return false;
  const [parameter] = initializer.parameters;
  if (initializer.parameters.length !== 1 || parameter.initializer || parameter.dotDotDotToken) return false;
  const { body } = initializer;
  const returned = ts.isBlock(body)
    ? body.statements.length === 1 && ts.isReturnStatement(body.statements[0])
      ? body.statements[0].expression
      : undefined
    : body;
  if (!returned) return false;
  const container = unwrapExpression(returned);
  if (!ts.isJsxElement(container)) return false;
  const wrapper = container.openingElement;
  if (
    !ts.isIdentifier(wrapper.tagName) ||
    !transparentContainers.has(wrapper.tagName.text) ||
    wrapper.attributes.properties.length
  )
    return false;
  const expression = directChildExpression(container);
  return !!expression && isChildrenReference(expression, parameter, checker);
}

function translateElement(
  { sourceFile, checker, componentElements }: ElementSink,
  node: JsxElementNode,
  isConditional: boolean,
  isTemplate: boolean,
): MarkupElement {
  const opening = ts.isJsxElement(node) ? node.openingElement : node;
  const children = ts.isJsxElement(node) ? node.children : [];
  const writtenName = opening.tagName.getText(sourceFile);
  // The one place a component becomes its native element, so every rule reads the mapped tag and its props.
  const tagName =
    componentElements && Object.hasOwn(componentElements, writtenName) ? componentElements[writtenName] : writtenName;
  const { attributes, hasSpreadAttributes } = translateAttributes(sourceFile, opening.attributes.properties, checker);
  const nested: MarkupElement[] = [];
  const nestedSink: ElementSink = { sourceFile, into: nested, checker, componentElements };
  for (const prop of opening.attributes.properties) {
    const start = nested.length;
    collectElements(nestedSink, prop, true, true);
    if (start === nested.length || !intrinsicTagPattern.test(writtenName)) continue;
    if (ts.isJsxAttribute(prop) && prop.name.getText(sourceFile) === 'children') continue;
    for (let i = start; i < nested.length; i++) nested[i].isNativePropValue = true;
  }
  const firstChildIndex = nested.length;
  for (const child of children) collectElements(nestedSink, child, false, false);
  const staticText = tagName === 'a' || tagName === 'title' ? staticChildText(children) : undefined;
  const repeatsState =
    checker &&
    (tagName === 'div' || tagName === 'span') &&
    ts.isJsxElement(node) &&
    attributes.length === 2 &&
    attributes.some(({ name }) => name === 'onclick') &&
    repeatsChildStateChange(node, checker);
  return {
    tagName,
    isIntrinsic: intrinsicTagPattern.test(tagName),
    ...(repeatsState && { repeatedStateChild: nested[firstChildIndex] }),
    ...(ts.isJsxOpeningElement(opening) && passesChildrenThrough(opening, checker) && { passesChildrenThrough: true }),
    attributes,
    hasSpreadAttributes,
    ...(staticText === undefined ? {} : { staticText }),
    ...(textTrackedTags.has(tagName) && !children.some(childMaySupplyText) && { hasOnlyElementChildren: true }),
    ...(isConditional ? { isConditional } : {}),
    ...(isConditional && !isTemplate && { rendersAsWritten: true }),
    children: nested,
    ...position(sourceFile, opening),
  };
}

const logicalOperators = syntaxKindSet(() => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
]);

// Where collected elements go: the file being read, the list they are appended to, and the optional type checker.
interface ElementSink {
  sourceFile: SourceFile;
  into: MarkupElement[];
  checker: CheckerAdapter | undefined;
  componentElements: ComponentElements | undefined;
}

// The branches of `a ? <X /> : <Y />` and the right side of `a && <X />` may not render, and the two branches never
// render together.
function collectConditionalElements(
  sink: ElementSink,
  node: Node,
  isConditional: boolean,
  isTemplate: boolean,
): boolean {
  if (ts.isConditionalExpression(node)) {
    collectElements(sink, node.condition, isConditional, isTemplate);
    collectElements(sink, node.whenTrue, true, isTemplate);
    collectElements(sink, node.whenFalse, true, isTemplate);
    return true;
  }
  if (ts.isBinaryExpression(node) && logicalOperators.has(node.operatorToken.kind)) {
    collectElements(sink, node.left, isConditional, isTemplate);
    collectElements(sink, node.right, true, isTemplate);
    return true;
  }
  return false;
}

// A Base UI style `render` prop takes an element template that the component fills with its own children and label,
// whether it is written as `render={<button />}`, as `{ render: <button /> }` in story args, or returned by a local
// function called as `render={owner()}`. Like any element passed as a prop, it renders only if the recipient uses it.
const renderSlotProp = 'render';
const renderSlotFactoriesByFile = new WeakMap<SourceFile, ReadonlySet<string>>();

function renderSlotFactoryNames(sourceFile: SourceFile): ReadonlySet<string> {
  const cached = renderSlotFactoriesByFile.get(sourceFile);
  if (cached) return cached;
  const names = new Set<string>();
  const visit = (node: Node): void => {
    if (ts.isJsxAttribute(node) && node.name.getText(sourceFile) === renderSlotProp) {
      const initializer = node.initializer;
      const value = initializer && ts.isJsxExpression(initializer) && initializer.expression;
      const call = value && unwrapExpression(value);
      if (call && ts.isCallExpression(call) && ts.isIdentifier(call.expression)) names.add(call.expression.text);
    }
    ts.forEachChild(node, visit);
  };
  if (sourceFile.text.includes(`${renderSlotProp}=`)) visit(sourceFile);
  renderSlotFactoriesByFile.set(sourceFile, names);
  return names;
}

function isRenderSlotFactory(sourceFile: SourceFile, node: Node): boolean {
  const isFunctionVariable =
    ts.isVariableDeclaration(node) &&
    !!node.initializer &&
    (ts.isArrowFunction(node.initializer) || ts.isFunctionExpression(node.initializer));
  if (!isFunctionVariable && !ts.isFunctionDeclaration(node)) return false;
  const name = node.name;
  return !!name && ts.isIdentifier(name) && renderSlotFactoryNames(sourceFile).has(name.text);
}

function isRenderSlotValue(sourceFile: SourceFile, node: Node): boolean {
  if (ts.isPropertyAssignment(node)) {
    const name = node.name;
    return (ts.isIdentifier(name) || ts.isStringLiteral(name)) && name.text === renderSlotProp;
  }
  return isRenderSlotFactory(sourceFile, node);
}

const listMappingMethods: ReadonlySet<string> = new Set(['map', 'flatMap']);

// A list-mapping callback, as in `items.map((item) => <li />)`, returns its elements as written; any other function in a
// JSX expression, such as a function child or a callback handed to an unknown helper, may be a render prop whose
// recipient fills in what it returns.
function isListMappingCallback(node: Node): boolean {
  const call = node.parent;
  return (
    ts.isCallExpression(call) &&
    call.arguments[0] === node &&
    ts.isPropertyAccessExpression(call.expression) &&
    listMappingMethods.has(call.expression.name.text)
  );
}

// Fragments and expression wrappers are transparent: the elements inside them belong to the nearest enclosing element.
function collectElements(sink: ElementSink, node: Node, isConditional: boolean, isTemplate: boolean): void {
  const { sourceFile, into } = sink;
  if (isElementNode(node)) {
    into.push(translateElement(sink, node, isConditional, isTemplate));
    return;
  }
  if (collectConditionalElements(sink, node, isConditional, isTemplate)) return;
  // A function produced inside a JSX expression may be called zero times, even when its enclosing element renders.
  const isJsxCallback =
    (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) &&
    ts.findAncestor(node, ts.isJsxExpression) !== undefined;
  const isRenderSlot = isRenderSlotValue(sourceFile, node);
  const childIsConditional = isConditional || isJsxCallback || isRenderSlot;
  const childIsTemplate = isTemplate || isRenderSlot || (isJsxCallback && !isListMappingCallback(node));
  ts.forEachChild(node, (child) => collectElements(sink, child, childIsConditional, childIsTemplate));
}

function jsxDocument(
  sourceFile: SourceFile,
  file: string,
  checker?: CheckerAdapter,
  componentElements?: ComponentElements,
): MarkupDocument {
  const roots: MarkupElement[] = [];
  collectElements({ sourceFile, into: roots, checker, componentElements }, sourceFile, false, false);
  return { file, roots, text: sourceFile.text };
}

export { jsxDocument };
