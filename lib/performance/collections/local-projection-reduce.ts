import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, identifiersByName, symbolOf } from '../../shared/analysis/ast-semantics.js';
import { finiteDomainLimit, maxBoundDepth, resolvedSymbol } from './collection-bindings.js';
import { enumeratedArgument } from './collection-bounds.js';
import { isStandardArrayCall } from './repeated.js';
import type { Expression, Identifier } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function literalWidth(expression: Expression, depth = 0): number {
  const object = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(object) || depth > maxBoundDepth) return Infinity;
  let width = 0;
  for (const field of object.properties) {
    if (ts.isSpreadAssignment(field)) {
      const spread = ts.skipOuterExpressions(field.expression);
      const conditional =
        ts.isBinaryExpression(spread) && spread.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken;
      width += literalWidth(conditional ? spread.right : spread, depth + 1);
    } else if (
      ts.isShorthandPropertyAssignment(field) ||
      (ts.isPropertyAssignment(field) && !ts.isComputedPropertyName(field.name))
    ) {
      width++;
    } else return Infinity;
  }
  return width;
}

function references(name: Identifier, checker: CheckerAdapter): Identifier[] {
  const binding = symbolOf(name, checker);
  const candidates = identifiersByName(name.getSourceFile()).get(name.text) ?? [];
  return candidates.filter(
    (candidate) =>
      candidate !== name &&
      (symbolOf(candidate, checker) === binding ||
        (ts.isExportSpecifier(candidate.parent) && resolvedSymbol(candidate, checker) === binding)),
  );
}

function checkedFieldUse(use: Identifier, key?: string): Expression | 'read' | undefined {
  const access = use.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== use || access.name.text === '__proto__') return;
  const parent = access.parent;
  if (ts.isCallExpression(parent) && parent.expression === access) return;
  if (
    ts.isBinaryExpression(parent) &&
    parent.left === access &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  )
    return !key || access.name.text === key ? parent.right : 'read';
  // For a nested options object, permit a presence check but no aliases or deeper writes.
  if (key === access.name.text && !ts.isIfStatement(parent)) return;
  return 'read';
}

// Follow local options assembled with named assignments. A computed write or an
// escape leaves the key set open, even if the initializer was a literal.
function fixedArgument(argument: Expression, checker: CheckerAdapter): boolean {
  const member = ts.isPropertyAccessExpression(argument) ? argument : undefined;
  const root = member?.expression ?? argument;
  if (!ts.isIdentifier(root)) return literalWidth(argument) <= finiteDomainLimit;
  const initializer = constInitializer(root, checker);
  if (!initializer || !ts.isObjectLiteralExpression(initializer) || !ts.isVariableDeclaration(initializer.parent))
    return false;
  const scope = ts.findAncestor(initializer, ts.isFunctionLike);
  if (
    !scope ||
    scope !== ts.findAncestor(root, ts.isFunctionLike) ||
    ts.findAncestor(root, (node) => ts.isIterationStatement(node, false))
  )
    return false;
  let width = literalWidth(initializer);
  if (
    width > finiteDomainLimit ||
    (member &&
      initializer.properties.some(
        (field) => !field.name || !ts.isIdentifier(field.name) || field.name.text === member.name.text,
      ))
  )
    return false;
  let assigned = !member;
  for (const use of references(root, checker)) {
    if (use === initializer.parent.name) continue;
    if (ts.findAncestor(use, ts.isFunctionLike) !== scope) return false;
    if (use.pos > root.pos) continue;
    const value = checkedFieldUse(use, member?.name.text);
    if (!value) return false;
    if (value === 'read' || value === argument.parent) continue;
    if (!member) width++;
    else {
      if (literalWidth(value) > finiteDomainLimit) return false;
      assigned = true;
    }
  }
  return assigned && width <= finiteDomainLimit;
}

function directEnumeration(input: Expression, checker: CheckerAdapter) {
  if (
    ts.isCallExpression(input) &&
    ts.isPropertyAccessExpression(input.expression) &&
    input.expression.name.text === 'filter' &&
    isStandardArrayCall(input, checker)
  ) {
    return enumeratedArgument(input.expression.expression, checker);
  }
  return enumeratedArgument(input, checker);
}

export function localProjectionReason(input: Expression, checker: CheckerAdapter): string | undefined {
  const argument = directEnumeration(input, checker);
  if (!argument || !ts.isIdentifier(argument)) return;
  const parameter = symbolOf(argument, checker)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || parameter.dotDotDotToken || parameter.initializer) return;
  const owner = parameter.parent;
  if (!ts.isArrowFunction(owner) || !ts.isVariableDeclaration(owner.parent) || !ts.isIdentifier(owner.parent.name))
    return;
  const name = owner.parent.name;
  const statement = owner.parent.parent.parent;
  if (!ts.isExternalModule(name.getSourceFile())) return;
  if (!ts.isVariableStatement(statement) || statement.modifiers?.length || constInitializer(name, checker) !== owner)
    return;
  if (
    ts.findAncestor(argument, ts.isFunctionLike) !== owner ||
    ts.findAncestor(argument, (node) => ts.isIterationStatement(node, false)) ||
    references(argument, checker).some((use) => use !== parameter.name && use.pos < argument.pos)
  )
    return;
  const index = owner.parameters.indexOf(parameter);
  const callers = references(name, checker);
  if (!callers.length) return;
  for (const use of callers) {
    const call = use.parent;
    if (!ts.isCallExpression(call) || call.expression !== use || call.arguments.some(ts.isSpreadElement)) return;
    const value = call.arguments[index];
    if (!value || !fixedArgument(value, checker)) return;
  }
  return 'This local helper enumerates only fixed fields supplied by its callers. Review if it starts accepting arbitrary records.';
}
