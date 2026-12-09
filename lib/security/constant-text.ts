// Static names written through a constant, such as `req.cookies[SESSION_COOKIE]` or
// `req.get(SIGNATURE_HEADER)`, including a constant imported from another module.
import { ts } from '../performance/engine/compiler.js';
import { staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// A string literal, or the string literal initializer of the `const` an identifier names.
function constantText(expression: Expression | undefined, checker: CheckerAdapter): string | undefined {
  if (!expression) return;
  const value = unwrapExpression(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (!ts.isIdentifier(value)) return;
  const symbol = checker.getSymbolAtLocation(value);
  const target = symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
  const declaration = target?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !(declaration.parent.flags & ts.NodeFlags.Const) ||
    !declaration.initializer
  )
    return;
  const initializer = unwrapExpression(declaration.initializer);
  return ts.isStringLiteralLike(initializer) ? initializer.text : undefined;
}

// The member name of `object.name`, `object['name']` or `object[NAME]`.
function memberKeyText(access: Node, checker: CheckerAdapter): string | undefined {
  const name = staticMemberName(access);
  if (name !== undefined || !ts.isElementAccessExpression(access)) return name;
  return constantText(access.argumentExpression, checker);
}

export { constantText, memberKeyText };
