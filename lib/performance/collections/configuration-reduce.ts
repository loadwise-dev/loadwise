import { ts } from '../../shared/analysis/compiler.js';
import { isMemberCall } from '../../shared/analysis/ast-helpers.js';
import {
  constInitializer,
  importedMember,
  referencesOf,
  singleUseConstValue,
} from '../../shared/analysis/ast-semantics.js';
import { smallLiteralLimit, syncCallback } from './collection-bindings.js';
import { metadataProjectionReason } from './metadata-projection.js';
import { isStandardArrayCall, standardInterface } from './repeated.js';
import type { CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function isPathMember(expression: Expression, name: string, checker: CheckerAdapter): boolean {
  const binding = importedMember(expression, checker);
  return binding?.module === 'path' && binding.exported === name;
}

function pathPrefixes(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  const source = singleUseConstValue(input, checker);
  if (!source || !isMemberCall(source)) return false;
  const split =
    source.expression.name.text === 'filter' && isStandardArrayCall(source, checker)
      ? source.expression.expression
      : source;
  if (
    !isMemberCall(split) ||
    split.expression.name.text !== 'split' ||
    split.arguments.length !== 1 ||
    standardInterface(split, checker) !== 'String' ||
    !isPathMember(split.arguments[0], 'sep', checker)
  )
    return false;
  const callback = syncCallback(call.arguments[0]);
  const prefixes = callback?.parameters[0]?.name;
  const segment = callback?.parameters[1]?.name;
  if (!callback || !prefixes || !ts.isIdentifier(prefixes) || !segment || !ts.isIdentifier(segment)) return false;
  const body = ts.skipOuterExpressions(callback.body);
  if (!ts.isArrayLiteralExpression(body)) return false;
  return body.elements.some(
    (element) =>
      ts.isCallExpression(element) &&
      isPathMember(element.expression, 'join', checker) &&
      referencesOf(prefixes, element, checker).length > 0 &&
      element.arguments.some((arg) => ts.isIdentifier(arg) && arg.text === segment.text),
  );
}

function smallDefault(input: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const options = input.expression;
  if (
    !ts.isPropertyAccessExpression(options) ||
    options.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    options.name.text !== 'options'
  )
    return false;
  const owner = ts.findAncestor(input, ts.isClassDeclaration);
  const defaults = owner?.members.find(
    (member) =>
      ts.isGetAccessorDeclaration(member) && ts.isIdentifier(member.name) && member.name.text === 'defaultOptions',
  );
  if (!defaults || !ts.isGetAccessorDeclaration(defaults) || defaults.body?.statements.length !== 1) return false;
  const result = defaults.body.statements[0];
  if (!ts.isReturnStatement(result) || !result.expression || !ts.isObjectLiteralExpression(result.expression))
    return false;
  const object = result.expression;
  if (object.properties.some(ts.isSpreadAssignment)) return false;
  const field = object.properties.find(
    (property) => property.name && ts.isIdentifier(property.name) && property.name.text === input.name.text,
  );
  if (!field || !ts.isPropertyAssignment(field)) return false;
  const list = ts.isIdentifier(field.initializer) ? constInitializer(field.initializer, checker) : field.initializer;
  return (
    !!list &&
    ts.isArrayLiteralExpression(list) &&
    list.elements.length <= smallLiteralLimit &&
    !list.elements.some(ts.isSpreadElement)
  );
}

function shortcutMap(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(input) || !smallDefault(input, checker)) return false;
  const callback = syncCallback(call.arguments[0]);
  const key = callback?.parameters[1]?.name;
  if (!callback || !key || !ts.isIdentifier(key)) return false;
  const result = ts.skipOuterExpressions(callback.body);
  if (!ts.isObjectLiteralExpression(result)) return false;
  return result.properties.some((field) => {
    if (!ts.isPropertyAssignment(field) || !ts.isComputedPropertyName(field.name)) return false;
    const template = field.name.expression;
    if (
      !ts.isTemplateExpression(template) ||
      template.templateSpans.length !== 1 ||
      !/^(?:(?:Shift|Cmd|Ctrl|Alt|Mod|Meta)[+-])+$/i.test(template.head.text)
    )
      return false;
    const value = template.templateSpans[0].expression;
    return ts.isIdentifier(value) && value.text === key.text;
  });
}

function menuSeparators(call: CallExpression, checker: CheckerAdapter): boolean {
  const callback = syncCallback(call.arguments[0]);
  const item = callback?.parameters[1]?.name;
  if (!callback || !item || !ts.isIdentifier(item) || !ts.isBlock(callback.body)) return false;
  const guard = callback.body.statements[0];
  if (!guard || !ts.isIfStatement(guard)) return false;
  const condition = guard.expression;
  if (!ts.isBinaryExpression(condition) || condition.operatorToken.kind !== ts.SyntaxKind.AmpersandAmpersandToken)
    return false;
  const check = condition.left;
  const previous = condition.right;
  if (
    !ts.isBinaryExpression(previous) ||
    previous.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken ||
    !ts.isStringLiteral(previous.right) ||
    previous.right.text !== 'separator'
  )
    return false;
  if (
    !ts.isBinaryExpression(check) ||
    check.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken ||
    !ts.isStringLiteral(check.right) ||
    check.right.text !== 'separator' ||
    !ts.isPropertyAccessExpression(check.left) ||
    check.left.name.text !== 'name' ||
    !ts.isIdentifier(check.left.expression) ||
    check.left.expression.text !== item.text
  )
    return false;
  const descriptor = checker.getTypeAtLocation(item);
  return ['icon', 'title', 'name', 'shortcut'].every((name) => descriptor.getProperty(name));
}

// A plugin getter flattens the lists exposed by registered extensions. Check
// the element contract as well as the key so ordinary list getters stay actionable.
function extensionPlugins(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  if (!isMemberCall(input) || input.expression.name.text !== 'filter' || !isStandardArrayCall(input, checker))
    return false;
  const source = input.expression.expression;
  if (!ts.isPropertyAccessExpression(source) || source.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const getter = ts.findAncestor(call, ts.isFunctionLike);
  if (
    !getter ||
    !ts.isGetAccessorDeclaration(getter) ||
    !ts.isIdentifier(getter.name) ||
    !/Plugins$/i.test(getter.name.text)
  )
    return false;
  const callback = syncCallback(call.arguments[0]);
  const item = callback?.parameters[1];
  if (!callback || !item || !ts.isObjectBindingPattern(item.name) || item.name.elements.length !== 1) return false;
  const field = item.name.elements[0];
  if (
    field.propertyName ||
    field.dotDotDotToken ||
    !ts.isIdentifier(field.name) ||
    field.name.text !== getter.name.text
  )
    return false;
  const extension = checker.getTypeAtLocation(item);
  if (!['name', 'plugins', 'defaultOptions', getter.name.text].every((name) => extension.getProperty(name)))
    return false;
  const result = ts.skipOuterExpressions(callback.body);
  const key = getter.name.text;
  return (
    ts.isArrayLiteralExpression(result) &&
    result.elements.length === 2 &&
    result.elements.some(
      (element) =>
        ts.isSpreadElement(element) && ts.isIdentifier(element.expression) && element.expression.text === key,
    )
  );
}

export function configurationReduceReason(
  call: CallExpression,
  input: Expression,
  checker: CheckerAdapter,
): string | undefined {
  if (pathPrefixes(call, input, checker))
    return 'Builds prefixes of one filesystem path. The cost grows with path depth. Review unusually deep or untrusted paths.';
  if (shortcutMap(call, input, checker))
    return 'Registers keyboard shortcuts for a short default option list. Review overrides that supply many bindings.';
  if (menuSeparators(call, checker))
    return 'Filters separators in a menu of shortcut descriptors. Review menus generated from large runtime lists.';
  if (extensionPlugins(call, input, checker))
    return 'Aggregates plugin lists from registered extensions. Review large or frequently recomputed registries.';
  return metadataProjectionReason(call, input, checker);
}
