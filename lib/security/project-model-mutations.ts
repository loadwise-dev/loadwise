// Whether a value a declared sanitizer or validator covered can have changed before the sink reads
// it. Coverage follows a binding back to where its value was made or checked, which holds only when
// nothing in between can put other data into it: a write to a field or an element, a method that
// changes its receiver, or handing the value to code that could do either. A use that is not
// recognised as a plain read counts as a change. A value whose type shows a primitive is exempt,
// since it cannot be changed in place.
import { syntaxKindSet, ts } from '../shared/analysis/compiler.js';
import { stripExpression } from './bindings.js';
import { isProjectSource } from './taint/summaries.js';
import type {
  AsExpression,
  AwaitExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  NonNullExpression,
  ParenthesizedExpression,
  SatisfiesExpression,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter, TypeAdapter } from '../shared/types.js';

const primitiveFlags =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.EnumLike |
  ts.TypeFlags.Undefined |
  ts.TypeFlags.Null;

// String and array methods that return a result without changing their receiver. A method that
// hands out an element (`at`, `find`) is left out: the element can be a container changed later.
const readingMethods = new Set([
  'charAt',
  'concat',
  'endsWith',
  'includes',
  'indexOf',
  'join',
  'lastIndexOf',
  'localeCompare',
  'match',
  'normalize',
  'padEnd',
  'padStart',
  'replace',
  'replaceAll',
  'slice',
  'split',
  'startsWith',
  'substring',
  'toLowerCase',
  'toString',
  'toUpperCase',
  'trim',
  'trimEnd',
  'trimStart',
  'valueOf',
]);

// Operators whose result is a new primitive, whatever their operands hold.
const comparingOrJoiningOperators = syntaxKindSet(() => [
  ts.SyntaxKind.PlusToken,
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
  ts.SyntaxKind.LessThanToken,
  ts.SyntaxKind.LessThanEqualsToken,
  ts.SyntaxKind.GreaterThanToken,
  ts.SyntaxKind.GreaterThanEqualsToken,
  ts.SyntaxKind.InKeyword,
  ts.SyntaxKind.InstanceOfKeyword,
]);

/** A value of this type cannot be changed in place, so a later read sees what was made or checked. */
function isPrimitiveType(type: TypeAdapter): boolean {
  if (type.isUnion()) return !!type.types?.length && type.types.every(isPrimitiveType);
  return (type.flags & primitiveFlags) !== 0;
}

interface ReadContext {
  checker: CheckerAdapter;
  /** A call to a declared sanitizer or validator, which reads its arguments. */
  isDeclaredCall: (call: CallExpression) => boolean;
}

// Whether `node` spells a use of `symbol`. A name the checker cannot resolve counts as one.
function refersTo(node: Identifier, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  const parent = node.parent;
  if (ts.isExportSpecifier(parent)) return true;
  const isShorthand = ts.isShorthandPropertyAssignment(parent);
  // A declaration's own name and the member half of `owner.member` name something else.
  if (!isShorthand && 'name' in parent && parent.name === node) return false;
  const resolved = isShorthand ? checker.getShorthandAssignmentValueSymbol(parent) : checker.getSymbolAtLocation(node);
  return !resolved || resolved === symbol;
}

function isTransparent(
  node: Node,
): node is ParenthesizedExpression | NonNullExpression | AsExpression | SatisfiesExpression | AwaitExpression {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isAwaitExpression(node)
  );
}

// `reference.a[0].b`: the outermost access that starts at the reference, and the member names on
// the way. A computed member has no name.
function accessFrom(reference: Identifier): { value: Expression; names: (string | undefined)[] } {
  const names: (string | undefined)[] = [];
  let value: Expression = reference;
  for (;;) {
    const parent = value.parent;
    if (isTransparent(parent)) {
      value = parent;
    } else if (ts.isPropertyAccessExpression(parent) && parent.expression === value) {
      names.push(parent.name.text);
      value = parent;
    } else if (ts.isElementAccessExpression(parent) && parent.expression === value) {
      const key = stripExpression(parent.argumentExpression);
      names.push(ts.isStringLiteralLike(key) || ts.isNumericLiteral(key) ? key.text : undefined);
      value = parent;
    } else {
      return { value, names };
    }
  }
}

function isProjectCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  return !!declaration && isProjectSource(declaration.getSourceFile());
}

// The value ends in a new primitive or decides a branch, so nothing keeps hold of it.
function isConsumed(value: Expression): boolean {
  const parent = value.parent;
  if (ts.isTemplateSpan(parent) || ts.isTypeOfExpression(parent)) return true;
  if (ts.isPrefixUnaryExpression(parent)) return parent.operator === ts.SyntaxKind.ExclamationToken;
  if (ts.isBinaryExpression(parent)) return comparingOrJoiningOperators.has(parent.operatorToken.kind);
  if (ts.isIfStatement(parent)) return parent.expression === value;
  return ts.isConditionalExpression(parent) && parent.condition === value;
}

// Whether one use of the binding leaves `path` under it as it was. A use of another field of the
// binding cannot reach the value, so it is not looked at further.
function isPlainRead(reference: Identifier, path: readonly string[], { checker, isDeclaredCall }: ReadContext) {
  const { value, names } = accessFrom(reference);
  const parent = value.parent;
  const call = ts.isCallExpression(parent) && parent.expression === value ? parent : undefined;
  const reached = call ? names.slice(0, -1) : names;
  const readsAnotherField = reached.some(
    (name, index) => index < path.length && name !== undefined && name !== path[index],
  );
  if (readsAnotherField) return true;
  if (call) return readingMethods.has(names.at(-1) ?? '') && !isProjectCall(call, checker);
  if (ts.isAssignmentTarget(value) || ts.isDeleteExpression(parent)) return false;
  if (isPrimitiveType(checker.getTypeAtLocation(value)) || isConsumed(value)) return true;
  return ts.isCallExpression(parent) && parent.arguments.includes(value) && isDeclaredCall(parent);
}

/**
 * Whether every other use of `root`, or of `path` under it, only reads the value, so that what the
 * use at `root` sees is what its binding was given or what a validator checked. An exported binding
 * can be changed from another file and never qualifies.
 */
function isOnlyRead(root: Identifier, path: readonly string[], context: ReadContext): boolean {
  const symbol = context.checker.getSymbolAtLocation(root);
  const declaration = symbol?.valueDeclaration;
  const scope = declaration && ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!symbol || !declaration || !scope) return false;
  const isExported =
    ts.isVariableDeclaration(declaration) && (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0;
  if (isExported) return false;
  const isChanged = (node: Node): boolean => {
    if (!ts.isIdentifier(node)) return ts.forEachChild(node, (child) => isChanged(child) || undefined) ?? false;
    const isOtherUse = node !== root && node.text === root.text && refersTo(node, symbol, context.checker);
    return isOtherUse && !isPlainRead(node, path, context);
  };
  return !isChanged(scope);
}

export { isOnlyRead, isPrimitiveType };
