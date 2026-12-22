import type {
  ClassDeclaration,
  Expression,
  Identifier,
  JsxOpeningElement,
  JsxOpeningLikeElement,
  Node,
  ParameterDeclaration,
  Statement,
} from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { importedFrom } from '../security/bindings.js';
import type { CheckerAdapter, ProgramAdapter } from '../shared/types.js';
import { walkNodes } from '../reliability/walk.js';

const child = Symbol('forwarded child');
const unknown = Symbol('unknown');
const wrapperDepthLimit = 12;
const nodeBudget = 3500;
const containers = new Set(['article', 'aside', 'div', 'footer', 'header', 'main', 'nav', 'section']);
const potentialVisibilityAttributes = new Set([
  'hidden',
  'aria-hidden',
  'inert',
  'style',
  'popover',
  'dangerouslySetInnerHTML',
]);
type Value = boolean | null | undefined | typeof child | typeof unknown | Props;
type Props = ReadonlyMap<string, Value>;
interface Environment {
  bindings: Map<Node, Value>;
  instance?: Props;
}
type ProviderContract = (tag: Identifier, checker: CheckerAdapter) => boolean;

function componentDeclaration(tag: Identifier, checker: CheckerAdapter): Node | undefined {
  let symbol = checker.getSymbolAtLocation(tag);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

function staticPropertyName(node: Node): string | undefined {
  return ts.isIdentifier(node) || ts.isStringLiteral(node) ? node.text : undefined;
}

function propertyValue(owner: Value, name: string): Value {
  return owner instanceof Map ? owner.get(name) : unknown;
}

function booleanValue(value: Value): boolean | typeof unknown {
  return value === unknown ? unknown : Boolean(value);
}

function identifierValue(identifier: Identifier, env: Environment, checker: CheckerAdapter): Value {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  return declaration && env.bindings.has(declaration) ? env.bindings.get(declaration) : unknown;
}

function valueOf(expression: Expression, env: Environment, checker: CheckerAdapter): Value {
  const node = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(node)) return identifierValue(node, env, checker);
  if (node.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (node.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (node.kind === ts.SyntaxKind.NullKeyword) return null;
  if (node.kind === ts.SyntaxKind.ThisKeyword) return env.instance ?? unknown;
  if (ts.isPropertyAccessExpression(node) && !node.questionDotToken)
    return propertyValue(valueOf(node.expression, env, checker), node.name.text);
  if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.ExclamationToken) {
    const operand = booleanValue(valueOf(node.operand, env, checker));
    return operand === unknown ? unknown : !operand;
  }
  if (!ts.isBinaryExpression(node)) return unknown;
  const left = valueOf(node.left, env, checker);
  const operator = node.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken && booleanValue(left) === false) return left;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken && booleanValue(left) === true)
    return valueOf(node.right, env, checker);
  const right = valueOf(node.right, env, checker);
  if (left === unknown || right === unknown) return unknown;
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken) return left === right;
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken) return left !== right;
  return unknown;
}

function bindProps(parameter: ParameterDeclaration, props: Props, checker: CheckerAdapter): Environment | undefined {
  const bindings = new Map<Node, Value>();
  if (parameter.dotDotDotToken || parameter.initializer) return;
  if (ts.isIdentifier(parameter.name)) return { bindings: new Map([[parameter, props]]) };
  if (!ts.isObjectBindingPattern(parameter.name)) return;
  const rest = new Map(props);
  for (const part of parameter.name.elements) {
    if (!ts.isIdentifier(part.name)) return;
    if (part.dotDotDotToken) {
      bindings.set(part, new Map(rest));
      continue;
    }
    const name = staticPropertyName(part.propertyName ?? part.name);
    if (name === undefined) return;
    const value = rest.get(name);
    rest.delete(name);
    bindings.set(
      part,
      value === undefined && part.initializer ? valueOf(part.initializer, { bindings }, checker) : value,
    );
  }
  return { bindings };
}

function hasExplicitJsxChild(node: Node): boolean {
  if (ts.isJsxText(node)) return !!node.text.trim() || (!!node.text && !/[\r\n]/.test(node.text));
  return !ts.isJsxExpression(node) || !!node.expression;
}

function hasExternalDefaults(component: Node, checker: CheckerAdapter): boolean {
  if (!component.getSourceFile().text.includes('defaultProps')) return false;
  let found = false;
  let remaining = nodeBudget;
  walkNodes(component.getSourceFile(), (node) => {
    if (--remaining <= 0) return (found = true);
    if (!ts.isPropertyAccessExpression(node) || node.name.text !== 'defaultProps' || !ts.isIdentifier(node.expression))
      return;
    if (componentDeclaration(node.expression, checker) === component) return (found = true);
  });
  return found;
}

function renderSlot(node: Node): boolean {
  const outer = node.parent;
  if (ts.isReturnStatement(outer)) return outer.expression === node;
  if (ts.isArrowFunction(outer)) return outer.body === node;
  if (ts.isJsxExpression(outer)) return !ts.isJsxAttribute(outer.parent) || outer.parent.name.getText() === 'children';
  if (ts.isConditionalExpression(outer))
    return (outer.whenTrue === node || outer.whenFalse === node) && renderSlot(outer);
  return ts.isParenthesizedExpression(outer) && renderSlot(outer);
}

function isUnsafePropRead(read: Node): boolean {
  const parent = read.parent;
  return (
    ts.isElementAccessExpression(parent) ||
    ts.isDeleteExpression(parent) ||
    ts.isPostfixUnaryExpression(parent) ||
    (ts.isPrefixUnaryExpression(parent) && parent.operator !== ts.SyntaxKind.ExclamationToken) ||
    (ts.isBinaryExpression(parent) &&
      parent.left === read &&
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment)
  );
}

function writesKnownBinding(node: Node, env: Environment, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(node) || !ts.isAssignmentTarget(node)) return false;
  const binding = checker.getSymbolAtLocation(node)?.valueDeclaration;
  return !!binding && env.bindings.has(binding);
}

function referencesAreSafe(body: Node, env: Environment, checker: CheckerAdapter): boolean {
  let safe = true;
  let remaining = nodeBudget;
  walkNodes(body, (node) => {
    if (--remaining <= 0) safe = false;
    if (!safe) return true;
    if (!ts.isIdentifier(node) && node.kind !== ts.SyntaxKind.ThisKeyword) return;
    if (ts.isIdentifier(node) && ts.isPropertyAccessExpression(node.parent) && node.parent.name === node) return;
    if (writesKnownBinding(node, env, checker)) {
      safe = false;
      return;
    }
    const value = ts.isIdentifier(node) ? identifierValue(node, env, checker) : env.instance;
    if (value === child) {
      safe = renderSlot(node);
      return;
    }
    if (!(value instanceof Map)) return;
    // Keep the whole prop object out of arbitrary calls, aliases and writes.
    if (ts.isJsxSpreadAttribute(node.parent)) return;
    let read = node;
    while (ts.isPropertyAccessExpression(read.parent) && read.parent.expression === read) read = read.parent;
    if (!ts.isPropertyAccessExpression(read)) {
      safe = false;
      return;
    }
    if (valueOf(read, env, checker) === child) {
      safe = renderSlot(read);
      return;
    }
    if (isUnsafePropRead(read)) safe = false;
  });
  return safe;
}

function reactComponentClass(component: ClassDeclaration, checker: CheckerAdapter): boolean {
  const bases = component.heritageClauses?.find(({ token }) => token === ts.SyntaxKind.ExtendsKeyword)?.types;
  if (bases?.length !== 1) return false;
  const base = bases[0].expression;
  if (ts.isPropertyAccessExpression(base) && base.name.text === 'Component') {
    const binding = importedFrom(base.expression, checker);
    return binding?.module === 'react' && (binding.exported === 'default' || binding.exported === '*');
  }
  const binding = importedFrom(base, checker);
  return binding?.module === 'react' && binding.exported === 'Component';
}

function firstRender(component: ClassDeclaration, props: Props, checker: CheckerAdapter) {
  if (
    !reactComponentClass(component, checker) ||
    component.members.some(
      (member) =>
        !ts.isConstructorDeclaration(member) &&
        !(
          ts.isMethodDeclaration(member) &&
          ['render', 'componentDidCatch'].includes(staticPropertyName(member.name) ?? '')
        ),
    )
  )
    return;
  const constructor = component.members.find(ts.isConstructorDeclaration);
  const constructorBody = constructor?.body?.statements;
  const render = component.members.find(
    (member) => ts.isMethodDeclaration(member) && staticPropertyName(member.name) === 'render',
  );
  if (
    constructor?.parameters.length !== 1 ||
    constructorBody?.length !== 2 ||
    !render ||
    !ts.isMethodDeclaration(render) ||
    !render.body ||
    render.parameters.length
  )
    return;
  const [superCall, initialize] = constructorBody;
  const parameter = constructor.parameters[0];
  if (
    !ts.isExpressionStatement(superCall) ||
    !ts.isCallExpression(superCall.expression) ||
    superCall.expression.expression.kind !== ts.SyntaxKind.SuperKeyword ||
    superCall.expression.arguments.length !== 1 ||
    checker.getSymbolAtLocation(superCall.expression.arguments[0])?.valueDeclaration !== parameter ||
    !ts.isExpressionStatement(initialize) ||
    !ts.isBinaryExpression(initialize.expression)
  )
    return;
  const { left, right, operatorToken } = initialize.expression;
  if (
    operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !ts.isPropertyAccessExpression(left) ||
    left.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    left.name.text !== 'state' ||
    !ts.isObjectLiteralExpression(right)
  )
    return;
  const state = new Map<string, Value>();
  for (const property of right.properties) {
    if (!ts.isPropertyAssignment(property)) return;
    const name = staticPropertyName(property.name);
    if (name === undefined || property.initializer.kind !== ts.SyntaxKind.NullKeyword || state.has(name)) return;
    state.set(name, null);
  }
  return {
    body: render.body,
    env: {
      bindings: new Map(),
      instance: new Map<string, Value>([
        ['props', props],
        ['state', state],
      ]),
    },
  };
}

class ChildForwardingProof {
  private remaining = nodeBudget;
  private readonly checker: CheckerAdapter;
  private readonly provider: ProviderContract;

  constructor(checker: CheckerAdapter, provider: ProviderContract) {
    this.checker = checker;
    this.provider = provider;
  }

  openingProps(opening: JsxOpeningLikeElement, env: Environment, carriesChild: boolean): Props | undefined {
    const props = new Map<string, Value>();
    for (const attribute of opening.attributes.properties) {
      if (ts.isJsxSpreadAttribute(attribute)) {
        const spread = valueOf(attribute.expression, env, this.checker);
        if (!(spread instanceof Map) || [...spread.keys()].some((name) => potentialVisibilityAttributes.has(name)))
          return;
        for (const [name, value] of spread) props.set(name, value);
        continue;
      }
      const name = attribute.name.getText();
      const value = attribute.initializer;
      if (potentialVisibilityAttributes.has(name)) return;
      props.set(
        name,
        !value
          ? true
          : ts.isJsxExpression(value) && value.expression
            ? valueOf(value.expression, env, this.checker)
            : unknown,
      );
    }
    if (carriesChild) props.set('children', child);
    return props;
  }

  component(opening: JsxOpeningLikeElement, props: Props, depth: number): boolean {
    if (depth > wrapperDepthLimit || --this.remaining <= 0 || props.get('children') !== child) return false;
    const tag = opening.tagName;
    if (!ts.isIdentifier(tag)) return false;
    if (this.provider(tag, this.checker)) return true;
    const declaration = componentDeclaration(tag, this.checker);
    if (!declaration || declaration.getSourceFile().isDeclarationFile) return false;
    if (hasExternalDefaults(declaration, this.checker)) return false;
    if (ts.isClassDeclaration(declaration)) {
      const initial = firstRender(declaration, props, this.checker);
      return (
        !!initial &&
        referencesAreSafe(initial.body, initial.env, this.checker) &&
        this.statements(initial.body.statements, initial.env, depth)
      );
    }
    let callable;
    if (ts.isFunctionDeclaration(declaration)) callable = declaration;
    else if (
      ts.isVariableDeclaration(declaration) &&
      declaration.parent.flags & ts.NodeFlags.Const &&
      declaration.initializer &&
      (ts.isArrowFunction(declaration.initializer) || ts.isFunctionExpression(declaration.initializer))
    )
      callable = declaration.initializer;
    if (
      !callable?.body ||
      callable.asteriskToken ||
      callable.parameters.length !== 1 ||
      callable.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
    )
      return false;
    const env = bindProps(callable.parameters[0], props, this.checker);
    if (!env || !referencesAreSafe(callable.body, env, this.checker)) return false;
    return ts.isBlock(callable.body)
      ? this.statements(callable.body.statements, env, depth)
      : this.expression(callable.body, env, depth);
  }

  private statements(statements: readonly Statement[], env: Environment, depth: number): boolean {
    for (const [index, statement] of statements.entries()) {
      if (--this.remaining <= 0) return false;
      if (ts.isReturnStatement(statement))
        return !!statement.expression && this.expression(statement.expression, env, depth);
      if (ts.isIfStatement(statement)) {
        const guard = booleanValue(valueOf(statement.expression, env, this.checker));
        const tail = statements.slice(index + 1);
        const branch = (arm: Statement | undefined) =>
          this.statements(arm ? [...(ts.isBlock(arm) ? arm.statements : [arm]), ...tail] : tail, env, depth);
        if (guard === unknown) return branch(statement.thenStatement) && branch(statement.elseStatement);
        return branch(guard ? statement.thenStatement : statement.elseStatement);
      }
      if (!ts.isVariableStatement(statement) && !ts.isExpressionStatement(statement)) return false;
    }
    return false;
  }

  private expression(expression: Expression, env: Environment, depth: number): boolean {
    if (--this.remaining <= 0) return false;
    const node = ts.skipOuterExpressions(expression);
    if (valueOf(node, env, this.checker) === child) return true;
    if (ts.isConditionalExpression(node)) {
      const guard = booleanValue(valueOf(node.condition, env, this.checker));
      return guard === unknown
        ? this.expression(node.whenTrue, env, depth) && this.expression(node.whenFalse, env, depth)
        : this.expression(guard ? node.whenTrue : node.whenFalse, env, depth);
    }
    if (!ts.isJsxElement(node) && !ts.isJsxFragment(node) && !ts.isJsxSelfClosingElement(node)) return false;
    const children = ts.isJsxSelfClosingElement(node) ? undefined : node.children;
    const carriesChild =
      children?.some((childNode) =>
        ts.isJsxExpression(childNode)
          ? !!childNode.expression && !childNode.dotDotDotToken && this.expression(childNode.expression, env, depth)
          : (ts.isJsxElement(childNode) || ts.isJsxFragment(childNode) || ts.isJsxSelfClosingElement(childNode)) &&
            this.expression(childNode, env, depth),
      ) ?? false;
    if (ts.isJsxFragment(node)) return carriesChild;
    const opening = ts.isJsxElement(node) ? node.openingElement : node;
    const props = this.openingProps(opening, env, carriesChild);
    if (!props) return false;
    // JSX children, even different children, override a spread children prop.
    if (children?.some(hasExplicitJsxChild) && !carriesChild) return false;
    if (containers.has(opening.tagName.getText())) return props.get('children') === child;
    return this.component(opening, props, depth + 1);
  }
}

function proveFrameChildForwarding(
  opening: JsxOpeningElement,
  program: ProgramAdapter,
  provider: ProviderContract = () => false,
): boolean {
  const proof = new ChildForwardingProof(program.getTypeChecker(), provider);
  const props = proof.openingProps(opening, { bindings: new Map() }, true);
  return !!props && proof.component(opening, props, 0);
}

export { componentDeclaration, hasExplicitJsxChild, proveFrameChildForwarding };
export type { ProviderContract };
