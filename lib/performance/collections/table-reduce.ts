import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { constInitializer, referencesOf, symbolOf } from '../../shared/analysis/ast-semantics.js';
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
import type {
  BindingElement,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  VariableStatement,
} from 'typescript';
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
  return hasLiteralRows(row.expression, checker);
}

function hasLiteralRows(name: Identifier, checker: CheckerAdapter): boolean {
  const constant = unchangedConstant(name, checker);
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

// Follow a destructured list parameter only through a private helper's sole call.
function listArgument(input: Identifier, checker: CheckerAdapter) {
  const binding = symbolOf(input, checker)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || binding.initializer || binding.dotDotDotToken) return;
  const pattern = binding.parent;
  if (!ts.isObjectBindingPattern(pattern) || !ts.isParameter(pattern.parent)) return;
  const owner = pattern.parent.parent;
  if (!ts.isArrowFunction(owner) || owner.parameters.length !== 1 || !ts.isVariableDeclaration(owner.parent)) return;
  const name = owner.parent.name;
  if (!ts.isIdentifier(name) || constInitializer(name, checker) !== owner || ts.getCombinedModifierFlags(owner.parent))
    return;
  if (exportedByName(name, checker)) return;
  if (!ts.isExternalModule(input.getSourceFile()) || referencesOf(input, owner.body, checker).length) return;
  return selectedArgument(name, binding, checker);
}

function exportedByName(name: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(name);
  return name.getSourceFile().statements.some(
    (statement) =>
      ts.isExportDeclaration(statement) &&
      !!statement.exportClause &&
      ts.isNamedExports(statement.exportClause) &&
      statement.exportClause.elements.some((entry) => {
        const local = entry.propertyName ?? entry.name;
        return ts.isIdentifier(local) && resolvedSymbol(local, checker) === symbol;
      }),
  );
}

function selectedArgument(name: Identifier, binding: BindingElement, checker: CheckerAdapter) {
  const calls = referencesOf(name, name.getSourceFile(), checker);
  if (calls.length !== 1) return;
  const call = calls[0].parent;
  if (!ts.isCallExpression(call) || call.expression !== calls[0]) return;
  const options = call.arguments[0];
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  const key = binding.propertyName ?? binding.name;
  if (!ts.isIdentifier(key)) return;
  const properties = options.properties.filter(
    (entry) => entry.name && ts.isIdentifier(entry.name) && entry.name.text === key.text,
  );
  if (properties.length !== 1 || !options.properties.every((entry) => entry.name && ts.isIdentifier(entry.name)))
    return;
  const property = properties[0];
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  if (ts.isPropertyAssignment(property)) return property.initializer;
}

// A map or a flatMap returning one literal entry cannot widen a filtered field list.
function preservesCount(output: Expression, checker: CheckerAdapter): output is MethodCall {
  if (arrayMethod(output, 'map', checker)) return true;
  if (!arrayMethod(output, 'flatMap', checker)) return false;
  const body = syncCallback(output.arguments[0])?.body;
  if (!body) return false;
  if (ts.isArrayLiteralExpression(body)) return body.elements.length <= 1 && !body.elements.some(ts.isSpreadElement);
  if (!ts.isBlock(body)) return false;
  const last = body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression || !ts.isArrayLiteralExpression(last.expression))
    return false;
  return (
    body.statements.slice(0, -1).every(ts.isVariableStatement) &&
    last.expression.elements.length <= 1 &&
    !last.expression.elements.some(ts.isSpreadElement)
  );
}

function projectedLiteralRows(input: Identifier, checker: CheckerAdapter): boolean {
  const argument = listArgument(input, checker);
  if (!argument || !ts.isIdentifier(argument)) return false;
  const binding = symbolOf(argument, checker)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding) || !ts.isIdentifier(binding.name)) return false;
  const uses = referencesOf(binding.name, binding.getSourceFile(), checker);
  if (
    !uses.every(
      (use) => use === argument || (ts.isPropertyAccessExpression(use.parent) && use.parent.name.text === 'length'),
    )
  )
    return false;
  const list = constInitializer(argument, checker);
  if (!list || !preservesCount(list, checker)) return false;
  return filteredRowValues(list.expression.expression, checker);
}

function filteredRowValues(filtered: Expression, checker: CheckerAdapter): boolean {
  if (!arrayMethod(filtered, 'filter', checker)) return false;
  const values = filtered.expression.expression;
  let source: Expression = values;
  if (ts.isIdentifier(values)) {
    const constant = unchangedConstant(values, checker);
    if (!constant || !ts.isIdentifier(constant.binding.name) || constant.imported) return false;
    if (referencesOf(constant.binding.name, constant.scope, checker).length !== 1) return false;
    source = constant.binding.initializer;
  }
  const row = enumeratedArgument(ts.skipOuterExpressions(source), checker);
  if (!row || !ts.isElementAccessExpression(row) || !ts.isIdentifier(row.expression)) return false;
  const table = unchangedConstant(row.expression, checker);
  // A third module can extend imported or exported rows before this enumeration.
  if (!table || table.imported || ts.getCombinedModifierFlags(table.binding) || exportedByName(row.expression, checker))
    return false;
  return onlyRegistryRead(row.expression, checker) && hasLiteralRows(row.expression, checker);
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
      node.parent !== symbol?.valueDeclaration &&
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
  if (ts.isIdentifier(input) && projectedLiteralRows(input, checker)) return true;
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
