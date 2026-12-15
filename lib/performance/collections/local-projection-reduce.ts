import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { constInitializer, identifiersByName, symbolOf } from '../../shared/analysis/ast-semantics.js';
import {
  finiteDomainLimit,
  maxBoundDepth,
  resolvedSymbol,
  unchangedConstant,
  writtenBindings,
  mayChange,
  isConstAssertion,
} from './collection-bindings.js';
import { enumeratedArgument } from './collection-bounds.js';
import { isStandardArrayCall } from './repeated.js';
import type { CallExpression, Expression, Identifier } from 'typescript';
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

// Passing a table to another local function is safe here only if it indexes the
// parameter and reads the result without adding fields or passing the row on.
function readsRow(use: Identifier, checker: CheckerAdapter): boolean {
  const call = use.parent;
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression) || call.arguments.some(ts.isSpreadElement))
    return false;
  const owner = constInitializer(call.expression, checker);
  if (!owner || !ts.isArrowFunction(owner)) return false;
  const parameter = owner.parameters[call.arguments.indexOf(use)];
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return false;
  return references(parameter.name, checker).every((reference) => {
    const read = reference.parent;
    if (!ts.isElementAccessExpression(read) || read.expression !== reference) return false;
    const row = read.parent;
    if (!ts.isVariableDeclaration(row) || !ts.isIdentifier(row.name)) return false;
    return references(row.name, checker).every((field) => {
      const access = field.parent;
      return (
        ts.isElementAccessExpression(access) && access.expression === field && ts.isVariableDeclaration(access.parent)
      );
    });
  });
}

function importedRegistry(name: Identifier, checker: CheckerAdapter) {
  const binding = resolvedSymbol(name, checker)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding) || !ts.isIdentifier(binding.name) || !binding.initializer) return;
  if (binding.getSourceFile() === name.getSourceFile()) return;
  const value = ts.isSatisfiesExpression(binding.initializer) ? binding.initializer.expression : binding.initializer;
  if (!isConstAssertion(value)) return;
  for (const use of references(binding.name, checker)) {
    const parent = use.parent;
    if (ts.isTypeQueryNode(parent)) continue;
    if (
      ts.isElementAccessExpression(parent) &&
      ts.isPropertyAccessExpression(parent.parent) &&
      ts.isBinaryExpression(parent.parent.parent) &&
      parent.parent.parent.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken
    )
      continue;
    if (
      !ts.isCallExpression(parent) ||
      parent.arguments[0] !== use ||
      parent.expression.getText() !== 'Object.prototype.hasOwnProperty.call'
    )
      return;
    const declaration = checker.getSymbolAtLocation(parent.expression)?.valueDeclaration;
    if (!declaration || !isDefaultLibrary(checker, declaration.getSourceFile())) return;
  }
  return constInitializer(binding.name, checker);
}

function projectsAnotherRow(use: Identifier, caller: CallExpression, checker: CheckerAdapter): boolean {
  const read = use.parent;
  if (!ts.isElementAccessExpression(read) || read.expression !== use) return false;
  const argument = ts.isSpreadAssignment(read.parent) ? read.parent.parent : read;
  const other = argument.parent;
  return (
    ts.isCallExpression(other) &&
    ts.isIdentifier(other.expression) &&
    checker.getSymbolAtLocation(other.expression) === checker.getSymbolAtLocation(caller.expression)
  );
}

function fixedRegistry(name: Identifier, caller: CallExpression, checker: CheckerAdapter) {
  const source = unchangedConstant(name, checker);
  const literal =
    source && !source.imported ? ts.skipOuterExpressions(source.binding.initializer) : importedRegistry(name, checker);
  if (!literal) return;
  if (!ts.isObjectLiteralExpression(literal) || !literal.properties.length) return;
  const scope = source && !source.imported ? source.scope : name.getSourceFile();
  const writes = writtenBindings(scope, checker);
  if (writes.aliases.has(name.text) || writes.mutated.has(checker.getSymbolAtLocation(name))) return;
  for (const use of references(name, checker)) {
    if (use === source?.binding.name || ts.isImportSpecifier(use.parent)) continue;
    if (projectsAnotherRow(use, caller, checker)) continue;
    if (!readsRow(use, checker)) return;
  }
  return literal;
}

function rowLookup(value: Expression, checker: CheckerAdapter) {
  let row = value;
  if (ts.isIdentifier(row)) {
    const binding = unchangedConstant(row, checker);
    if (!binding || binding.imported || mayChange(checker.getSymbolAtLocation(row), binding.scope, checker)) return;
    if (references(row, checker).some((other) => other !== binding.binding.name)) return;
    row = ts.skipOuterExpressions(binding.binding.initializer);
    if (ts.isConditionalExpression(row) && ts.isIdentifier(row.whenFalse) && row.whenFalse.text === 'undefined')
      row = row.whenTrue;
  }
  return row;
}

function declaredRowWidth(value: Expression, caller: CallExpression, checker: CheckerAdapter): number {
  const member = ts.isPropertyAccessExpression(value) ? value : undefined;
  const row = rowLookup(member?.expression ?? value, checker);
  if (!row || !ts.isElementAccessExpression(row) || !ts.isIdentifier(row.expression)) return Infinity;
  const registry = fixedRegistry(row.expression, caller, checker);
  if (!registry) return Infinity;
  let width = 0;
  for (const entry of registry.properties) {
    if (!ts.isPropertyAssignment(entry) || !ts.isObjectLiteralExpression(entry.initializer)) return Infinity;
    const fields = entry.initializer;
    if (!member) width = Math.max(width, literalWidth(fields));
    else {
      if (literalWidth(fields) > finiteDomainLimit) return Infinity;
      const selected = fields.properties.find(
        (field) => field.name && ts.isIdentifier(field.name) && field.name.text === member.name.text,
      );
      if (!selected || !ts.isPropertyAssignment(selected)) return Infinity;
      width = Math.max(width, literalWidth(selected.initializer));
    }
  }
  return width;
}

function fixedRowArgument(value: Expression, checker: CheckerAdapter): boolean {
  const caller = value.parent;
  if (!ts.isCallExpression(caller)) return false;
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
    return (
      literalWidth(value.right) <= finiteDomainLimit &&
      declaredRowWidth(value.left, caller, checker) <= finiteDomainLimit
    );
  if (ts.isObjectLiteralExpression(value)) {
    const [spread, ...fields] = value.properties;
    if (!spread || !ts.isSpreadAssignment(spread) || !fields.every(ts.isPropertyAssignment)) return false;
    return fields.length + declaredRowWidth(spread.expression, caller, checker) <= finiteDomainLimit;
  }
  return declaredRowWidth(value, caller, checker) <= finiteDomainLimit;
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
    if (!value || (!fixedArgument(value, checker) && !fixedRowArgument(value, checker))) return;
  }
  return 'This local helper enumerates only fixed fields supplied by its callers. Review if it starts accepting arbitrary records.';
}
