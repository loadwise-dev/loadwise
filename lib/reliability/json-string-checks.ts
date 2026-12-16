import { ts } from '../shared/analysis/compiler.js';
import type { CallExpression, Expression, Identifier, SignatureDeclaration } from 'typescript';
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
  const test = value && ts.skipOuterExpressions(value);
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

export function checkedStringArgument(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration)) return;
  const annotation = declaration.type;
  const predicate = annotation && ts.isTypePredicateNode(annotation) ? annotation : undefined;
  if (predicate && (predicate.assertsModifier || predicate.type?.kind !== ts.SyntaxKind.StringKeyword)) return;
  const name = predicate ? predicate.parameterName : testedParameter(declaration);
  if (!name || !ts.isIdentifier(name)) return;
  const parameters = declaration.parameters.filter(({ name }) => !ts.isIdentifier(name) || name.text !== 'this');
  const index = parameters.findIndex(
    (parameter) => !parameter.dotDotDotToken && ts.isIdentifier(parameter.name) && parameter.name.text === name.text,
  );
  if (index < 0 || call.arguments.slice(0, index + 1).some(ts.isSpreadElement)) return;
  return call.arguments[index];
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
