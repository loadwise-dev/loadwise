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
import type { CallExpression, Expression, Identifier, ParameterDeclaration } from 'typescript';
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

export function metadataProjectionReason(
  call: CallExpression,
  input: Expression,
  checker: CheckerAdapter,
): string | undefined {
  if (tupleFields(call, input, checker))
    return 'Projects named fields declared as a short tuple on one record. Review if the actual field list can grow.';
  if (moduleGlobs(call, input, checker))
    return 'Merges batches of source files found per glob pattern. Review many patterns or large overlapping result sets.';
  if (methodDocs(call, input, checker))
    return 'Indexes method documentation for one entry in an imported registry. Review generated registries with many methods.';
}
