import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { bodyOf, declaredNameOf } from '../declarations.js';
import { unwrapAwaited as unwrap } from './literals.js';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import type {
  Expression,
  Identifier,
  Node,
  ObjectBindingPattern,
  ParameterDeclaration,
  SignatureDeclaration,
} from 'typescript';

const maximumAdvisoryPixels = 4096;
const diagnosticMethods = new Set(['debug', 'info', 'log', 'warn', 'error']);
// Embedded widgets accept resize, scroll and readiness messages from any host page; these effects reach no
// privileged action, navigation or HTML sink.
const styleDimensions = new Set(['height', 'width', 'minHeight', 'maxHeight', 'minWidth', 'maxWidth']);
const viewportMethods = new Set(['scrollIntoView', 'scrollTo', 'scrollBy', 'focus', 'blur']);
const stateSetter = /^set[A-Z]/;
const layoutState = /(?:Height|Width|Size|Dimensions?|Scroll\w*|Loading|Loaded|Ready|Open|Opened|Visible|Visibility)$/;
const pureMethods = new Set([
  'toISOString',
  'toString',
  'toFixed',
  'slice',
  'trim',
  'stringify',
  'round',
  'floor',
  'ceil',
  'min',
  'max',
]);
const pureGlobals = new Set(['Number', 'String', 'Boolean', 'Date']);

function defaultGlobal(node: Expression, name: string, checker: CheckerAdapter): boolean {
  return (
    ts.isIdentifier(node) &&
    node.text === name &&
    (checker
      .getSymbolAtLocation(node)
      ?.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile())) ??
      false)
  );
}

function member(node: Node) {
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return;
  const name = staticMemberName(node);
  if (name !== undefined) return { name, receiver: node.expression };
}

function mathArguments(node: Expression, name: string, checker: CheckerAdapter) {
  const call = ts.skipOuterExpressions(node);
  if (!ts.isCallExpression(call) || call.arguments.length !== 2) return;
  const method = member(call.expression);
  if (method?.name === name && defaultGlobal(method.receiver, 'Math', checker)) return call.arguments;
}

function dimensionInput(node: Expression, checker: CheckerAdapter) {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isTemplateExpression(value) || value.head.text !== '' || value.templateSpans.length !== 1) return;
  const [span] = value.templateSpans;
  if (span.literal.text !== 'px') return;
  const upper = mathArguments(span.expression, 'min', checker);
  if (!upper) return;
  const [cap, lower] = upper;
  if (!ts.isNumericLiteral(cap) || !(Number(cap.text) <= maximumAdvisoryPixels)) return;
  const minimum = mathArguments(lower, 'max', checker);
  if (!minimum) return;
  const [floor, conversion] = minimum;
  if (!ts.isNumericLiteral(floor) || Number(floor.text) !== 0 || !ts.isCallExpression(conversion)) return;
  if (conversion.arguments.length === 1 && defaultGlobal(conversion.expression, 'Number', checker))
    return conversion.arguments[0];
}

function iframeDimension(node: Expression, checker: CheckerAdapter) {
  const dimension = member(node);
  if (dimension?.name !== 'height' && dimension?.name !== 'width') return false;
  const style = member(dimension.receiver);
  if (style?.name !== 'style' || !ts.isIdentifier(style.receiver)) return false;
  const symbol = checker.getTypeAtLocation(style.receiver).getSymbol();
  return symbol?.declarations?.some(
    (declaration) =>
      declaredNameOf(declaration) === 'HTMLIFrameElement' && isDefaultLibrary(checker, declaration.getSourceFile()),
  );
}

function recordDataBinding(pattern: ObjectBindingPattern, checker: CheckerAdapter, values: Set<SymbolAdapter>) {
  // Restrict this to a single static data property. Defaults and other reads may have their own effects.
  if (pattern.elements.length !== 1) return false;
  const [property] = pattern.elements;
  const name = property.propertyName ?? property.name;
  if (property.initializer || property.dotDotDotToken || !ts.isIdentifier(property.name)) return false;
  if (!(ts.isIdentifier(name) || ts.isStringLiteral(name)) || name.text !== 'data') return false;
  const symbol = checker.getSymbolAtLocation(property.name);
  if (!symbol) return false;
  values.add(symbol);
  return true;
}

function messageEffectAdvisory(handler: SignatureDeclaration, checker: CheckerAdapter): string | undefined {
  const body = bodyOf(handler);
  const [parameter] = handler.parameters;
  if (!body || handler.parameters.length !== 1 || parameter.initializer || parameter.dotDotDotToken) return;

  const dataBindings = new Set<SymbolAdapter>();
  const pixelBindings = new Set<SymbolAdapter>();
  const event = ts.isIdentifier(parameter.name) ? checker.getSymbolAtLocation(parameter.name) : undefined;
  if (
    !event &&
    (!ts.isObjectBindingPattern(parameter.name) || !recordDataBinding(parameter.name, checker, dataBindings))
  )
    return;

  let logs = false;
  let resizes = false;
  let widget = false;

  function isEvent(node: Node): boolean {
    return event !== undefined && ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === event;
  }

  function isMessageData(node: Expression): boolean {
    const value = ts.skipOuterExpressions(node);
    if (ts.isIdentifier(value)) {
      const symbol = checker.getSymbolAtLocation(value);
      return symbol !== undefined && dataBindings.has(symbol);
    }
    const access = member(value);
    return !!access && ((access.name === 'data' && isEvent(access.receiver)) || isMessageData(access.receiver));
  }

  function isReadOnlyValue(node: Expression): boolean {
    const value = ts.skipOuterExpressions(node);
    switch (value.kind) {
      case ts.SyntaxKind.TrueKeyword:
      case ts.SyntaxKind.FalseKeyword:
      case ts.SyntaxKind.NullKeyword:
        return true;
    }
    if (ts.isStringLiteralLike(value) || ts.isNumericLiteral(value)) return true;
    if (ts.isTypeOfExpression(value)) return isMessageData(value.expression);
    if (ts.isBinaryExpression(value)) {
      const operator = value.operatorToken.kind;
      return (
        (operator === ts.SyntaxKind.EqualsEqualsEqualsToken ||
          operator === ts.SyntaxKind.ExclamationEqualsEqualsToken) &&
        isReadOnlyValue(value.left) &&
        isReadOnlyValue(value.right)
      );
    }
    return isMessageData(value);
  }

  function isBoundedSize(node: Expression): boolean {
    const value = ts.skipOuterExpressions(node);
    if (ts.isIdentifier(value)) {
      const symbol = checker.getSymbolAtLocation(value);
      return symbol !== undefined && pixelBindings.has(symbol);
    }
    const input = dimensionInput(value, checker);
    return input !== undefined && isReadOnlyValue(input);
  }

  // No assignment, update or call beyond pure built-ins; an updater callback passed to a setter must be pure too.
  function isPure(node: Node): boolean {
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    )
      return false;
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
    )
      return false;
    if (ts.isDeleteExpression(node) || ts.isAwaitExpression(node) || ts.isTaggedTemplateExpression(node)) return false;
    if (ts.isCallExpression(node) || ts.isNewExpression(node)) {
      const callee = ts.skipOuterExpressions(node.expression);
      const method = member(callee);
      const pure = method
        ? pureMethods.has(method.name)
        : ts.isIdentifier(callee) && pureGlobals.has(callee.text) && defaultGlobal(callee, callee.text, checker);
      if (!pure) return false;
    }
    return !ts.forEachChild(node, (child) => (isPure(child) ? undefined : true));
  }

  function readsData(node: Node): boolean {
    if (ts.isExpression(node) && isMessageData(node)) return true;
    return Boolean(ts.forEachChild(node, (child) => (readsData(child) ? true : undefined)));
  }

  // A state setter for layout or loading state, or a scroll or focus call that takes no message data. A setter
  // that collects messages grows without bound, so it is not a widget effect.
  function widgetCall(call: Expression): boolean {
    if (!ts.isCallExpression(call) || !call.arguments.every(isPure)) return false;
    const callee = ts.skipOuterExpressions(call.expression);
    if (ts.isIdentifier(callee) && stateSetter.test(callee.text)) return layoutState.test(callee.text);
    const method = member(callee);
    return method !== undefined && viewportMethods.has(method.name) && !readsData(call);
  }

  function isStyleDimension(node: Expression): boolean {
    const dimension = member(node);
    return !!dimension && styleDimensions.has(dimension.name) && member(dimension.receiver)?.name === 'style';
  }

  function recordDeclaration(node: Node): boolean {
    if (!ts.isVariableDeclaration(node) || !node.initializer) return false;
    if (ts.isObjectBindingPattern(node.name))
      return isEvent(node.initializer) && recordDataBinding(node.name, checker, dataBindings);
    if (!ts.isIdentifier(node.name)) return false;
    const symbol = checker.getSymbolAtLocation(node.name);
    if (!symbol) return false;
    if (isBoundedSize(node.initializer)) {
      pixelBindings.add(symbol);
      return true;
    }
    if (!isPure(node.initializer)) return false;
    // A value computed from the message is message data for every later check.
    if (readsData(node.initializer)) dataBindings.add(symbol);
    return true;
  }

  function advisoryExpression(node: Expression): boolean {
    const expression = ts.skipOuterExpressions(node);
    if (ts.isCallExpression(expression)) {
      const method = member(expression.expression);
      if (
        method &&
        diagnosticMethods.has(method.name) &&
        defaultGlobal(method.receiver, 'console', checker) &&
        expression.arguments.every(isReadOnlyValue)
      ) {
        logs = true;
        return true;
      }
      if (!widgetCall(expression)) return false;
      widget = true;
      return true;
    }
    if (!ts.isBinaryExpression(expression) || expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
    if (iframeDimension(expression.left, checker) && isBoundedSize(expression.right)) {
      resizes = true;
      return true;
    }
    if (!isStyleDimension(expression.left) || !isPure(expression.right)) return false;
    widget = true;
    return true;
  }

  // Unknown statements and nested effects keep the existing default classification.
  function advisoryNode(node: Node): boolean {
    if (ts.isBlock(node)) return node.statements.every(advisoryNode);
    if (ts.isIfStatement(node))
      return (
        isReadOnlyValue(node.expression) &&
        advisoryNode(node.thenStatement) &&
        (!node.elseStatement || advisoryNode(node.elseStatement))
      );
    if (ts.isReturnStatement(node)) return !node.expression;
    if (ts.isVariableStatement(node))
      return (
        Boolean(node.declarationList.flags & ts.NodeFlags.Const) &&
        node.declarationList.declarations.every(recordDeclaration)
      );
    if (ts.isExpressionStatement(node)) return advisoryExpression(node.expression);
    return ts.isExpression(node) && advisoryExpression(node);
  }

  if (!advisoryNode(body)) return;
  if (widget)
    return 'This listener only updates widget layout, scroll position or loading state, which reach no privileged action, navigation or HTML sink.';
  if (resizes && logs) return 'This listener only updates a bounded layout dimension and records diagnostic output.';
  if (resizes) return 'This listener only updates a bounded layout dimension.';
  if (logs) return 'This listener only records diagnostic output.';
}

function messageHandler(expression: Expression, checker: CheckerAdapter): SignatureDeclaration | undefined {
  const node = unwrap(expression);
  if (ts.isFunctionLike(node)) return node;
  const symbolNode = ts.isPropertyAccessExpression(node) ? node.name : node;
  const declaration = checker.getSymbolAtLocation(symbolNode)?.valueDeclaration;
  if (!declaration) return;
  const handler = ts.isVariableDeclaration(declaration) ? unwrap(declaration.initializer) : declaration;
  return handler && ts.isFunctionLike(handler) ? handler : undefined;
}

function hasStableMessageHandler(expression: Expression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return true;
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  return (
    declaration !== undefined &&
    ts.isVariableDeclaration(declaration) &&
    Boolean(declaration.parent.flags & ts.NodeFlags.Const)
  );
}

function bindingMembers(pattern: ObjectBindingPattern) {
  return pattern.elements.map((element) => (element.propertyName ?? element.name).getText());
}

// Members read from the event at one use, or undefined when the event itself escapes (passed on or
// aliased).
function membersUsed(use: Node): string[] | undefined {
  const parent = use.parent;
  // A computed key may name the sender check, so it falls through and counts as the event escaping.
  const access = member(parent);
  if (access?.receiver === use) return [access.name];
  if (ts.isVariableDeclaration(parent) && ts.isObjectBindingPattern(parent.name)) return bindingMembers(parent.name);
}

function eventUses(handler: SignatureDeclaration, parameter: ParameterDeclaration, checker: CheckerAdapter) {
  const parameterSymbol = checker.getSymbolAtLocation(parameter.name);
  const uses: Identifier[] = [];
  const body = bodyOf(handler);
  if (!body) return uses;
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === parameterSymbol) uses.push(node);
    ts.forEachChild(node, visit);
  })(body);
  return uses.filter((use) => use !== parameter.name);
}

function eventMembers(
  handler: SignatureDeclaration,
  checker: CheckerAdapter,
  eventIndex: number,
): { members: string[]; escapes: boolean } {
  const parameter = handler.parameters[eventIndex];
  if (!parameter) return { members: [], escapes: false };
  if (ts.isObjectBindingPattern(parameter.name)) return { members: bindingMembers(parameter.name), escapes: false };
  const usedMembers = eventUses(handler, parameter, checker).map(membersUsed);
  return { members: usedMembers.flatMap((members) => members ?? []), escapes: usedMembers.includes(undefined) };
}

// A handler passes when it checks who sent the message (`origin` or `source`) or hands the event to
// another function.
function readsMessageWithoutSenderCheck(handler: SignatureDeclaration, checker: CheckerAdapter, eventIndex = 0) {
  if (!bodyOf(handler)) return false;
  const { members, escapes } = eventMembers(handler, checker, eventIndex);
  return members.includes('data') && !escapes && !members.includes('origin') && !members.includes('source');
}

function assessMessageListener(expression: Expression, checker: CheckerAdapter): { advisory?: string } | undefined {
  const handler = messageHandler(expression, checker);
  if (!handler || !readsMessageWithoutSenderCheck(handler, checker)) return;
  return {
    advisory: hasStableMessageHandler(expression, checker) ? messageEffectAdvisory(handler, checker) : undefined,
  };
}

// An Angular `@HostListener('window:message', [...])` method, given the parameter that receives the
// event. A method is never rebound, so its effects can be read like a stable listener's.
function assessMessageMethod(handler: SignatureDeclaration, checker: CheckerAdapter, eventIndex: number) {
  if (!readsMessageWithoutSenderCheck(handler, checker, eventIndex)) return;
  return { advisory: eventIndex === 0 ? messageEffectAdvisory(handler, checker) : undefined };
}

export { assessMessageListener, assessMessageMethod };
