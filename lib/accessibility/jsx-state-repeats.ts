// Detects wrappers whose click only repeats a state change that a nested child already performs.
import { ts } from '../shared/analysis/compiler.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  BindingElement,
  Expression,
  Identifier,
  JsxAttribute,
  JsxElement,
  JsxSelfClosingElement,
  Node,
} from 'typescript';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { identifiersByName, importedMember, symbolOf } from '../shared/analysis/ast-semantics.js';
import { staticExpressionText, unwrapExpression } from './jsx-attribute-value.js';

export type JsxElementNode = JsxElement | JsxSelfClosingElement;

export function isElementNode(node: Node): node is JsxElementNode {
  return ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node);
}

export function inlineHandler(attribute: JsxAttribute) {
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

// The state binding of a `const [state, setState] = useState(...)` setter imported from React.
function useStateBinding(setter: BindingElement, checker: CheckerAdapter) {
  if (!ts.isArrayBindingPattern(setter.parent) || setter.parent.elements[1] !== setter) return;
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
  return state.name;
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
  const state = useStateBinding(setter, checker);
  return state && { setter, state };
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
export function repeatsChildStateChange(node: JsxElement, checker: CheckerAdapter): boolean {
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

interface SetterCall {
  setter: BindingElement;
  argument: Expression;
}

function setterCall(expression: Expression, checker: CheckerAdapter): SetterCall | undefined {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression) || call.arguments.length !== 1) return;
  const setter = checker.getSymbolAtLocation(call.expression)?.valueDeclaration;
  if (!setter || !ts.isBindingElement(setter) || !useStateBinding(setter, checker)) return;
  return { setter, argument: call.arguments[0] };
}

// A handler written inline, or as a const arrow function in the same file, that makes only one state setter call.
function singleSetterCall(expression: Expression, checker: CheckerAdapter): SetterCall | undefined {
  let handler = unwrapExpression(expression);
  if (ts.isIdentifier(handler)) {
    const declaration = checker.getSymbolAtLocation(handler)?.valueDeclaration;
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
      !declaration.initializer
    )
      return;
    handler = unwrapExpression(declaration.initializer);
  }
  if ((!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) || handler.asteriskToken) return;
  if (handler.parameters.length > 0) return;
  const { body } = handler;
  if (!ts.isBlock(body)) return setterCall(body, checker);
  const [statement] = body.statements;
  return body.statements.length === 1 && ts.isExpressionStatement(statement)
    ? setterCall(statement.expression, checker)
    : undefined;
}

function pureIdentifiers(expression: Expression): Identifier[] | undefined {
  const identifiers: Identifier[] = [];
  let pure = true;
  (function visit(node: Node): void {
    if (
      ts.isCallExpression(node) ||
      ts.isNewExpression(node) ||
      (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    )
      pure = false;
    else if (ts.isIdentifier(node)) identifiers.push(node);
    else ts.forEachChild(node, visit);
  })(expression);
  return pure ? identifiers : undefined;
}

function sameArgument(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  if (left.getText() !== right.getText()) return false;
  const leftIdentifiers = pureIdentifiers(left);
  const rightIdentifiers = pureIdentifiers(right);
  return (
    !!leftIdentifiers &&
    !!rightIdentifiers &&
    leftIdentifiers.length === rightIdentifiers.length &&
    leftIdentifiers.every((identifier, index) => {
      const symbol = symbolOf(identifier, checker);
      return !!symbol && symbol === symbolOf(rightIdentifiers[index], checker);
    })
  );
}

const textInputTags: ReadonlySet<string> = new Set(['input', 'textarea']);

function textInputsIn(node: Node, found: JsxElementNode[] = []): JsxElementNode[] {
  ts.forEachChild(node, (child) => {
    if (isElementNode(child)) {
      const opening = ts.isJsxElement(child) ? child.openingElement : child;
      if (textInputTags.has(opening.tagName.getText())) found.push(child);
    }
    textInputsIn(child, found);
  });
  return found;
}

// A wrapper whose click only enters an editing state that its sole nested text field already enters on focus.
// The field must set the same state to the same value after any spread, so the spread cannot replace the handler.
export function inputRepeatsClick(node: JsxElement, checker: CheckerAdapter): boolean {
  const click = node.openingElement.attributes.properties.find(
    (prop): prop is JsxAttribute => ts.isJsxAttribute(prop) && prop.name.getText() === 'onClick',
  );
  const clicked = click?.initializer && ts.isJsxExpression(click.initializer) && click.initializer.expression;
  const action = clicked ? singleSetterCall(clicked, checker) : undefined;
  if (!action) return false;
  const candidates = textInputsIn(node);
  if (candidates.length !== 1) return false;
  const input = candidates[0];
  const opening = ts.isJsxElement(input) ? input.openingElement : input;
  const properties = opening.attributes.properties;
  const focusIndex = properties.findIndex((prop) => ts.isJsxAttribute(prop) && prop.name.getText() === 'onFocus');
  if (focusIndex < 0 || properties.findLastIndex(ts.isJsxSpreadAttribute) > focusIndex) return false;
  const focusAttribute = properties[focusIndex];
  const focus = ts.isJsxAttribute(focusAttribute) ? inlineHandler(focusAttribute) : undefined;
  if (!focus || focus.asteriskToken) return false;
  const { body } = focus;
  const calls = ts.isBlock(body)
    ? body.statements.filter(ts.isExpressionStatement).map(({ expression }) => setterCall(expression, checker))
    : [setterCall(body, checker)];
  if (!calls.some((call) => call?.setter === action.setter && sameArgument(call.argument, action.argument, checker)))
    return false;
  const disabled = properties.find((prop) => ts.isJsxAttribute(prop) && prop.name.getText() === 'disabled');
  if (!disabled || !ts.isJsxAttribute(disabled)) return true;
  // A disabled field is only equivalent when the click value depends on the same flag.
  const flag = disabled.initializer && ts.isJsxExpression(disabled.initializer) && disabled.initializer.expression;
  const flagSymbol = flag && ts.isIdentifier(flag) ? symbolOf(flag, checker) : undefined;
  return (
    !!flagSymbol &&
    (pureIdentifiers(action.argument) ?? []).some((identifier) => symbolOf(identifier, checker) === flagSymbol)
  );
}
