import type { Expression, Identifier, JsxOpeningLikeElement, Node, SourceFile } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { location } from '../performance/schema/ts-helpers.js';
import { walkNodes } from '../reliability/walk.js';
import { constInitializer } from '../shared/analysis/ast-const-references.js';
import { staticFalsy } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, Finding, ProgramAdapter } from '../shared/types.js';
import { isNextAppRoute, knownProvider } from './frame-child-packages.js';
import { componentDeclaration, hasExplicitJsxChild, proveFrameChildForwarding } from './frame-children.js';
import { discoverFrameCallers } from './frame-spread-callers.js';
import {
  declarationAt,
  hasEarlyExit,
  iframePresentationProps,
  proveUnnamedFrameSource,
  reachableReturn,
} from './frame-spread-shape.js';
import type { FrameGuard } from './frame-spread-shape.js';

const maxCallerDepth = 3;
const maxCallerAttempts = 48;
const maxMappedFrames = 4;
const maxRendererCharacters = 192 * 1024;
const maxRendererNodes = 12000;
const transparentHtml = new Set(['article', 'aside', 'div', 'footer', 'header', 'main', 'nav', 'section']);

interface ParameterPath {
  component: Node;
  path: string[];
}

function directComponent(parameter: Node): Node | undefined {
  if (!ts.isParameter(parameter) || parameter.parent.parameters[0] !== parameter) return;
  const fn = parameter.parent;
  if (ts.isFunctionDeclaration(fn) && ts.isSourceFile(fn.parent)) return fn;
  if (
    ts.isArrowFunction(fn) &&
    ts.isVariableDeclaration(fn.parent) &&
    fn.parent.initializer === fn &&
    ts.isSourceFile(fn.parent.parent.parent.parent)
  )
    return fn.parent;
}

function propertyKey(node: Node): string | undefined {
  return ts.isIdentifier(node) || ts.isStringLiteral(node) ? node.text : undefined;
}

function referenceHasOnlyUses(
  source: Node,
  reference: Identifier,
  binding: Node,
  checker: CheckerAdapter,
  allowed: (node: Identifier) => boolean,
): boolean {
  let safe = true;
  let remaining = 8000;
  walkNodes(source, (node) => {
    if (--remaining <= 0) safe = false;
    if (!safe) return true;
    if (
      ts.isIdentifier(node) &&
      node.text === reference.text &&
      node !== reference &&
      declarationAt(node, checker) === binding &&
      !(ts.isBindingElement(node.parent) && node.parent.name === node) &&
      !(ts.isVariableDeclaration(node.parent) && node.parent.name === node) &&
      !(ts.isParameter(node.parent) && node.parent.name === node)
    )
      safe = allowed(node);
  });
  return safe;
}

function visibleHtml(opening: JsxOpeningLikeElement): boolean {
  return (
    transparentHtml.has(opening.tagName.getText()) &&
    !opening.attributes.properties.some(
      (attribute) =>
        ts.isJsxSpreadAttribute(attribute) || iframePresentationProps.has(attribute.name.getText().toLowerCase()),
    )
  );
}

function listPresent(value: Expression, binding: Node, checker: CheckerAdapter): boolean {
  const node = ts.skipOuterExpressions(value);
  if (declarationAt(node, checker) === binding) return true;
  const declaration = ts.isIdentifier(node) ? declarationAt(node, checker) : undefined;
  const flag =
    declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const
      ? declaration.initializer
      : node;
  if (
    !flag ||
    !ts.isBinaryExpression(flag) ||
    flag.operatorToken.kind !== ts.SyntaxKind.AmpersandAmpersandToken ||
    declarationAt(flag.left, checker) !== binding ||
    !ts.isBinaryExpression(flag.right)
  )
    return false;
  const comparison = flag.right;
  return (
    comparison.operatorToken.kind === ts.SyntaxKind.GreaterThanToken &&
    ts.isNumericLiteral(comparison.right) &&
    Number(comparison.right.text) === 0 &&
    ts.isPropertyAccessExpression(comparison.left) &&
    comparison.left.name.text === 'length' &&
    declarationAt(comparison.left.expression, checker) === binding
  );
}

function jsxValueFlowsThrough(parent: Node, child: Node): boolean {
  if (ts.isJsxElement(parent))
    return parent.openingElement === child || parent.children.some((entry) => entry === child);
  if (ts.isJsxFragment(parent)) return parent.children.some((entry) => entry === child);
  if (
    ts.isParenthesizedExpression(parent) ||
    ts.isAsExpression(parent) ||
    ts.isTypeAssertionExpression(parent) ||
    ts.isSatisfiesExpression(parent) ||
    ts.isNonNullExpression(parent)
  )
    return parent.expression === child;
  return ts.isJsxExpression(parent) && parent.expression === child && !parent.dotDotDotToken;
}

function componentFunction(component: Node): Node | undefined {
  return ts.isVariableDeclaration(component) ? component.initializer : component;
}

function renderedMap(map: Node, binding: Node, owner: Node, checker: CheckerAdapter): boolean {
  for (let current = map; current.parent; current = current.parent) {
    const parent = current.parent;
    if (ts.isReturnStatement(parent)) return ownerScope(parent) === owner && reachableReturn(parent, checker);
    if (ts.isArrowFunction(parent)) return parent === owner && parent.body === current;
    if (ts.isJsxElement(parent) && !visibleHtml(parent.openingElement)) return false;
    if (
      ts.isConditionalExpression(parent) &&
      (parent.whenTrue !== current || !listPresent(parent.condition, binding, checker))
    )
      return false;
    if (
      ts.isBinaryExpression(parent) &&
      (parent.operatorToken.kind !== ts.SyntaxKind.AmpersandAmpersandToken ||
        parent.right !== current ||
        !listPresent(parent.left, binding, checker))
    )
      return false;
    if (!ts.isConditionalExpression(parent) && !ts.isBinaryExpression(parent) && !jsxValueFlowsThrough(parent, current))
      return false;
  }
  return false;
}

function slotInMap(opening: JsxOpeningLikeElement, checker: CheckerAdapter) {
  if (opening.tagName.getText() !== 'iframe') return;
  const spreads = opening.attributes.properties.filter(ts.isJsxSpreadAttribute);
  if (
    spreads.length !== 1 ||
    opening.attributes.properties.some(
      (attr) => ts.isJsxAttribute(attr) && iframePresentationProps.has(attr.name.getText().toLowerCase()),
    )
  )
    return;
  const spread = ts.skipOuterExpressions(spreads[0].expression);
  if (!ts.isPropertyAccessExpression(spread) || spread.questionDotToken || !ts.isIdentifier(spread.expression)) return;
  const item = declarationAt(spread.expression, checker);
  if (
    !item ||
    !ts.isParameter(item) ||
    !ts.isArrowFunction(item.parent) ||
    item.parent.parameters[0] !== item ||
    item.initializer ||
    item.dotDotDotToken
  )
    return;
  const arrow = item.parent;
  const body = arrow.body;
  if (ts.isBlock(body)) return;
  const map = arrow.parent;
  if (
    !ts.isCallExpression(map) ||
    map.arguments[0] !== arrow ||
    map.arguments.length !== 1 ||
    !ts.isPropertyAccessExpression(map.expression) ||
    map.expression.name.text !== 'map' ||
    !ts.isIdentifier(map.expression.expression)
  )
    return;
  const condition = ts.skipOuterExpressions(body);
  if (
    !ts.isConditionalExpression(condition) ||
    opening.pos < condition.whenTrue.pos ||
    opening.end > condition.whenTrue.end ||
    !ts.isBinaryExpression(condition.condition) ||
    condition.condition.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken ||
    !ts.isTypeOfExpression(condition.condition.left) ||
    declarationAt(condition.condition.left.expression, checker) !== item ||
    !ts.isStringLiteral(condition.condition.right) ||
    condition.condition.right.text !== 'object'
  )
    return;
  const list = map.expression.expression;
  const binding = declarationAt(list, checker);
  if (
    !binding ||
    !ts.isBindingElement(binding) ||
    binding.dotDotDotToken ||
    binding.initializer ||
    !ts.isObjectBindingPattern(binding.parent)
  )
    return;
  const component = directComponent(binding.parent.parent);
  const label = propertyKey(binding.propertyName ?? binding.name);
  const owner = component && componentFunction(component);
  if (!component || !label || !owner || !renderedMap(map, binding, owner, checker)) return;
  const typeGuardReceiver = condition.condition.left.expression;

  let slot: Node = opening;
  for (let parent: Node = slot.parent; parent !== condition; slot = parent, parent = parent.parent) {
    if (ts.isJsxElement(parent) && !visibleHtml(parent.openingElement)) return;
    if (!jsxValueFlowsThrough(parent, slot)) return;
  }
  if (slot !== condition.whenTrue) return;
  if (
    !referenceHasOnlyUses(
      arrow,
      spread.expression,
      item,
      checker,
      (node) =>
        node === typeGuardReceiver ||
        (node.pos >= condition.whenFalse.pos &&
          node.end <= condition.whenFalse.end &&
          ts.isJsxExpression(node.parent) &&
          ts.isJsxAttribute(node.parent.parent) &&
          ['key', 'src'].includes(node.parent.parent.name.getText())),
    )
  )
    return;
  if (
    !referenceHasOnlyUses(
      component,
      list,
      binding,
      checker,
      (node) =>
        (ts.isConditionalExpression(node.parent) && node.parent.condition === node) ||
        (ts.isBinaryExpression(node.parent) &&
          node.parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken &&
          node.parent.left === node) ||
        (ts.isPropertyAccessExpression(node.parent) &&
          node.parent.expression === node &&
          node.parent.name.text === 'length' &&
          !ts.isAssignmentTarget(node.parent) &&
          !ts.isDeleteExpression(node.parent.parent)),
    )
  )
    return;
  return { component, label, frameProperty: spread.name.text };
}

function selectedProp(opening: JsxOpeningLikeElement, path: readonly string[]) {
  if (
    path[0] === 'children' &&
    ts.isJsxOpeningElement(opening) &&
    ts.isJsxElement(opening.parent) &&
    opening.parent.children.some(hasExplicitJsxChild)
  )
    return;
  const attributes = opening.attributes.properties;
  if (attributes.length === 1 && ts.isJsxSpreadAttribute(attributes[0]))
    return { expression: attributes[0].expression, path: [...path] };
  if (attributes.some(ts.isJsxSpreadAttribute)) return;
  const matching = attributes.filter((attr) => ts.isJsxAttribute(attr) && attr.name.getText() === path[0]);
  if (matching.length !== 1 || !ts.isJsxAttribute(matching[0])) return;
  const initializer = matching[0].initializer;
  if (!initializer || !ts.isJsxExpression(initializer) || !initializer.expression) return;
  return { expression: initializer.expression, path: path.slice(1) };
}

function separatePropertyRead(node: Identifier, protectedPath: readonly string[]): boolean {
  let read: Node = node;
  const keys: string[] = [];
  while (ts.isPropertyAccessExpression(read.parent) && read.parent.expression === read) {
    const access = read.parent;
    keys.push(access.name.text);
    read = access;
  }
  if (!keys.some((key, index) => index < protectedPath.length && key !== protectedPath[index])) return false;
  const parent = read.parent;
  return (
    !ts.isElementAccessExpression(parent) &&
    !ts.isDeleteExpression(parent) &&
    !ts.isPostfixUnaryExpression(parent) &&
    !(ts.isPrefixUnaryExpression(parent) && parent.operator !== ts.SyntaxKind.ExclamationToken) &&
    !(
      ts.isBinaryExpression(parent) &&
      parent.left === read &&
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    )
  );
}

function ownerScope(node: Node): Node {
  let owner = node;
  while (owner.parent && !ts.isFunctionLike(owner) && !ts.isSourceFile(owner)) owner = owner.parent;
  return owner;
}

function upstream(
  expression: Expression,
  path: readonly string[],
  checker: CheckerAdapter,
  target: Node,
): ParameterPath | { call: Expression; path: string[] } | undefined {
  const keys = [...path];
  let node = ts.skipOuterExpressions(expression);
  while (ts.isPropertyAccessExpression(node)) {
    keys.unshift(node.name.text);
    node = ts.skipOuterExpressions(node.expression);
  }
  if (!ts.isIdentifier(node)) return;
  const binding = declarationAt(node, checker);
  if (!binding) return;
  const safeUse = (reference: Identifier, protectedPath: readonly string[]) => {
    const parent = reference.parent;
    if (ts.isJsxSpreadAttribute(parent)) {
      const opening = parent.parent.parent;
      return ts.isIdentifier(opening.tagName) && componentDeclaration(opening.tagName, checker) === target;
    }
    return (
      separatePropertyRead(reference, protectedPath) ||
      (ts.isPrefixUnaryExpression(parent) &&
        parent.operator === ts.SyntaxKind.ExclamationToken &&
        ts.isIfStatement(parent.parent) &&
        parent.parent.expression === parent)
    );
  };
  if (!referenceHasOnlyUses(ownerScope(binding), node, binding, checker, (reference) => safeUse(reference, keys)))
    return;
  const owner = directComponent(binding);
  if (owner) return { component: owner, path: keys };
  if (
    ts.isVariableDeclaration(binding) &&
    binding.parent.flags & ts.NodeFlags.Const &&
    binding.initializer &&
    ts.isAwaitExpression(binding.initializer)
  )
    return { call: binding.initializer.expression, path: keys };
  if (
    !ts.isBindingElement(binding) ||
    binding.dotDotDotToken ||
    binding.initializer ||
    !ts.isObjectBindingPattern(binding.parent) ||
    !ts.isVariableDeclaration(binding.parent.parent)
  )
    return;
  const declaration = binding.parent.parent;
  const incoming = declaration.initializer;
  const key = propertyKey(binding.propertyName ?? binding.name);
  if (!incoming || !ts.isIdentifier(incoming) || !key || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  const parameter = declarationAt(incoming, checker);
  const component = parameter && directComponent(parameter);
  const parameterPath = [key, ...keys];
  if (
    !parameter ||
    !component ||
    !referenceHasOnlyUses(component, incoming, parameter, checker, (reference) => safeUse(reference, parameterPath))
  )
    return;
  return { component, path: parameterPath };
}

function singleOpening(expression: Expression): JsxOpeningLikeElement | undefined {
  const node = ts.skipOuterExpressions(expression);
  if (ts.isJsxFragment(node)) {
    const content = node.children.filter((child) => !ts.isJsxText(child) || child.text.trim());
    if (content.length === 1 && (ts.isJsxElement(content[0]) || ts.isJsxSelfClosingElement(content[0])))
      return singleOpening(content[0]);
    return;
  }
  if (ts.isJsxSelfClosingElement(node)) return node;
  if (ts.isJsxElement(node)) return node.openingElement;
}

function renderedCall(opening: JsxOpeningLikeElement, expected: Node, owner: Node, program: ProgramAdapter): boolean {
  const checker = program.getTypeChecker();
  let child: Node = opening;
  for (let parent = child.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isJsxElement(parent) && parent.openingElement !== child) {
      if (
        !visibleHtml(parent.openingElement) &&
        !proveFrameChildForwarding(parent.openingElement, program, knownProvider(program))
      )
        return false;
    } else if (ts.isConditionalExpression(parent)) {
      if (parent.condition === child) return false;
      const alternative = singleOpening(parent.whenTrue === child ? parent.whenFalse : parent.whenTrue);
      if (
        !alternative ||
        !ts.isIdentifier(alternative.tagName) ||
        componentDeclaration(alternative.tagName, checker) !== expected ||
        alternative.attributes.getText().trim() !== opening.attributes.getText().trim()
      )
        return false;
    } else if (ts.isReturnStatement(parent)) {
      return ownerScope(parent) === owner && reachableReturn(parent, checker);
    } else if (ts.isArrowFunction(parent)) return parent === owner && parent.body === child;
    else if (!jsxValueFlowsThrough(parent, child)) return false;
  }
  return false;
}

function defaultNextPage(opening: JsxOpeningLikeElement, checker: CheckerAdapter): boolean {
  const file = opening.getSourceFile();
  if (!isNextAppRoute(file.fileName)) return false;
  const owner = ownerScope(opening);
  if (!ts.isFunctionDeclaration(owner) || owner.parent !== file) return false;
  return (
    !!owner.modifiers?.some(({ kind }) => kind === ts.SyntaxKind.DefaultKeyword) ||
    file.statements.some(
      (statement) =>
        ts.isExportAssignment(statement) &&
        !statement.isExportEquals &&
        declarationAt(statement.expression, checker) === owner,
    )
  );
}

function immediatePropGuards(component: Node, checker: CheckerAdapter): FrameGuard[] | undefined {
  const fn = ts.isVariableDeclaration(component) ? component.initializer : component;
  if (!fn || (!ts.isFunctionDeclaration(fn) && !ts.isArrowFunction(fn)) || !fn.body || !ts.isBlock(fn.body)) return [];
  const first = fn.parameters[0];
  if (!first) return [];
  const guards: FrameGuard[] = [];
  for (const statement of fn.body.statements.slice(0, -1)) {
    if (!hasEarlyExit(statement)) continue;
    if (!ts.isIfStatement(statement) || statement.elseStatement || !hasEarlyExit(statement.thenStatement)) return;
    if (staticFalsy(statement.expression, checker)) continue;
    let check = ts.skipOuterExpressions(statement.expression);
    if (ts.isIdentifier(check)) {
      const initializer = constInitializer(check, checker);
      if (
        initializer &&
        initializer.getSourceFile() === check.getSourceFile() &&
        initializer.end < check.pos &&
        staticFalsy(initializer, checker)
      )
        continue;
    }
    const truthy = ts.isPrefixUnaryExpression(check) && check.operator === ts.SyntaxKind.ExclamationToken;
    if (truthy && ts.isPrefixUnaryExpression(check)) check = ts.skipOuterExpressions(check.operand);
    const keys: string[] = [];
    while (ts.isPropertyAccessExpression(check) && !check.questionDotToken) {
      keys.unshift(check.name.text);
      check = ts.skipOuterExpressions(check.expression);
    }
    if (!keys.length || declarationAt(check, checker) !== first) return;
    guards.push({ path: keys, truthy });
  }
  return guards;
}

function transferGuards(
  opening: JsxOpeningLikeElement,
  guards: readonly FrameGuard[],
  origin: NonNullable<ReturnType<typeof upstream>>,
  checker: CheckerAdapter,
  target: Node,
): FrameGuard[] | undefined {
  const transferred: FrameGuard[] = [];
  for (const guard of guards) {
    const value = selectedProp(opening, guard.path);
    if (!value) return;
    const from = upstream(value.expression, value.path, checker, target);
    if (!from) return;
    const sameOrigin =
      'call' in from
        ? 'call' in origin && from.call === origin.call
        : 'component' in origin && from.component === origin.component;
    if (!sameOrigin) return;
    transferred.push({ path: from.path, truthy: guard.truthy });
  }
  return transferred;
}

interface WitnessSearch {
  program: ProgramAdapter;
  frameProperty: string;
  remainingAttempts: number;
}

function witness(
  search: WitnessSearch,
  target: ParameterPath,
  earlierGuards: readonly FrameGuard[] = [],
  depth = 0,
): ReturnType<typeof location>[] | undefined {
  if (depth >= maxCallerDepth) return;
  const { program, frameProperty } = search;
  const checker = program.getTypeChecker();
  const localGuards = immediatePropGuards(target.component, checker);
  if (!localGuards) return;
  const guards = [...earlierGuards, ...localGuards];
  for (const opening of discoverFrameCallers(program, target.component)) {
    if (--search.remainingAttempts < 0) return;
    const value = selectedProp(opening, target.path);
    if (!value) continue;
    const origin = upstream(value.expression, value.path, checker, target.component);
    if (!origin) continue;
    const owner = 'call' in origin ? ownerScope(origin.call) : componentFunction(origin.component);
    if (!owner || !renderedCall(opening, target.component, owner, program)) continue;
    const transferred = transferGuards(opening, guards, origin, checker, target.component);
    if (!transferred) continue;
    if ('call' in origin) {
      if (!defaultNextPage(opening, checker)) continue;
      const schema = proveUnnamedFrameSource(origin.call, origin.path, frameProperty, program, transferred);
      if (schema) return [location(opening), location(schema)];
    } else {
      const found = witness(search, origin, transferred, depth + 1);
      if (found) return [location(opening), ...found];
    }
  }
}

function frameSpreadFindings(program: ProgramAdapter, file: SourceFile): Finding[] {
  // The JS compiler already owns these trees. The native adapter exposes only names and would need to hydrate them.
  if (
    !program.getSourceFiles ||
    file.text.length > maxRendererCharacters ||
    !file.text.includes('<iframe') ||
    !file.text.includes('{...') ||
    !file.text.includes('.map(')
  )
    return [];
  if (
    Object.keys(program.getCompilerOptions().paths ?? {}).some((pattern) => {
      if (pattern === 'zod') return true;
      const wildcard = pattern.indexOf('*');
      return (
        wildcard >= 0 && 'zod'.startsWith(pattern.slice(0, wildcard)) && 'zod'.endsWith(pattern.slice(wildcard + 1))
      );
    })
  )
    return [];
  const checker = program.getTypeChecker();
  const findings: Finding[] = [];
  let remaining = maxRendererNodes;
  let mappedFrames = 0;
  walkNodes(file, (node) => {
    if (--remaining <= 0) return true;
    if (!ts.isJsxOpeningElement(node) && !ts.isJsxSelfClosingElement(node)) return;
    const mapped = slotInMap(node, checker);
    if (!mapped) return;
    if (++mappedFrames > maxMappedFrames) return true;
    const related = witness(
      { program, frameProperty: mapped.frameProperty, remainingAttempts: maxCallerAttempts },
      { component: mapped.component, path: [mapped.label] },
    );
    if (!related) return;
    findings.push({
      ...location(node),
      ruleId: 'a11y-iframe-missing-title',
      message:
        'The iframe has no accessible name on this route. Its parsed attributes omit a name. Add a title that describes the embedded content.',
      related,
    });
  });
  return findings;
}

export { frameSpreadFindings };
