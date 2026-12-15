// Which fields of a Prisma row a piece of code reads, for prisma-wide-projection. References are matched
// by symbol, so a shadowing binding or a delegate with the same name is not taken for the row.
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { identifierUses } from '../collections/list-overfetch.js';
import type { BindingName, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

const ARGUMENTS = 'arguments';
const EQUALITY_OPERATORS = syntaxKindSet(() => [
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
]);

// A shorthand `{ user }` names the property symbol; its value is the binding it references.
function referencedSymbol(use: Identifier, checker: CheckerAdapter): SymbolAdapter | undefined {
  const parent = use.parent;
  return ts.isShorthandPropertyAssignment(parent) && parent.name === use
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(use);
}

// The references to `name` under `root` that resolve to the binding it declares.
function bindingReferences(name: Identifier, root: Node, checker: CheckerAdapter): Identifier[] | undefined {
  const symbol = checker.getSymbolAtLocation(name);
  if (!symbol) return;
  return identifierUses(root, name.text, name).filter((use) => referencedSymbol(use, checker) === symbol);
}

// `!user`, `user == null`, `if (user)` and the left side of `user && …` test whether the row exists
// without reading it.
function isPresenceCheck(use: Identifier): boolean {
  const parent = use.parent;
  if (ts.isPrefixUnaryExpression(parent)) return parent.operator === ts.SyntaxKind.ExclamationToken;
  if (ts.isIfStatement(parent)) return parent.expression === use;
  if (ts.isConditionalExpression(parent)) return parent.condition === use;
  if (!ts.isBinaryExpression(parent)) return false;
  if (parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken) return parent.left === use;
  if (!EQUALITY_OPERATORS.has(parent.operatorToken.kind)) return false;
  const other = parent.left === use ? parent.right : parent.left;
  return other.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(other) && other.text === 'undefined');
}

// `user.name = value` replaces the field without reading the loaded value.
function isPlainWrite(access: Node): boolean {
  const parent = access.parent;
  return (
    ts.isBinaryExpression(parent) && parent.left === access && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  );
}

// One reference to a row: a field read (recorded), a field write or a presence check. Anything else
// hands the row on whole.
function followRowReference(use: Identifier, fields: Set<string>): boolean {
  const parent = use.parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === use) {
    if (!isPlainWrite(parent)) fields.add(parent.name.text);
    return true;
  }
  return isPresenceCheck(use);
}

// A default can run if the selected field is omitted. Nested patterns may use the field,
// and `...rest` keeps every field.
function destructuredFieldsRead(name: BindingName, body: Node, fields: Set<string>, checker: CheckerAdapter): boolean {
  if (!ts.isObjectBindingPattern(name)) return false;
  for (const element of name.elements) {
    const key = element.propertyName ?? element.name;
    if (element.dotDotDotToken || !(ts.isIdentifier(key) || ts.isStringLiteral(key))) return false;
    if (element.initializer || !ts.isIdentifier(element.name)) {
      fields.add(key.text);
      continue;
    }
    const references = bindingReferences(element.name, body, checker);
    if (!references) return false;
    if (references.some((reference) => !isPlainWrite(reference))) fields.add(key.text);
  }
  return true;
}

// Records the fields `body` reads from the row bound to `name`; false when the row is used another way.
function rowFieldsRead(name: BindingName, body: Node, fields: Set<string>, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(name)) return destructuredFieldsRead(name, body, fields, checker);
  const references = bindingReferences(name, body, checker);
  return !!references && references.every((use) => followRowReference(use, fields));
}

// A function's `arguments` reaches the array that map passes as its third argument.
function readsArguments(body: Node): boolean {
  return identifierUses(body, ARGUMENTS, body).length > 0;
}

export { bindingReferences, followRowReference, readsArguments, rowFieldsRead };
