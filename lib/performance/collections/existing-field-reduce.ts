import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitMask, isMemberCall } from '../../shared/analysis/ast-helpers.js';
import { enumeratedArgument } from './collection-bounds.js';
import { mayChange, syncCallback, writtenBindings } from './collection-bindings.js';
import type { CallExpression, Expression, Identifier, Node, Statement } from 'typescript';

function sameName(node: Node, name: Identifier): boolean {
  return ts.isIdentifier(node) && node.text === name.text;
}

// Both forms below skip an absent property. The copied seed can be wide, but
// each step transforms an existing value instead of growing a new dictionary.
function skipsAbsentArray(
  statement: Statement,
  value: Identifier,
  accumulator: Identifier,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
  const branch = statement.thenStatement;
  const exit = ts.isBlock(branch) && branch.statements.length === 1 ? branch.statements[0] : branch;
  if (!ts.isReturnStatement(exit) || !exit.expression || !sameName(exit.expression, accumulator)) return false;
  const guard = statement.expression;
  const test =
    ts.isBinaryExpression(guard) && guard.operatorToken.kind === ts.SyntaxKind.BarBarToken ? guard.right : guard;
  if (!ts.isPrefixUnaryExpression(test) || test.operator !== ts.SyntaxKind.ExclamationToken) return false;
  const call = test.operand;
  if (!isMemberCall(call)) return false;
  const binding = checker.getSymbolAtLocation(call.expression.expression)?.valueDeclaration;
  return (
    !!binding &&
    isDefaultLibrary(checker, binding.getSourceFile()) &&
    ts.isIdentifier(call.expression.expression) &&
    call.expression.expression.text === 'Array' &&
    call.expression.name.text === 'isArray' &&
    call.arguments.length === 1 &&
    sameName(call.arguments[0], value)
  );
}

function parameterBinding(source: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(source)) return;
  const binding = checker.getSymbolAtLocation(source)?.valueDeclaration;
  if (!binding) return;
  if (ts.isParameter(binding)) return binding;
  if (
    ts.isBindingElement(binding) &&
    ts.isObjectBindingPattern(binding.parent) &&
    ts.isParameter(binding.parent.parent)
  )
    return binding;
}

export function updatesExistingField(
  call: CallExpression,
  input: Expression,
  spread: Node,
  checker: CheckerAdapter,
): boolean {
  // Iterating a dictionary's own keys while cloning it still costs O(n²).
  // Require separate parameters and reject derived lists or local aliases.
  const seed = call.arguments[1];
  if (!seed) return false;
  const source = enumeratedArgument(input, checker) ?? input;
  const seedBinding = parameterBinding(seed, checker);
  const sourceBinding = parameterBinding(source, checker);
  if (!seedBinding || !sourceBinding || seedBinding === sourceBinding) return false;
  const writes = writtenBindings(call.getSourceFile(), checker);
  if (
    writes.reassigned.has(checker.getSymbolAtLocation(seed)) ||
    writes.reassigned.has(checker.getSymbolAtLocation(source))
  )
    return false;
  const callback = syncCallback(call.arguments[0]);
  const accumulator = callback?.parameters[0]?.name;
  if (!callback || !accumulator || !ts.isIdentifier(accumulator) || !ts.isBlock(callback.body)) return false;
  const literal = spread.parent;
  if (!ts.isObjectLiteralExpression(literal) || literal.properties.length !== 2 || literal.properties[0] !== spread)
    return false;
  const field = literal.properties[1];
  if (
    !ts.isPropertyAssignment(field) ||
    !ts.isComputedPropertyName(field.name) ||
    !ts.isIdentifier(field.name.expression)
  )
    return false;
  const statements = callback.body.statements;
  const first = statements[0];
  if (!first || !ts.isVariableStatement(first)) return false;
  if (!hasBitMask(first.declarationList.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const)) return false;
  const declaration = first.declarationList.declarations[0];
  if (!declaration?.initializer || !ts.isIdentifier(declaration.name)) return false;
  const read = declaration.initializer;
  if (
    !ts.isElementAccessExpression(read) ||
    !sameName(ts.skipOuterExpressions(read.expression), accumulator) ||
    !sameName(read.argumentExpression, field.name.expression)
  )
    return false;
  const parameter = checker.getSymbolAtLocation(field.name.expression)?.valueDeclaration;
  if (!parameter || ts.findAncestor(parameter, ts.isParameter) !== callback.parameters[1]) return false;
  if (mayChange(checker.getSymbolAtLocation(accumulator), callback.body, checker)) return false;
  if (writtenBindings(callback.body, checker).reassigned.has(checker.getSymbolAtLocation(field.name.expression)))
    return false;
  const last = statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression) return false;
  if (last.expression === literal) return skipsAbsentArray(statements[1], declaration.name, accumulator, checker);
  return (
    statements.length === 2 &&
    ts.isConditionalExpression(last.expression) &&
    last.expression.whenTrue === literal &&
    requiresString(last.expression, declaration.name, accumulator)
  );
}

function requiresString(result: Expression, value: Identifier, accumulator: Identifier): boolean {
  if (!ts.isConditionalExpression(result) || !sameName(result.whenFalse, accumulator)) return false;
  const condition = result.condition;
  const test =
    ts.isBinaryExpression(condition) && condition.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken
      ? condition.left
      : condition;
  return (
    ts.isBinaryExpression(test) &&
    test.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    ts.isTypeOfExpression(test.left) &&
    sameName(test.left.expression, value) &&
    ts.isStringLiteral(test.right) &&
    test.right.text === 'string'
  );
}
