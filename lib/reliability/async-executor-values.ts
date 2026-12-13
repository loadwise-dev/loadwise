import { ts } from '../shared/analysis/compiler.js';
import { importedMember, isUnshadowedGlobal, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { awaitsProjectDelayHelper } from './async-executor-delay-helper.js';
import type { CheckerAdapter } from '../shared/types.js';
import type { AwaitExpression, Expression, Node } from 'typescript';

function primitiveValue(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  return (
    ts.isStringLiteral(value) ||
    ts.isNumericLiteral(value) ||
    ts.isBigIntLiteral(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    isUnshadowedGlobal(value, 'undefined', checker)
  );
}

function initializedIdentifier(value: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!declaration) return false;
  if (ts.isVariableDeclaration(declaration)) return ts.isCatchClause(declaration.parent);
  if (!ts.isParameter(declaration)) return false;
  const owner = declaration.parent;
  return 'body' in owner && !!owner.body && value.pos >= owner.body.pos && value.end <= owner.body.end;
}

// Error construction coerces its message to a string and can read properties on its options.
function evaluatesSafely(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (primitiveValue(value, checker) || initializedIdentifier(value, checker)) return true;
  if (!ts.isNewExpression(value) || !isUnshadowedGlobal(unwrapExpression(value.expression), 'Error', checker))
    return false;
  const args = value.arguments ?? [];
  return args.length <= 1 && args.every((argument) => primitiveValue(argument, checker));
}

const promiseTimerModules = new Set(['node:timers/promises', 'timers/promises']);

// Numeric arithmetic on initialized numeric parameters cannot invoke user-defined coercion.
function numericDelay(expression: Expression, checker: CheckerAdapter): boolean {
  const pending = [expression];
  for (let item = pending.pop(); item; item = pending.pop()) {
    const value = unwrapExpression(item);
    if (ts.isNumericLiteral(value)) continue;
    if (ts.isIdentifier(value)) {
      if (!initializedIdentifier(value, checker) || !(checker.getTypeAtLocation(value).flags & ts.TypeFlags.NumberLike))
        return false;
      continue;
    }
    if (!ts.isBinaryExpression(value) || value.operatorToken.kind !== ts.SyntaxKind.AsteriskToken) return false;
    pending.push(value.left, value.right);
  }
  return true;
}

function harmlessDelayOptions(expression: Expression, checker: CheckerAdapter): boolean {
  const options = unwrapExpression(expression);
  if (isUnshadowedGlobal(options, 'undefined', checker)) return true;
  return (
    ts.isObjectLiteralExpression(options) &&
    options.properties.every((property) => {
      if (!ts.isPropertyAssignment(property)) return false;
      const name = property.name;
      if (!ts.isIdentifier(name) && !ts.isStringLiteral(name)) return false;
      const value = unwrapExpression(property.initializer);
      return name.text === 'ref'
        ? value.kind === ts.SyntaxKind.TrueKeyword || value.kind === ts.SyntaxKind.FalseKeyword
        : name.text === 'signal' && isUnshadowedGlobal(value, 'undefined', checker);
    })
  );
}

// Timer delay validation and returned thenable adoption can reject before any later settlement.
function awaitsPlainDelay(node: AwaitExpression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(node.expression);
  if (!ts.isCallExpression(call) || call.arguments.length > 3 || call.arguments.some(ts.isSpreadElement)) return false;
  if (awaitsProjectDelayHelper(call, checker, (delay) => safeTimerDelay(delay, checker))) return true;
  const imported = importedMember(call.expression, checker);
  if (imported?.exported !== 'setTimeout' || !promiseTimerModules.has(imported.module)) return false;
  const [delay, result, options] = call.arguments;
  return (
    safeTimerDelay(delay, checker) &&
    (!result || primitiveValue(result, checker)) &&
    (!options || harmlessDelayOptions(options, checker))
  );
}

function safeTimerDelay(expression: Expression | undefined, checker: CheckerAdapter): boolean {
  const delay = unwrapExpression(expression);
  return !delay || isUnshadowedGlobal(delay, 'undefined', checker) || numericDelay(delay, checker);
}

export { awaitsPlainDelay, evaluatesSafely, primitiveValue, safeTimerDelay };
