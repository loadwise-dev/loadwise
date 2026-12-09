// An h3 request URL can stop describing the request once a local URL is fully replaced.
// A host setter alone may preserve its previous port.
import { ts } from '../../performance/engine/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { stripExpression as strip } from '../bindings.js';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import type { Expression, Identifier, Node, Statement } from 'typescript';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

function writesFixedHref(statement: Statement, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const assignment = strip(statement.expression);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const field = strip(assignment.left);
  if (!ts.isPropertyAccessExpression(field) && !ts.isElementAccessExpression(field)) return false;
  const receiver = strip(field.expression);
  if (!ts.isIdentifier(receiver) || checker.getSymbolAtLocation(receiver) !== symbol) return false;
  if (staticMemberName(field) !== 'href') return false;
  const value = strip(assignment.right);
  if (!ts.isStringLiteralLike(value) || !URL.canParse(value.text)) return false;
  const url = new URL(value.text);
  return url.hostname !== '' && (url.protocol === 'https:' || url.protocol === 'http:');
}

function readsTarget(node: Node, use: Identifier, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (node === use) return false;
  if (ts.isIdentifier(node) && node.text === use.text && checker.getSymbolAtLocation(node) === symbol) return true;
  return !!ts.forEachChild(node, (child) => readsTarget(child, use, symbol, checker) || undefined);
}

function capturesTarget(node: Node, use: Identifier, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (ts.isFunctionLike(node)) return readsTarget(node, use, symbol, checker);
  return !!ts.forEachChild(node, (child) => capturesTarget(child, use, symbol, checker) || undefined);
}

function localBlock(declaration: Node, use: Identifier) {
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) return;
  const block = statement.parent;
  if (
    ts.isBlock(block) &&
    statement.end < use.pos &&
    use.end <= block.end &&
    ts.findAncestor(use, ts.isFunctionLike) === ts.findAncestor(declaration, ts.isFunctionLike)
  ) {
    return { statement, block };
  }
}

// Keep the proof local. A conditional replacement, an alias escape or a second use in the
// observing statement can leave the old destination in effect.
function hasFixedH3Url(expression: Expression, source: Node | undefined, checker: CheckerAdapter): boolean {
  if (!source) return false;
  const use = strip(expression);
  if (!ts.isIdentifier(use)) return false;
  const symbol = checker.getSymbolAtLocation(use);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration)) return false;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) || strip(declaration.initializer) !== source)
    return false;

  const scope = localBlock(declaration, use);
  if (!scope || capturesTarget(scope.block, use, symbol, checker)) return false;

  let fixed = false;
  for (const next of scope.block.statements) {
    if (next.end <= scope.statement.end) continue;
    if (next.end >= use.end) return fixed && !readsTarget(next, use, symbol, checker);
    if (writesFixedHref(next, symbol, checker)) fixed = true;
    else if (readsTarget(next, use, symbol, checker)) return false;
  }
  return false;
}

export { hasFixedH3Url };
