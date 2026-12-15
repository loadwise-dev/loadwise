import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import {
  constantTableLimit,
  finiteDomainLimit,
  isConstAssertion,
  mayChangeBefore,
  resolvedSymbol,
  writtenBindings,
  unchangedConstant,
  syncCallback,
  mayChange,
} from './collection-bindings.js';
import { isStandardArrayCall } from './repeated.js';
import { enumeratedArgument } from './collection-bounds.js';
import type { Expression, Identifier, Node, ObjectLiteralExpression, VariableStatement } from 'typescript';
import type { MethodCall } from '../types/method-call.js';
import type { CheckerAdapter } from '../../shared/types.js';

// A const string enum written as a table has the same finite key domain as an enum declaration.
function smallTable(literal: ObjectLiteralExpression, initializer: Expression): boolean {
  if (literal.properties.length <= constantTableLimit) return true;
  return (
    isConstAssertion(initializer) &&
    literal.properties.length <= finiteDomainLimit &&
    literal.properties.every(
      (entry) =>
        ts.isPropertyAssignment(entry) &&
        ts.isIdentifier(entry.name) &&
        ts.isStringLiteral(entry.initializer) &&
        entry.name.text === entry.initializer.text,
    )
  );
}

function localInitial(value: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isIdentifier(value)) return value;
  const constant = unchangedConstant(value, checker);
  if (!constant || constant.imported || writtenBindings(constant.scope, checker).aliases.has(value.text)) return;
  return ts.skipOuterExpressions(constant.binding.initializer);
}

// Each entry is a literal field declaration table. Reject spreads that could add runtime keys.
function enumeratesFixedRow(source: Expression, declaration: VariableStatement, checker: CheckerAdapter): boolean {
  const argument = enumeratedArgument(source, checker);
  const { declarations, flags } = declaration.declarationList;
  if (!hasBitFlag(flags, ts.NodeFlags.Const) || declarations.length !== 1 || !argument || !ts.isIdentifier(argument))
    return false;
  if (checker.getSymbolAtLocation(argument)?.valueDeclaration !== declarations[0]) return false;
  const row = declarations[0].initializer;
  if (!row || !ts.isElementAccessExpression(row) || !ts.isIdentifier(row.expression)) return false;
  const constant = unchangedConstant(row.expression, checker);
  if (!constant) return false;
  const table = ts.skipOuterExpressions(constant.binding.initializer);
  if (!ts.isObjectLiteralExpression(table) || table.properties.length > finiteDomainLimit) return false;
  return table.properties.every(
    (entry) =>
      ts.isPropertyAssignment(entry) &&
      ts.isObjectLiteralExpression(entry.initializer) &&
      entry.initializer.properties.length <= finiteDomainLimit &&
      !entry.initializer.properties.some(ts.isSpreadAssignment),
  );
}

function arrayMethod(value: Expression, name: string, checker: CheckerAdapter): value is MethodCall {
  return (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === name &&
    isStandardArrayCall(value, checker)
  );
}

function selectsFields(call: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return false;
  const factory = unchangedConstant(call.expression, checker)?.binding.initializer;
  if (!factory || !ts.isArrowFunction(factory) || !ts.isBlock(factory.body)) return false;
  const [declaration, result] = factory.body.statements;
  if (
    factory.body.statements.length !== 2 ||
    !ts.isVariableStatement(declaration) ||
    !ts.isReturnStatement(result) ||
    !result.expression
  )
    return false;
  return projectsAtMostOne(result.expression, declaration, checker);
}

function projectsAtMostOne(output: Expression, declaration: VariableStatement, checker: CheckerAdapter): boolean {
  if (arrayMethod(output, 'map', checker)) {
    const filtered = output.expression.expression;
    return (
      arrayMethod(filtered, 'filter', checker) &&
      enumeratesFixedRow(ts.skipOuterExpressions(filtered.expression.expression), declaration, checker)
    );
  }
  if (!arrayMethod(output, 'flatMap', checker)) return false;
  const callback = syncCallback(output.arguments[0]);
  if (!callback || !ts.isConditionalExpression(callback.body)) return false;
  return (
    [callback.body.whenTrue, callback.body.whenFalse].every(
      (branch) =>
        ts.isArrayLiteralExpression(branch) && branch.elements.length <= 1 && !branch.elements.some(ts.isSpreadElement),
    ) && enumeratesFixedRow(output.expression.expression, declaration, checker)
  );
}

// An exported list could be extended through another indexed read, e.g. table[key].push(...rows).
function onlyRegistryRead(name: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(name);
  function anotherRead(node: Node): true | undefined {
    if (ts.isImportDeclaration(node)) return;
    if (
      ts.isIdentifier(node) &&
      node !== name &&
      node.text === name.text &&
      checker.getSymbolAtLocation(node) === symbol
    )
      return true;
    return ts.forEachChild(node, anotherRead);
  }
  return !anotherRead(name.getSourceFile());
}

// A registry can precompute one field list per row, explicitly or by reducing over an enum.
export function selectsDeclaredFields(input: Expression, checker: CheckerAdapter): boolean {
  const lookup = localInitial(input, checker);
  if (!lookup || !ts.isElementAccessExpression(lookup) || !ts.isIdentifier(lookup.expression)) return false;
  const registry = unchangedConstant(lookup.expression, checker);
  if (!registry?.imported || !onlyRegistryRead(lookup.expression, checker)) return false;
  const table = ts.skipOuterExpressions(registry.binding.initializer);
  if (ts.isObjectLiteralExpression(table)) {
    return (
      table.properties.length > 0 &&
      table.properties.length <= finiteDomainLimit &&
      table.properties.every((entry) => ts.isPropertyAssignment(entry) && selectsFields(entry.initializer, checker))
    );
  }
  return precomputesLists(table, checker);
}

function precomputesLists(table: Expression, checker: CheckerAdapter): boolean {
  if (!arrayMethod(table, 'reduce', checker) || !enumeratesConstantTable(table.expression.expression, checker))
    return false;
  const seed = table.arguments[1] && ts.skipOuterExpressions(table.arguments[1]);
  if (!seed || !ts.isObjectLiteralExpression(seed) || seed.properties.length) return false;
  const callback = syncCallback(table.arguments[0]);
  if (!callback || !callback.parameters[0] || ts.isBlock(callback.body)) return false;
  if (mayChange(checker.getSymbolAtLocation(callback.parameters[0].name), callback.body, checker)) return false;
  const result = ts.skipOuterExpressions(callback.body);
  if (!ts.isObjectLiteralExpression(result) || result.properties.length !== 2) return false;
  const [spread, field] = result.properties;
  return (
    ts.isSpreadAssignment(spread) &&
    ts.isIdentifier(spread.expression) &&
    checker.getSymbolAtLocation(spread.expression)?.valueDeclaration === callback.parameters[0] &&
    ts.isPropertyAssignment(field) &&
    selectsFields(field.initializer, checker)
  );
}

export function enumeratesConstantTable(input: Expression, checker: CheckerAdapter): boolean {
  const argument = enumeratedArgument(input, checker);
  const identifier = argument && ts.skipOuterExpressions(argument);
  if (!identifier || !ts.isIdentifier(identifier)) return false;
  const symbol = checker.getSymbolAtLocation(identifier);
  const declarationSymbol = resolvedSymbol(identifier, checker);
  const binding = declarationSymbol?.valueDeclaration;
  if (
    !binding ||
    !ts.isVariableDeclaration(binding) ||
    !binding.initializer ||
    !hasBitFlag(binding.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const literal = ts.skipOuterExpressions(binding.initializer);
  if (
    !ts.isObjectLiteralExpression(literal) ||
    !smallTable(literal, binding.initializer) ||
    literal.properties.some(ts.isSpreadAssignment)
  )
    return false;
  const declaringScope = ts.findAncestor(binding, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!declaringScope) return false;
  const inSameFile = declaringScope.getSourceFile() === input.getSourceFile();
  return (
    !writtenBindings(declaringScope, checker).aliases.has(binding.name.getText()) &&
    (inSameFile || !writtenBindings(input.getSourceFile(), checker).aliases.has(identifier.text)) &&
    !mayChangeBefore(declarationSymbol, declaringScope, inSameFile ? input.pos : Infinity, checker) &&
    !mayChangeBefore(symbol, input.getSourceFile(), input.pos, checker)
  );
}
