// Whether `fetch(url, { ...options })` can get a `signal` from options a helper received as a parameter.
// Only helpers no other file can call are followed: a private method or a module function that is not
// exported, whose every use in its file is a direct call passing the options as an object literal.
import { ts } from '../../shared/analysis/compiler.js';
import {
  effectiveProperty,
  referencesOf,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type {
  BindingElement,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  SignatureDeclaration,
  SyntaxKind,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

/** Whether an options literal is known to carry no signal, own or inherited. */
type LacksSignal = (literal: ObjectLiteralExpression) => boolean;

// The options a spread names: a whole parameter, or one property destructured from a parameter.
interface ParameterOptions {
  parameter: ParameterDeclaration;
  property?: string;
  fallback?: Expression;
  binding: ParameterDeclaration | BindingElement;
}

function parameterOptions(expression: Expression, checker: CheckerAdapter): ParameterOptions | undefined {
  const spread = unwrapExpression(expression);
  if (!ts.isIdentifier(spread)) return;
  const declaration = checker.getSymbolAtLocation(spread)?.valueDeclaration;
  if (!declaration) return;
  if (ts.isParameter(declaration) && ts.isIdentifier(declaration.name) && !declaration.dotDotDotToken)
    return { parameter: declaration, fallback: declaration.initializer, binding: declaration };
  if (!ts.isBindingElement(declaration) || declaration.dotDotDotToken || !ts.isObjectBindingPattern(declaration.parent))
    return;
  const parameter = declaration.parent.parent;
  const key = declaration.propertyName ?? declaration.name;
  const property =
    ts.isObjectBindingPattern(key) || ts.isArrayBindingPattern(key) ? undefined : staticPropertyName(key);
  if (!ts.isParameter(parameter) || property === undefined) return;
  return { parameter, property, fallback: declaration.initializer, binding: declaration };
}

function isWriteTarget(node: Node): boolean {
  const parent = node.parent;
  if (ts.isBinaryExpression(parent)) {
    const kind = parent.operatorToken.kind;
    return parent.left === node && kind >= ts.SyntaxKind.FirstAssignment && kind <= ts.SyntaxKind.LastAssignment;
  }
  return ts.isDeleteExpression(parent) || ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent);
}

// The helper only spreads the options or reads their members, so nothing it does can add a signal.
function isOnlyRead(binding: ParameterDeclaration | BindingElement, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(binding.name)) return false;
  return referencesOf(binding.name, binding.getSourceFile(), checker).every((use) => {
    const parent = use.parent;
    if (ts.isSpreadAssignment(parent)) return true;
    return ts.isPropertyAccessExpression(parent) && parent.expression === use && !isWriteTarget(parent);
  });
}

const hasModifier = (node: Node, kind: SyntaxKind) =>
  (ts.canHaveModifiers(node) ? ts.getModifiers(node) : undefined)?.some((modifier) => modifier.kind === kind) ?? false;

// The name every call of the helper uses, when no code outside this file can reach it.
function fileLocalName(helper: SignatureDeclaration): Identifier | undefined {
  if (ts.isMethodDeclaration(helper) && hasModifier(helper, ts.SyntaxKind.PrivateKeyword))
    return ts.isIdentifier(helper.name) ? helper.name : undefined;
  if (ts.isFunctionDeclaration(helper) && !hasModifier(helper, ts.SyntaxKind.ExportKeyword)) return helper.name;
  const declaration = helper.parent;
  if (
    (ts.isArrowFunction(helper) || ts.isFunctionExpression(helper)) &&
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer === helper &&
    ts.isIdentifier(declaration.name) &&
    !hasModifier(declaration.parent.parent, ts.SyntaxKind.ExportKeyword)
  )
    return declaration.name;
}

// The call a reference to the helper makes, or undefined when the reference escapes (export, alias, argument).
function directCall(reference: Identifier): CallExpression | undefined {
  const access =
    ts.isPropertyAccessExpression(reference.parent) && reference.parent.name === reference
      ? reference.parent
      : reference;
  const call = access.parent;
  return ts.isCallExpression(call) && call.expression === access ? call : undefined;
}

// The options one call passes, judged against the helper's default when it passes none.
function callLacksSignal(call: CallExpression, options: ParameterOptions, lacksSignal: LacksSignal): boolean {
  const index = options.parameter.parent.parameters.indexOf(options.parameter);
  const argument = call.arguments[index] && unwrapExpression(call.arguments[index]);
  if (!argument || !ts.isObjectLiteralExpression(argument)) return false;
  if (options.property === undefined) return lacksSignal(argument);
  const property = effectiveProperty(argument, options.property);
  if (property === 'unknown') return false;
  if (property === undefined) return optionalFallbackLacksSignal(options.fallback, lacksSignal);
  const value = ts.isPropertyAssignment(property) ? unwrapExpression(property.initializer) : undefined;
  return value !== undefined && ts.isObjectLiteralExpression(value) && lacksSignal(value);
}

function optionalFallbackLacksSignal(fallback: Expression | undefined, lacksSignal: LacksSignal): boolean {
  if (!fallback) return true;
  const value = unwrapExpression(fallback);
  return ts.isObjectLiteralExpression(value) && lacksSignal(value);
}

// True when the spread options come from a parameter and every caller in the project passes options
// without a signal. Unknown callers or a helper other files can reach leave the answer open.
export function callersOmitSignal(expression: Expression, checker: CheckerAdapter, lacksSignal: LacksSignal): boolean {
  const options = parameterOptions(expression, checker);
  if (!options || !isOnlyRead(options.binding, checker)) return false;
  const name = fileLocalName(options.parameter.parent);
  if (!name) return false;
  const references = referencesOf(name, name.getSourceFile(), checker);
  return (
    references.length > 0 &&
    references.every((reference) => {
      const call = directCall(reference);
      return call !== undefined && callLacksSignal(call, options, lacksSignal);
    })
  );
}
