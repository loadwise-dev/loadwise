import { ts } from '../../shared/analysis/compiler.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  memberAccess,
  referencesOf,
  singleUseConstValue,
} from '../../shared/analysis/ast-semantics.js';
import { fallbackOperators, maxBoundDepth, mayChange } from './collection-bindings.js';
import { isStandardArrayCall, standardInterface } from './repeated.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { ArrowFunction, Expression, Identifier, Node } from 'typescript';

// A typed configuration service can read settings from a deployment store as well as process.env.
function settingRead(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(value) || value.arguments.length !== 1) return false;
  const getter = value.expression;
  const key = value.arguments[0];
  if (
    !ts.isPropertyAccessExpression(getter) ||
    getter.name.text !== 'get' ||
    !ts.isIdentifier(getter.expression) ||
    !ts.isStringLiteralLike(key) ||
    !/^[A-Z][A-Z0-9_]*$/.test(key.text)
  )
    return false;
  const parameter = checker.getSymbolAtLocation(getter.expression)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !parameter.type || !ts.isTypeReferenceNode(parameter.type))
    return false;
  const type = parameter.type.typeName.getText() === 'Pick' ? parameter.type.typeArguments?.[0] : parameter.type;
  return !!type && ts.isTypeReferenceNode(type) && /Config(?:uration)?Service$/.test(type.typeName.getText());
}

// Settings can be compared with a previous snapshot before the parsed list is cached.
function comparisonOnly(reference: Identifier, checker: CheckerAdapter): boolean {
  const call = reference.parent;
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return false;
  const predicate = constInitializer(call.expression, checker);
  if (!predicate || !ts.isArrowFunction(predicate)) return false;
  const parameter = predicate.parameters[call.arguments.indexOf(reference)]?.name;
  if (!parameter || !ts.isIdentifier(parameter)) return false;
  const uses = referencesOf(parameter, predicate.body, checker);
  return (
    uses.length > 0 &&
    uses.every(
      ({ parent }) =>
        ts.isPropertyAccessExpression(parent) &&
        ts.isBinaryExpression(parent.parent) &&
        parent.parent.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken,
    )
  );
}

function soleArgument(helper: ArrowFunction, checker: CheckerAdapter): Identifier | undefined {
  const declaration = helper.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    !(declaration.parent.flags & ts.NodeFlags.Const) ||
    ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export
  )
    return;
  const uses = referencesOf(declaration.name, helper.getSourceFile(), checker);
  if (uses.length !== 1 || !ts.isCallExpression(uses[0].parent) || uses[0].parent.expression !== uses[0]) return;
  const call = uses[0].parent;
  return call.arguments.length === 1 && ts.isIdentifier(call.arguments[0]) ? call.arguments[0] : undefined;
}

function settingsObject(argument: Identifier, name: string, checker: CheckerAdapter): boolean {
  const properties = constInitializer(argument, checker);
  if (
    !properties ||
    !ts.isObjectLiteralExpression(properties) ||
    !ts.isVariableDeclaration(properties.parent) ||
    !ts.isIdentifier(properties.parent.name)
  )
    return false;
  if (
    !properties.properties.some(
      (property) => ts.isPropertyAssignment(property) && ts.isIdentifier(property.name) && property.name.text === name,
    )
  )
    return false;
  const owner = enclosingFunction(properties);
  if (enclosingFunction(argument) !== owner) return false;
  return (
    properties.properties.every(
      (property) =>
        ts.isPropertyAssignment(property) &&
        ts.isIdentifier(property.name) &&
        settingRead(property.initializer, checker),
    ) &&
    referencesOf(properties.parent.name, argument.getSourceFile(), checker).every(
      // A nested function declared later can run before the parser is called.
      (use) => (use.pos >= argument.pos && enclosingFunction(use) === owner) || comparisonOnly(use, checker),
    )
  );
}

function localSetting(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const binding = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (
    !binding ||
    !ts.isBindingElement(binding) ||
    binding.initializer ||
    binding.dotDotDotToken ||
    !ts.isObjectBindingPattern(binding.parent) ||
    !ts.isIdentifier(binding.name)
  )
    return false;
  const parameter = binding.parent.parent;
  if (!ts.isParameter(parameter) || !ts.isArrowFunction(parameter.parent) || parameter.parent.parameters.length !== 1)
    return false;
  if (referencesOf(binding.name, parameter.parent.body, checker).length !== 1) return false;
  const name = binding.propertyName ?? binding.name;
  const argument = soleArgument(parameter.parent, checker);
  return !!argument && ts.isIdentifier(name) && settingsObject(argument, name.text, checker);
}

function isEnvironmentRead(value: Expression, checker: CheckerAdapter): boolean {
  if (ts.isBinaryExpression(value) && fallbackOperators.has(value.operatorToken.kind)) {
    if (!isEmptyString(ts.skipOuterExpressions(value.right))) return false;
    value = ts.skipOuterExpressions(value.left);
  }
  const field = memberAccess(value);
  const env = field && memberAccess(field.receiver);
  return env?.name === 'env' && isUnshadowedGlobal(env.receiver, 'process', checker);
}

function isEmptyString(value: Expression): boolean {
  return ts.isStringLiteralLike(value) && value.text === '';
}

// A local reader may select between environment keys, with an empty default. One
// other return source is enough to keep the normal data-dependent warning.
function readsEnvironment(expression: Expression, checker: CheckerAdapter): boolean {
  const value = ts.isIdentifier(expression) ? constInitializer(expression, checker) : expression;
  if (!value) return localSetting(expression, checker);
  if (settingRead(value, checker)) return true;
  if (!ts.isCallExpression(value)) return isEnvironmentRead(value, checker);
  if (value.arguments.length || !ts.isIdentifier(value.expression)) return false;
  const symbol = checker.getSymbolAtLocation(value.expression);
  const fn = symbol?.valueDeclaration;
  if (
    !fn ||
    !ts.isFunctionDeclaration(fn) ||
    !fn.body ||
    fn.parameters.length ||
    fn.getSourceFile() !== value.getSourceFile() ||
    mayChange(symbol, fn.getSourceFile(), checker)
  )
    return false;
  let readsKey = false;
  function invalidReturn(node: Node): boolean {
    if (ts.isFunctionLike(node)) return false;
    if (!ts.isReturnStatement(node)) return ts.forEachChild(node, invalidReturn) ?? false;
    if (!node.expression) return true;
    const result = ts.skipOuterExpressions(node.expression);
    if (isEmptyString(result)) return false;
    const source = ts.isIdentifier(result) ? constInitializer(result, checker) : result;
    if (!source || !isEnvironmentRead(source, checker)) return true;
    readsKey = true;
    return false;
  }
  return !invalidReturn(fn.body) && readsKey;
}

// Spreading a parsed array into another array does not expose the original for mutation.
function listInitializer(receiver: Expression, checker: CheckerAdapter): Expression | undefined {
  const value = singleUseConstValue(receiver, checker);
  if (value || !ts.isIdentifier(receiver)) return value;
  const initializer = constInitializer(receiver, checker);
  if (
    !initializer ||
    !ts.isCallExpression(initializer) ||
    !ts.isVariableDeclaration(initializer.parent) ||
    !ts.isIdentifier(initializer.parent.name) ||
    ts.getCombinedModifierFlags(initializer.parent) & ts.ModifierFlags.Export
  )
    return;
  const uses = referencesOf(initializer.parent.name, receiver.getSourceFile(), checker);
  if (
    uses.every(
      (use) => use === receiver || (ts.isSpreadElement(use.parent) && ts.isArrayLiteralExpression(use.parent.parent)),
    )
  )
    return initializer;
}

// Environment lists can be large. Keep the advisory and distinguish their
// configuration-dependent size from a list parsed from request or stored data.
export function isEnvironmentList(receiver: Expression, checker: CheckerAdapter): boolean {
  let value = listInitializer(receiver, checker);
  for (let depth = 0; value && depth < maxBoundDepth; depth++) {
    if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
    const method = value.expression.name.text;
    const input = ts.skipOuterExpressions(value.expression.expression);
    if (method === 'split') {
      const [separator] = value.arguments;
      return (
        !!separator &&
        ts.isStringLiteralLike(separator) &&
        separator.text.length > 0 &&
        standardInterface(value, checker) === 'String' &&
        readsEnvironment(input, checker)
      );
    }
    if ((method !== 'map' && method !== 'filter') || !isStandardArrayCall(value, checker)) return false;
    value = input;
  }
  return false;
}
