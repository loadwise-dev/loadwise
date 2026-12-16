import { ts } from '../../shared/analysis/compiler.js';
import { isMemberCall } from '../../shared/analysis/ast-helpers.js';
import {
  constInitializer,
  importedMember,
  referencesOf,
  resolveImportedBinding,
} from '../../shared/analysis/ast-semantics.js';
import { smallLiteralLimit, syncCallback } from './collection-bindings.js';
import { enumeratedArgument } from './collection-bounds.js';
import type { CallExpression, Expression, Identifier, ParameterDeclaration, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function projectsName(result: Expression, field: Identifier): boolean {
  if (!ts.isObjectLiteralExpression(result)) return false;
  return result.properties.some((property) => {
    if (!ts.isPropertyAssignment(property) || !ts.isComputedPropertyName(property.name)) return false;
    const key = property.name.expression;
    return (
      ts.isPropertyAccessExpression(key) &&
      ts.isIdentifier(key.expression) &&
      key.expression.text === field.text &&
      key.name.text === 'name'
    );
  });
}

// A mutable tuple is evidence about the expected record shape, not a runtime limit.
function tupleFields(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(input) || !ts.isIdentifier(input.expression)) return false;
  const declaration = checker.getSymbolAtLocation(input.name)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isPropertySignature(declaration) ||
    !declaration.type ||
    !ts.isTupleTypeNode(declaration.type)
  )
    return false;
  const fields = declaration.type.elements;
  if (
    fields.length > smallLiteralLimit ||
    fields.some((field) => ts.isRestTypeNode(field) || (ts.isNamedTupleMember(field) && field.dotDotDotToken))
  )
    return false;
  const callback = syncCallback(call.arguments[0]);
  const item = callback?.parameters[1]?.name;
  if (
    !callback ||
    !item ||
    !ts.isIdentifier(item) ||
    ts.isBlock(callback.body) ||
    !projectsName(ts.skipOuterExpressions(callback.body), item)
  )
    return false;
  const type = checker.getTypeAtLocation(item);
  if (!type.getProperty('name') || !type.getProperty('values')) return false;
  const owner = checker.getSymbolAtLocation(input.expression)?.valueDeclaration;
  return referencesOf(input.expression, input.getSourceFile(), checker).every((use) => {
    if (use.parent === owner || use.pos >= input.pos) return true;
    return ts.isPropertyAccessExpression(use.parent) && use.parent.name.text !== input.name.text;
  });
}

function filtersSourceFiles(call: CallExpression, parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const { name, initializer } = parameter;
  if (
    !ts.isIdentifier(name) ||
    !initializer ||
    !ts.isArrayLiteralExpression(initializer) ||
    !initializer.elements.length ||
    !initializer.elements.every((entry) => ts.isStringLiteral(entry) && /^\.[cm]?[jt]sx?$/.test(entry.text))
  )
    return false;
  const files = call.parent;
  if (!ts.isVariableDeclaration(files) || !ts.isIdentifier(files.name)) return false;
  return referencesOf(files.name, parameter.parent, checker).some((use) => {
    const filter = use.parent.parent;
    return (
      isMemberCall(filter) &&
      filter.expression.expression === use &&
      filter.expression.name.text === 'filter' &&
      referencesOf(name, filter, checker).length > 0
    );
  });
}

function moduleGlobs(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const parameter = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !ts.isFunctionLike(parameter.parent)) return false;
  const callback = syncCallback(call.arguments[0]);
  const pattern = callback?.parameters[1]?.name;
  if (!callback || !pattern || !ts.isIdentifier(pattern) || !ts.isBlock(callback.body)) return false;
  const statement = callback.body.statements[0];
  if (
    !statement ||
    !ts.isReturnStatement(statement) ||
    !statement.expression ||
    !isMemberCall(statement.expression) ||
    statement.expression.expression.name.text !== 'concat'
  )
    return false;
  const glob = statement.expression.arguments[0];
  if (!glob || !ts.isCallExpression(glob) || !referencesOf(pattern, glob, checker).length) return false;
  const binding = importedMember(glob.expression, checker);
  if (binding?.module !== 'glob' || (binding.exported !== 'globSync' && binding.exported !== 'sync')) return false;
  return parameter.parent.parameters.some((option) => filtersSourceFiles(call, option, checker));
}

function methodDocs(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  if (!isMemberCall(input) || input.expression.name.text !== 'entries') return false;
  const dictionary = enumeratedArgument(input, checker);
  if (
    !dictionary ||
    !ts.isPropertyAccessExpression(dictionary) ||
    !ts.isIdentifier(dictionary.expression) ||
    !['methods', 'functions'].includes(dictionary.name.text)
  )
    return false;
  const lookup = constInitializer(dictionary.expression, checker);
  if (
    !lookup ||
    !isMemberCall(lookup) ||
    lookup.expression.name.text !== 'find' ||
    !resolveImportedBinding(lookup.expression.expression, checker)
  )
    return false;
  const callback = syncCallback(call.arguments[0]);
  const pair = callback?.parameters[1]?.name;
  if (!callback || !pair || !ts.isArrayBindingPattern(pair) || !ts.isBlock(callback.body)) return false;
  const value = pair.elements[1];
  const result = callback.body.statements.at(-1);
  if (
    !value ||
    !ts.isBindingElement(value) ||
    !ts.isIdentifier(value.name) ||
    !result ||
    !ts.isReturnStatement(result) ||
    !result.expression
  )
    return false;
  return referencesOf(value.name, result.expression, checker).some(
    (reference) =>
      ts.isPropertyAccessExpression(reference.parent) && ['doc', 'documentation'].includes(reference.parent.name.text),
  );
}

function schemaParameter(input: Expression, checker: CheckerAdapter): ParameterDeclaration | undefined {
  if (!ts.isIdentifier(input)) return;
  const parameter = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !parameter.type || !ts.isArrayTypeNode(parameter.type)) return;
  const item = parameter.type.elementType;
  if (!ts.isTypeReferenceNode(item) || !ts.isIdentifier(item.typeName)) return;
  const specifier = checker.getSymbolAtLocation(item.typeName)?.declarations?.find(ts.isImportSpecifier);
  if (specifier && /(?:Field|Column)Metadata$/.test((specifier.propertyName ?? specifier.name).text)) return parameter;
}

function fieldProperty(expression: Expression, item: Identifier, name: string): boolean {
  return (
    ts.isPropertyAccessExpression(expression) &&
    expression.name.text === name &&
    ts.isIdentifier(expression.expression) &&
    expression.expression.text === item.text
  );
}

function appendedValue(statement: Statement): Expression | undefined {
  if (!ts.isReturnStatement(statement)) return;
  const list = statement.expression;
  if (!list || !ts.isArrayLiteralExpression(list) || list.elements.length !== 2) return;
  if (ts.isSpreadElement(list.elements[0])) return list.elements[1];
}

function compositeCondition(guard: Statement, item: Identifier, checker: CheckerAdapter): boolean {
  if (!ts.isIfStatement(guard) || guard.elseStatement) return false;
  const predicate = guard.expression;
  if (
    !ts.isCallExpression(predicate) ||
    !ts.isIdentifier(predicate.expression) ||
    !predicate.arguments.some((arg) => fieldProperty(arg, item, 'type'))
  )
    return false;
  const branch = guard.thenStatement;
  if (!ts.isBlock(branch) || branch.statements.length !== 1) return false;
  const output = appendedValue(branch.statements[0]);
  if (
    !output ||
    !ts.isSpreadElement(output) ||
    !isMemberCall(output.expression) ||
    output.expression.expression.name.text !== 'entries'
  )
    return false;
  const formatted = enumeratedArgument(output.expression, checker);
  return !!formatted && ts.isCallExpression(formatted) && ts.isIdentifier(formatted.expression);
}

// The field selects a condition from a separate input. Iterating query results
// or constructing one operation per record is a different cost profile.
function schemaConditions(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  const parameter = schemaParameter(input, checker);
  if (!parameter) return false;
  const callback = syncCallback(call.arguments[0]);
  const item = callback?.parameters[1]?.name;
  if (!callback || !item || !ts.isIdentifier(item) || !ts.isBlock(callback.body)) return false;
  const statements = callback.body.statements;
  const [guard, result] = statements;
  if (statements.length !== 2 || !compositeCondition(guard, item, checker)) return false;
  const pair = appendedValue(result);
  if (!pair || !ts.isArrayLiteralExpression(pair) || pair.elements.length !== 2) return false;
  const [name, value] = pair.elements;
  if (
    !fieldProperty(name, item, 'name') ||
    !ts.isElementAccessExpression(value) ||
    !fieldProperty(value.argumentExpression, item, 'name')
  )
    return false;
  const condition = value.expression;
  if (!ts.isPropertyAccessExpression(condition) || condition.name.text !== 'where') return false;
  let root = condition.expression;
  while (ts.isPropertyAccessExpression(root)) root = root.expression;
  if (!ts.isIdentifier(root)) return false;
  const source = checker.getSymbolAtLocation(root)?.valueDeclaration;
  return !!source && source !== parameter && ts.isParameter(source) && source.parent === parameter.parent;
}

function keepsEntries(call: CallExpression): boolean {
  const callback = syncCallback(call.arguments[0]);
  const pair = callback?.parameters[1]?.name;
  if (!callback || !pair || !ts.isArrayBindingPattern(pair) || ts.isBlock(callback.body)) return false;
  const [name, value] = pair.elements;
  if (
    !name ||
    !value ||
    !ts.isBindingElement(name) ||
    !ts.isBindingElement(value) ||
    !ts.isIdentifier(name.name) ||
    !ts.isIdentifier(value.name)
  )
    return false;
  const body = ts.skipOuterExpressions(callback.body);
  if (!ts.isObjectLiteralExpression(body) || body.properties.length !== 2) return false;
  const field = body.properties[1];
  return (
    ts.isPropertyAssignment(field) &&
    ts.isComputedPropertyName(field.name) &&
    ts.isIdentifier(field.name.expression) &&
    field.name.expression.text === name.name.text &&
    ts.isIdentifier(field.initializer) &&
    field.initializer.text === value.name.text
  );
}

function relationFields(input: Expression, checker: CheckerAdapter): boolean {
  if (!isMemberCall(input) || input.expression.name.text !== 'filter') return false;
  const entries = input.expression.expression;
  if (!isMemberCall(entries) || entries.expression.name.text !== 'entries') return false;
  const fields = enumeratedArgument(entries, checker);
  if (!fields || !ts.isIdentifier(fields) || fields.text !== 'attributes') return false;
  const callback = syncCallback(input.arguments[0]);
  const pair = callback?.parameters[0]?.name;
  if (!callback || !pair || !ts.isArrayBindingPattern(pair)) return false;
  const value = pair.elements[1];
  if (!value || !ts.isBindingElement(value) || !ts.isIdentifier(value.name)) return false;
  const body = callback.body;
  const result = ts.isBlock(body) ? body.statements[0] : body;
  if (!result) return false;
  let condition = ts.isReturnStatement(result) ? result.expression : result;
  while (
    condition &&
    ts.isBinaryExpression(condition) &&
    condition.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken
  )
    condition = condition.left;
  return (
    !!condition &&
    ts.isBinaryExpression(condition) &&
    condition.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    fieldProperty(condition.left, value.name, 'type') &&
    ts.isStringLiteral(condition.right) &&
    condition.right.text === 'relation'
  );
}

export function metadataProjectionReason(
  call: CallExpression,
  input: Expression,
  checker: CheckerAdapter,
): string | undefined {
  if (relationFields(input, checker) && keepsEntries(call))
    return 'Selects relation attributes from a model definition. Review generated models with many relations.';
  if (tupleFields(call, input, checker))
    return 'Projects named fields declared as a short tuple on one record. Review if the actual field list can grow.';
  if (moduleGlobs(call, input, checker))
    return 'Merges batches of source files found per glob pattern. Review many patterns or large overlapping result sets.';
  if (methodDocs(call, input, checker))
    return 'Indexes method documentation for one entry in an imported registry. Review generated registries with many methods.';
  if (schemaConditions(call, input, checker))
    return 'Projects schema fields into conditions for one where clause. Review wide schemas and frequently repeated projections.';
}
