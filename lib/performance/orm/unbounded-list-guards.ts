// What a handler or service method does to keep a list query bounded: a guard on the length of the
// id list, or a paging parameter it is assumed to apply.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import type {
  BinaryExpression,
  BindingName,
  Expression,
  FunctionLikeDeclaration,
  IfStatement,
  Node,
  Statement,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

/** Which lists a length comparison is true for: the ones above the cap or the ones within it. */
type LengthSide = 'above' | 'within';

const PAGING_WORDS = new Set([
  'page',
  'pages',
  'paging',
  'paginate',
  'paginated',
  'pagination',
  'limit',
  'take',
  'cursor',
  'offset',
  'skip',
]);
// Words that name paging only as the whole parameter name: `first` and `size`, not `firstName`.
const WHOLE_NAME_PAGING = new Set(['first', 'size']);
const WORD_BOUNDARY = /(?<=[a-z\d])(?=[A-Z])|[^a-zA-Z\d]+/;

function isLengthOf(expression: Expression, names: readonly string[]): boolean {
  const value = unwrap(expression);
  if (!ts.isPropertyAccessExpression(value) || value.name.text !== 'length') return false;
  const list = unwrap(value.expression);
  const name = ts.isIdentifier(list) ? list.text : ts.isPropertyAccessExpression(list) ? list.name.text : undefined;
  return name !== undefined && names.includes(name);
}

// The number a cap is: a literal, or a const holding one, here or imported from another module.
function numericValue(expression: Expression, checker: CheckerAdapter): number | undefined {
  const value = unwrap(expression);
  if (ts.isNumericLiteral(value)) return Number(value.text);
  if (!ts.isIdentifier(value)) return;
  let symbol = checker.getSymbolAtLocation(value);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.declarations?.[0];
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return;
  const initializer = unwrap(declaration.initializer);
  return initializer && ts.isNumericLiteral(initializer) ? Number(initializer.text) : undefined;
}

// `ids.length > 100` and `100 <= ids.length` are true above the cap; `ids.length <= 100` within it.
function lengthSide(
  comparison: BinaryExpression,
  names: readonly string[],
  checker: CheckerAdapter,
): LengthSide | undefined {
  const operator = comparison.operatorToken.kind;
  const greater = operator === ts.SyntaxKind.GreaterThanToken || operator === ts.SyntaxKind.GreaterThanEqualsToken;
  const less = operator === ts.SyntaxKind.LessThanToken || operator === ts.SyntaxKind.LessThanEqualsToken;
  if (!greater && !less) return;
  const lengthOnLeft = isLengthOf(comparison.left, names);
  if (!lengthOnLeft && !isLengthOf(comparison.right, names)) return;
  const within = greater !== lengthOnLeft;
  const cap = numericValue(lengthOnLeft ? comparison.right : comparison.left, checker);
  if (cap !== undefined) {
    // The bounded side of > 1 (or <= 1) admits one id. For >= 1 (or < 1) it admits only an empty list.
    const inclusive =
      operator === ts.SyntaxKind.GreaterThanEqualsToken || operator === ts.SyntaxKind.LessThanEqualsToken;
    const includesCap = within === inclusive;
    if (includesCap ? cap < 1 : cap <= 1) return;
  }
  return within ? 'within' : 'above';
}

// A true AND needs both operands, so either can prove a cap. A true OR needs only one,
// so both must prove it. When the true branch exits, the query sees the reverse conditions.
function guaranteesCap(
  condition: Expression,
  side: LengthSide,
  names: readonly string[],
  checker: CheckerAdapter,
): boolean {
  const value = unwrap(condition);
  if (!ts.isBinaryExpression(value)) return false;
  const operator = value.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken || operator === ts.SyntaxKind.BarBarToken) {
    const operands = [value.left, value.right];
    const provesCap = (operand: Expression) => guaranteesCap(operand, side, names, checker);
    const bothRequired = operator === ts.SyntaxKind.AmpersandAmpersandToken ? side === 'above' : side === 'within';
    return bothRequired ? operands.every(provesCap) : operands.some(provesCap);
  }
  return lengthSide(value, names, checker) === side;
}

function exitsEarly(statement: Statement | undefined): boolean {
  const last = statement && ts.isBlock(statement) ? statement.statements.at(-1) : statement;
  return last !== undefined && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

function contains(outer: Node, inner: Node): boolean {
  return outer.pos <= inner.pos && inner.end <= outer.end;
}

// `if (ids.length > 100) throw ...` before the use, `if (ids.length <= 100) { ...use... }`, or
// `if (ids.length <= 100) {...} else return ...` before the use.
function guardsUse(statement: IfStatement, names: readonly string[], use: Node, checker: CheckerAdapter): boolean {
  const precedes = statement.end <= use.getStart() && ts.isBlock(statement.parent) && contains(statement.parent, use);
  if (precedes && exitsEarly(statement.thenStatement) && !statement.elseStatement)
    return guaranteesCap(statement.expression, 'above', names, checker);
  if (contains(statement.thenStatement, use) || (precedes && exitsEarly(statement.elseStatement)))
    return guaranteesCap(statement.expression, 'within', names, checker);
  return false;
}

// A query matched against an id list returns at most as many rows as the list holds, so it only
// matters when a request can make that list arbitrarily long. The cap is an `if` on the length of
// the list (the field or the local it was read into) that keeps a long list from reaching `use`.
function hasLengthCheck(
  names: readonly string[],
  scope: FunctionWithBody,
  use: Node,
  checker: CheckerAdapter,
): boolean {
  const useStart = use.getStart();
  let guarded = false;
  (function visit(node: Node): void {
    if (guarded || node.pos >= useStart || ts.isFunctionLike(node)) return;
    if (ts.isIfStatement(node) && guardsUse(node, names, use, checker)) guarded = true;
    else ts.forEachChild(node, visit);
  })(scope.body);
  return guarded;
}

function bindingNames(name: BindingName): string[] {
  if (ts.isIdentifier(name)) return [name.text];
  return name.elements.flatMap((element) => {
    if (ts.isOmittedExpression(element)) return [];
    const property = element.propertyName && ts.isIdentifier(element.propertyName) ? [element.propertyName.text] : [];
    return [...property, ...bindingNames(element.name)];
  });
}

function namesPaging(name: string): boolean {
  if (WHOLE_NAME_PAGING.has(name.toLowerCase())) return true;
  return name.split(WORD_BOUNDARY).some((word) => PAGING_WORDS.has(word.toLowerCase()));
}

// A method that takes paging parameters is assumed to apply them, even conditionally. Only the
// parameter's own name counts, word by word: `page`, `pageSize` and `{ cursor }`, not `homepage`,
// `firstName` or a `PageOptions` type.
function acceptsPaging(method: FunctionLikeDeclaration): boolean {
  return method.parameters.some((parameter) => bindingNames(parameter.name).some(namesPaging));
}

export { acceptsPaging, hasLengthCheck };
