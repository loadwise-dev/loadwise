import { identifiersByName, isUnshadowedGlobal, staticMemberName } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import { ts } from '../shared/analysis/compiler.js';
import type { ArrowFunction, Expression, FunctionExpression, SourceFile, VariableDeclaration } from 'typescript';

function safeDeclaration(declaration: VariableDeclaration, event: string): boolean {
  if (!ts.isIdentifier(declaration.name) || declaration.name.text === event) return false;
  if (!declaration.initializer) return true;
  const value = ts.skipOuterExpressions(declaration.initializer);
  return (
    ts.isLiteralExpression(value) ||
    ts.isArrowFunction(value) ||
    ts.isFunctionExpression(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

const consoleWrites = new WeakMap<SourceFile, boolean>();

function replacesGlobalLog(file: SourceFile, checker: CheckerAdapter): boolean {
  const cached = consoleWrites.get(file);
  if (cached !== undefined) return cached;
  const references = identifiersByName(file).get('console') ?? [];
  const replaced = references.some((reference) => {
    const access = reference.parent;
    const writesLog =
      (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) &&
      access.expression === reference &&
      staticMemberName(access) === 'log' &&
      (ts.isAssignmentTarget(access) || ts.isDeleteExpression(access.parent));
    return (writesLog || ts.isAssignmentTarget(reference)) && isUnshadowedGlobal(reference, 'console', checker);
  });
  consoleWrites.set(file, replaced);
  return replaced;
}

function simpleLog(expression: Expression, checker: CheckerAdapter | undefined): boolean {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return false;
  const method = expression.expression;
  return (
    checker !== undefined &&
    method.name.text === 'log' &&
    isUnshadowedGlobal(method.expression, 'console', checker) &&
    expression.arguments.every(ts.isLiteralExpression) &&
    !replacesGlobalLog(expression.getSourceFile(), checker)
  );
}

/**
 * True when an inline click handler cancels the default action before anything can return, branch or wait: a form
 * button whose handler does that never submits, whatever else the handler does.
 */
function cancelsDefaultFirst(
  handler: ArrowFunction | FunctionExpression | undefined,
  checker: CheckerAdapter | undefined,
  effect: (expression: Expression, event: string) => 'activates' | 'cancels' | 'inert',
): boolean {
  const first = handler?.parameters[0];
  if (!handler || handler.asteriskToken || !first || first.dotDotDotToken || !ts.isIdentifier(first.name)) return false;
  const event = first.name.text;
  if (!ts.isBlock(handler.body)) return effect(handler.body, event) === 'cancels';
  for (const statement of handler.body.statements) {
    if (ts.isEmptyStatement(statement)) continue;
    if (ts.isVariableStatement(statement)) {
      if (!statement.declarationList.declarations.every((declaration) => safeDeclaration(declaration, event)))
        return false;
      continue;
    }
    if (!ts.isExpressionStatement(statement)) return false;
    const result = effect(statement.expression, event);
    if (result === 'cancels') return true;
    if (result === 'activates' && !simpleLog(statement.expression, checker)) return false;
  }
  return false;
}

export { cancelsDefaultFirst };
