// Translates the JSX of a TypeScript or JavaScript source file into the element model.
import { ts } from '../performance/engine/compiler.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  Expression,
  JsxAttribute,
  JsxAttributeLike,
  JsxElement,
  JsxSelfClosingElement,
  Node,
  ParameterDeclaration,
  SourceFile,
  SyntaxKind,
} from 'typescript';
import { intrinsicTagPattern, keyboardHandlerNames } from './markup.js';
import type { MarkupAttribute, MarkupAttributeValue, MarkupDocument, MarkupElement } from './markup.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import { decodeCharacterReferences } from './template-binding-scope.js';

const htmlNameByJsxProp: Readonly<Record<string, string>> = { htmlFor: 'for', className: 'class' };
// Buttons, and the icon elements whose emptiness decides a button's name.
const textTrackedTags: ReadonlySet<string> = new Set(['button', 'i', 'span']);

type JsxElementNode = JsxElement | JsxSelfClosingElement;

function isElementNode(node: Node): node is JsxElementNode {
  return ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node);
}

function htmlAttributeName(jsxName: string): string {
  const name = htmlNameByJsxProp[jsxName] ?? jsxName.toLowerCase();
  const bubbling = name.endsWith('capture') ? name.slice(0, -'capture'.length) : name;
  return keyboardHandlerNames.has(bubbling) ? bubbling : name;
}

function unwrapExpression(expression: Expression): Expression {
  return ts.isParenthesizedExpression(expression) ? unwrapExpression(expression.expression) : expression;
}

function staticExpressionText(expression: Expression): string | undefined {
  const inner = unwrapExpression(expression);
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner) || ts.isNumericLiteral(inner)) {
    return inner.text;
  }
  const isNegatedNumber =
    ts.isPrefixUnaryExpression(inner) &&
    inner.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(inner.operand);
  return isNegatedNumber ? `-${inner.operand.text}` : undefined;
}

const nativeBooleans = new Set(['autoplay', 'controls', 'disabled', 'hidden', 'inert', 'muted', 'open', 'readonly']);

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
  // Native boolean false is omitted below; ARIA booleans are serialized as explicit tokens.
  if (unwrapExpression(initializer.expression).kind === ts.SyntaxKind.TrueKeyword) {
    return { kind: 'static', text: 'true' };
  }
  if (name.startsWith('aria-') && unwrapExpression(initializer.expression).kind === ts.SyntaxKind.FalseKeyword)
    return { kind: 'static', text: 'false' };
  const text = staticExpressionText(initializer.expression);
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

const propagationOnlyCalls: ReadonlySet<string> = new Set(['stopPropagation', 'preventDefault']);

function isPropagationOnlyCall(statement: Node): boolean {
  if (!ts.isExpressionStatement(statement) && !ts.isCallExpression(statement)) return false;
  const call = ts.isExpressionStatement(statement) ? statement.expression : statement;
  return (
    ts.isCallExpression(call) &&
    ts.isPropertyAccessExpression(call.expression) &&
    propagationOnlyCalls.has(call.expression.name.text)
  );
}

function inlineHandler(attribute: JsxAttribute) {
  const initializer = attribute.initializer;
  if (!initializer || !ts.isJsxExpression(initializer) || !initializer.expression) return;
  const handler = unwrapExpression(initializer.expression);
  if (ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) return handler;
}

// `onClick={(event) => event.stopPropagation()}` keeps a click inside a panel from reaching a backdrop, and an empty
// `onClick={() => {}}` does nothing; neither is a way to activate the element, so both are left out of the model like a
// missing handler.
function isPropagationOnlyHandler(attribute: JsxAttribute): boolean {
  const handler = inlineHandler(attribute);
  if (!handler) return false;
  if (!ts.isBlock(handler.body)) return isPropagationOnlyCall(handler.body);
  const { statements } = handler.body;
  return statements.every(isPropagationOnlyCall);
}

function isNonActivatingKeyExpression(
  expression: Expression,
  event: string | undefined,
  checker: CheckerAdapter | undefined,
): boolean {
  let value = ts.skipOuterExpressions(expression);
  while (ts.isVoidExpression(value)) value = ts.skipOuterExpressions(value.expression);
  if (
    staticExpressionText(value) !== undefined ||
    ts.isBigIntLiteral(value) ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    (checker && isUnshadowedGlobal(value, 'undefined', checker))
  )
    return true;
  if (!event || !ts.isCallExpression(value) || value.arguments.length !== 0) return false;
  const method = value.expression;
  return (
    ts.isPropertyAccessExpression(method) &&
    ts.isIdentifier(method.expression) &&
    method.expression.text === event &&
    propagationOnlyCalls.has(method.name.text)
  );
}

function isNonActivatingKeyboardHandler(attribute: JsxAttribute, checker: CheckerAdapter | undefined): boolean {
  const handler = inlineHandler(attribute);
  // Parameter defaults and destructuring can do work even with an empty body.
  if (!handler?.parameters.every((parameter) => ts.isIdentifier(parameter.name) && !parameter.initializer))
    return false;
  const first = handler.parameters[0];
  const event = first && !first.dotDotDotToken && ts.isIdentifier(first.name) ? first.name.text : undefined;
  if (!ts.isBlock(handler.body)) return isNonActivatingKeyExpression(handler.body, event, checker);
  return handler.body.statements.every(
    (statement) =>
      ts.isEmptyStatement(statement) ||
      (ts.isExpressionStatement(statement) && isNonActivatingKeyExpression(statement.expression, event, checker)) ||
      (ts.isReturnStatement(statement) &&
        (!statement.expression || isNonActivatingKeyExpression(statement.expression, event, checker))),
  );
}

function isOmittedJsxAttribute(attribute: JsxAttribute, checker: CheckerAdapter | undefined): boolean {
  const initializer = attribute.initializer;
  if (!initializer) return true;
  if (!ts.isJsxExpression(initializer) || !initializer.expression) return false;
  const value = unwrapExpression(initializer.expression);
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    ts.isVoidExpression(value) ||
    (checker !== undefined &&
      ts.isIdentifier(value) &&
      value.text === 'undefined' &&
      (checker.getSymbolAtLocation(value)?.declarations ?? []).every(
        (declaration) => declaration.getSourceFile().isDeclarationFile,
      ))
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
    const initializer = attribute.initializer;
    if (
      nativeBooleans.has(name) &&
      initializer &&
      ts.isJsxExpression(initializer) &&
      initializer.expression &&
      unwrapExpression(initializer.expression).kind === ts.SyntaxKind.FalseKeyword
    )
      continue;
    if (name === 'onclick' && (isOmittedJsxAttribute(attribute, checker) || isPropagationOnlyHandler(attribute)))
      continue;
    if (
      keyboardHandlerNames.has(name) &&
      (isOmittedJsxAttribute(attribute, checker) || isNonActivatingKeyboardHandler(attribute, checker))
    )
      continue;
    if (name === 'autoplay' && isFalsyAutoplay(attribute)) continue;
    if ((name === 'alt' || name === 'title') && isOmittedJsxAttribute(attribute, checker)) continue;
    attributes.push({ name, value: attributeValue(attribute, name), ...position(sourceFile, attribute.name) });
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
  sourceFile: SourceFile,
  node: JsxElementNode,
  isConditional: boolean,
  isTemplate: boolean,
  checker: CheckerAdapter | undefined,
): MarkupElement {
  const opening = ts.isJsxElement(node) ? node.openingElement : node;
  const children = ts.isJsxElement(node) ? node.children : [];
  const tagName = opening.tagName.getText(sourceFile);
  const { attributes, hasSpreadAttributes } = translateAttributes(sourceFile, opening.attributes.properties, checker);
  const nested: MarkupElement[] = [];
  const nestedSink: ElementSink = { sourceFile, into: nested, checker };
  // A JSX element passed as a prop is rendered only if its recipient uses the prop.
  for (const attribute of opening.attributes.properties) collectElements(nestedSink, attribute, true, true);
  for (const child of children) collectElements(nestedSink, child, false, false);
  const staticText = tagName === 'a' || tagName === 'title' ? staticChildText(children) : undefined;
  return {
    tagName,
    isIntrinsic: intrinsicTagPattern.test(tagName),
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

const logicalOperators: ReadonlySet<SyntaxKind> = new Set([
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
]);

// Where collected elements go: the file being read, the list they are appended to, and the optional type checker.
interface ElementSink {
  sourceFile: SourceFile;
  into: MarkupElement[];
  checker: CheckerAdapter | undefined;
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
  const { sourceFile, into, checker } = sink;
  if (isElementNode(node)) {
    into.push(translateElement(sourceFile, node, isConditional, isTemplate, checker));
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

function jsxDocument(sourceFile: SourceFile, file: string, checker?: CheckerAdapter): MarkupDocument {
  const roots: MarkupElement[] = [];
  collectElements({ sourceFile, into: roots, checker }, sourceFile, false, false);
  return { file, roots, text: sourceFile.text };
}

export { jsxDocument };
