// Whether an options object a client call reads can be rewritten or escape before the call, so a filtering
// agent or fixed address proven at one point may no longer hold.
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { scopeOf } from './shared.js';
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { clientCall } from './ssrf-client.js';
import type {
  ElementAccessExpression,
  Identifier,
  Node,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

// Options the filtering-agent proof reads, including got's `agent: { http, https }` object. A write
// to another field, such as `headers` or `timeout`, cannot replace the agent.
const transportOptionNames = new Set(['agent', 'httpAgent', 'httpsAgent', 'dispatcher', 'http', 'https']);

function writesTransportOption(access: PropertyAccessExpression | ElementAccessExpression): boolean {
  if (ts.isPropertyAccessExpression(access)) return transportOptionNames.has(access.name.text);
  const key = unwrapExpression(access.argumentExpression);
  // A computed key can name any field.
  return !key || !ts.isStringLiteralLike(key) || transportOptionNames.has(key.text);
}

function isMutatedPropertyAccess(access: Node): boolean {
  const parent = access.parent;
  if (ts.isDeleteExpression(parent)) return true;
  if (
    (ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent)) &&
    (parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken)
  )
    return true;
  return (
    ts.isBinaryExpression(parent) &&
    parent.left === access &&
    parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

// Calls that read an options object without keeping or changing it.
const readOnlyCallees = new Set([
  'JSON.stringify',
  'Object.keys',
  'Object.values',
  'Object.entries',
  'structuredClone',
]);
const mutatingCallees = new Set(['Object.assign', 'Object.defineProperty', 'Object.defineProperties']);

// A reference to an options object that can change it or let another name reach it.
interface OptionsHazard {
  node: Node;
  inNestedFunction: boolean;
}

const hazardsByDeclaration = new WeakMap<VariableDeclaration, OptionsHazard[]>();

function isWrapperNode(node: Node): boolean {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isTypeAssertionExpression(node)
  );
}

function isHazardousReference(reference: Identifier, context: SecurityRuleContext): boolean {
  let child: Node = reference;
  while (isWrapperNode(child.parent)) child = child.parent;
  const parent = child.parent;
  if ((ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === child)
    return isMutatedPropertyAccess(parent) && writesTransportOption(parent);
  if (ts.isCallExpression(parent) || ts.isNewExpression(parent)) {
    if (!parent.arguments?.some((argument) => argument === child)) return false;
    if (ts.isNewExpression(parent)) return true;
    const calleeText = parent.expression.getText();
    if (mutatingCallees.has(calleeText)) return parent.arguments[0] === child;
    if (readOnlyCallees.has(calleeText) || calleeText.startsWith('console.')) return false;
    return !clientCall(parent, context);
  }
  if (ts.isVariableDeclaration(parent)) return parent.initializer === child && ts.isIdentifier(parent.name);
  if (ts.isBinaryExpression(parent))
    return (
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    );
  return (
    ts.isShorthandPropertyAssignment(parent) ||
    ts.isPropertyAssignment(parent) ||
    ts.isReturnStatement(parent) ||
    ts.isArrayLiteralExpression(parent) ||
    ts.isArrowFunction(parent) ||
    ts.isExportAssignment(parent) ||
    ts.isYieldExpression(parent)
  );
}

// Every hazardous reference to the options object, found once per declaration.
function optionsHazards(
  declaration: VariableDeclaration,
  symbol: NonNullable<ReturnType<SecurityRuleContext['checker']['getSymbolAtLocation']>>,
  context: SecurityRuleContext,
): OptionsHazard[] {
  const cached = hazardsByDeclaration.get(declaration);
  if (cached) return cached;
  const declarationScope = scopeOf(declaration);
  const hazards: OptionsHazard[] = [];
  const referencesOptions = (identifier: Identifier) => {
    const parent = identifier.parent;
    // `typeof options` names the variable in a type; it reads no runtime value.
    if (ts.isTypeQueryNode(parent)) return false;
    const referenced =
      ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
        ? context.checker.getShorthandAssignmentValueSymbol(parent)
        : context.checker.getSymbolAtLocation(identifier);
    return referenced === symbol;
  };
  (function visit(node: Node) {
    if (
      ts.isIdentifier(node) &&
      node !== declaration.name &&
      referencesOptions(node) &&
      isHazardousReference(node, context)
    )
      hazards.push({ node, inNestedFunction: scopeOf(node) !== declarationScope });
    ts.forEachChild(node, visit);
  })(declarationScope);
  hazardsByDeclaration.set(declaration, hazards);
  return hazards;
}

// The loops around `use` inside its function: a later statement in a loop runs before the next pass.
function enclosingLoops(use: Node): Node[] {
  const loops: Node[] = [];
  for (let node = use.parent; node && !ts.isFunctionLike(node); node = node.parent)
    if (ts.isIterationStatement(node, false)) loops.push(node);
  return loops;
}

// True when the options object may change, or be reached through another name, before `use` reads it.
function optionsMutatedOrEscaped(
  use: Identifier,
  declaration: VariableDeclaration,
  context: SecurityRuleContext,
): boolean {
  const symbol = context.checker.getSymbolAtLocation(declaration.name);
  if (!symbol) return true;
  if (hasBitFlag(ts.getCombinedModifierFlags(declaration), ts.ModifierFlags.Export)) return true;
  const hazards = optionsHazards(declaration, symbol, context);
  if (!hazards.length) return false;
  if (scopeOf(declaration) !== scopeOf(use)) return true;
  const useStart = use.getStart();
  // A loop body that also declares the options builds a fresh object each pass; a `for` initializer runs once, so that loop carries it.
  const loops = enclosingLoops(use).filter(
    (loop) =>
      declaration.getStart() < loop.getStart() ||
      declaration.getEnd() > loop.getEnd() ||
      (ts.isForStatement(loop) && loop.initializer === declaration.parent),
  );
  return hazards.some(
    ({ node, inNestedFunction }) =>
      inNestedFunction ||
      node.getStart() < useStart ||
      loops.some((loop) => node.getStart() >= loop.getStart() && node.getEnd() <= loop.getEnd()),
  );
}

export { optionsMutatedOrEscaped };
