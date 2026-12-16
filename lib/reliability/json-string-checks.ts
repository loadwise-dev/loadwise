import { constInitializer, memberAccess, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { ts } from '../shared/analysis/compiler.js';
import type { CallExpression, Expression, Identifier, SignatureDeclaration, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// The shared checker exposes the resolved declaration but not inferred predicates.
// Accept a local, single-expression typeof check when there is no explicit predicate.
function testedParameter(declaration: SignatureDeclaration): Identifier | undefined {
  if (
    !ts.isFunctionDeclaration(declaration) &&
    !ts.isArrowFunction(declaration) &&
    !ts.isFunctionExpression(declaration)
  )
    return;
  if (
    !declaration.body ||
    declaration.asteriskToken ||
    declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  )
    return;
  const body = declaration.body;
  const value = ts.isBlock(body)
    ? body.statements.length === 1 && ts.isReturnStatement(body.statements[0]) && body.statements[0].expression
    : body;
  // Skip plain flags only. An earlier assignment or call could change the
  // parameter before the typeof check, invalidating it for the caller.
  let test = value && ts.skipOuterExpressions(value);
  while (test && ts.isBinaryExpression(test) && test.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken) {
    const left = ts.skipOuterExpressions(test.left);
    test = ts.isIdentifier(left) ? ts.skipOuterExpressions(test.right) : left;
  }
  if (!test || !ts.isBinaryExpression(test) || test.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken)
    return;
  const [operand, kind] = ts.isTypeOfExpression(test.left) ? [test.left, test.right] : [test.right, test.left];
  if (
    ts.isTypeOfExpression(operand) &&
    ts.isIdentifier(operand.expression) &&
    ts.isStringLiteral(kind) &&
    kind.text === 'string'
  )
    return operand.expression;
}

export function checkedStringArgument(
  call: CallExpression,
  checker: CheckerAdapter,
  mode: 'predicate' | 'assertion' = 'predicate',
): Expression | undefined {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration)) return;
  const annotation = declaration.type;
  const predicate = annotation && ts.isTypePredicateNode(annotation) ? annotation : undefined;
  if (!!predicate?.assertsModifier !== (mode === 'assertion')) return;
  if (predicate && predicate.type?.kind !== ts.SyntaxKind.StringKeyword) return;
  const name = predicate ? predicate.parameterName : testedParameter(declaration);
  if (!name || !ts.isIdentifier(name)) return;
  const parameters = declaration.parameters.filter(({ name }) => !ts.isIdentifier(name) || name.text !== 'this');
  const index = parameters.findIndex(
    (parameter) => !parameter.dotDotDotToken && ts.isIdentifier(parameter.name) && parameter.name.text === name.text,
  );
  if (index < 0 || call.arguments.slice(0, index + 1).some(ts.isSpreadElement)) return;
  return call.arguments[index];
}

// Restrict the proof to the immediately preceding unconditional statement.
// A later call or a write on just one branch could leave a different value.
export function replacedThroughAlias(
  variable: VariableDeclaration,
  access: Expression,
  checker: CheckerAdapter,
): boolean {
  const statement = variable.parent.parent;
  if (
    !ts.isVariableStatement(statement) ||
    statement.declarationList.declarations.length !== 1 ||
    !ts.isBlock(statement.parent)
  )
    return false;
  const statements = statement.parent.statements;
  const previous = statements[statements.indexOf(statement) - 1];
  if (!previous || !ts.isExpressionStatement(previous)) return false;
  const write = unwrapExpression(previous.expression);
  if (
    !ts.isBinaryExpression(write) ||
    write.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !ts.isStringLiteralLike(unwrapExpression(write.right))
  )
    return false;
  const destination = memberAccess(write.left);
  const field = memberAccess(unwrapExpression(access));
  if (!destination || !field || destination.name !== field.name || !ts.isIdentifier(destination.receiver)) return false;
  const initial = constInitializer(destination.receiver, checker);
  if (!initial || !ts.isIdentifier(initial) || !ts.isIdentifier(field.receiver)) return false;
  const source = checker.getSymbolAtLocation(initial);
  return !!source && source === checker.getSymbolAtLocation(field.receiver);
}

export const STRING_METHODS = new Set([
  'includes',
  'startsWith',
  'endsWith',
  'trim',
  'trimStart',
  'trimEnd',
  'toLowerCase',
  'toUpperCase',
  'toLocaleLowerCase',
  'toLocaleUpperCase',
  'split',
  'replace',
  'replaceAll',
  'match',
  'matchAll',
  'search',
  'charAt',
  'charCodeAt',
  'codePointAt',
  'substring',
  'substr',
  'normalize',
  'repeat',
  'padStart',
  'padEnd',
  'localeCompare',
]);
