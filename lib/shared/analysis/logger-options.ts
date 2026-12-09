// The options a logger was created with, read from its visible creations: the creating call, the
// parents of child loggers, `const` aliases, imports, destructurings and object-literal properties,
// and every write to a class logger property.
import { ts } from '../../performance/engine/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  staticPropertyName,
  unwrapExpression,
} from './ast-semantics.js';
import { declaringPackage, loggerLibraryOf } from './logger-libraries.js';
import { stableConstValue } from './stable-const-value.js';
import type { BindingElement, CallExpression, Expression, NewExpression, Node, PropertyDeclaration } from 'typescript';
import type { CheckerAdapter, SymbolAdapter, TypeAdapter } from '../types.js';

// Aliases, parents, imports and destructurings followed before the creation is treated as unknown.
const maxCreationDepth = 6;

// Each possible creation keeps its own setting, including a known absent option.
type OptionValue = Expression | 'unknown' | undefined;

function isUndefinedValue(value: Expression, checker: CheckerAdapter): boolean {
  return ts.isIdentifier(value) && isUnshadowedGlobal(value, 'undefined', checker);
}

function readsLoggerValue(reference: Node, checker: CheckerAdapter): boolean {
  let node = reference;
  // A direct logger option or binding is read by the logger.
  while (
    ts.isPropertyAssignment(node.parent) ||
    ts.isShorthandPropertyAssignment(node.parent) ||
    ts.isObjectLiteralExpression(node.parent) ||
    ts.isArrayLiteralExpression(node.parent)
  )
    node = node.parent;
  const call = node.parent;
  if (!ts.isCallExpression(call) || !call.arguments.some((argument) => argument === node)) return false;
  const declaration = checker.getResolvedSignature(call)?.declaration;
  const packageName = declaration && declaringPackage(declaration);
  return packageName === 'pino' || packageName === 'bunyan';
}

function optionObject(argument: Expression, checker: CheckerAdapter): Expression | undefined {
  return stableConstValue(argument, checker, (reference) => readsLoggerValue(reference, checker));
}

function optionSpread(argument: Expression, checker: CheckerAdapter) {
  const value = optionObject(argument, checker);
  if (value && ts.isObjectLiteralExpression(value)) return value;
}

function readOption(argument: Expression, option: string, checker: CheckerAdapter): OptionValue {
  const options = optionObject(argument, checker);
  if (!options) return 'unknown';
  if (isUndefinedValue(options, checker) || options.kind === ts.SyntaxKind.NullKeyword) return;
  if (!ts.isObjectLiteralExpression(options)) return 'unknown';
  const property = effectiveProperty(options, option, {
    guardSpreadGetters: true,
    resolveSpread: (expression) => optionSpread(expression, checker),
  });
  if (!property) return;
  if (property === 'unknown') return property;
  let value: Expression;
  if (ts.isPropertyAssignment(property)) value = unwrapExpression(property.initializer);
  else if (ts.isShorthandPropertyAssignment(property)) value = property.name;
  else return 'unknown';
  // A const can carry the unset value through a shorthand property or another alias.
  let resolved = value;
  for (let depth = 0; depth < maxCreationDepth && ts.isIdentifier(resolved); depth++) {
    const initializer = constInitializer(resolved, checker);
    if (!initializer) break;
    resolved = initializer;
  }
  if (isUndefinedValue(resolved, checker)) return;
  if (
    option === 'redact' &&
    (resolved.kind === ts.SyntaxKind.NullKeyword || resolved.kind === ts.SyntaxKind.FalseKeyword)
  )
    return;
  return value;
}

function isWritableOrPathType(type: TypeAdapter): boolean {
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) return false;
  if (type.flags & (ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike)) return true;
  return Boolean(type.getProperty('write'));
}

// Pino treats a destination passed by itself as a stream, so the logger receives its defaults.
function isPinoDestination(argument: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(argument);
  const members =
    type.isUnion() && type.types
      ? type.types.filter((member) => !(member.flags & (ts.TypeFlags.Null | ts.TypeFlags.Undefined)))
      : [type];
  if (members.length > 0 && members.every(isWritableOrPathType)) return true;
  const value = optionObject(argument, checker);
  if (!value) return false;
  if (ts.isStringLiteralLike(value)) return true;
  if (!ts.isCallExpression(value)) return false;
  const binding = importedMember(value.expression, checker);
  if (!binding) return false;
  if (binding.module === 'pino') return binding.exported === 'destination' || binding.exported === 'transport';
  return (binding.module === 'node:fs' || binding.module === 'fs') && binding.exported === 'createWriteStream';
}

// pino's `child(bindings, options)` takes its options second: the bindings are log fields, not
// options. A pino creation takes them first; a later argument is its destination stream.
function optionArguments(created: CallExpression | NewExpression, checker: CheckerAdapter): readonly Expression[] {
  const parameters = created.arguments ?? [];
  const callee = unwrapExpression(created.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'child')
    return loggerLibraryOf(callee, checker) === 'pino' ? parameters.slice(1) : parameters;
  const declaration = checker.getResolvedSignature(created)?.declaration;
  if (!declaration || declaringPackage(declaration) !== 'pino') return parameters;
  const [first] = parameters;
  return first && !(parameters.length === 1 && isPinoDestination(first, checker)) ? [first] : [];
}

// A child logger inherits its parent's options.
function searchCreation(
  created: CallExpression | NewExpression,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionValue[],
): void {
  const callee = unwrapExpression(created.expression);
  const child = ts.isPropertyAccessExpression(callee) && callee.name.text === 'child';
  let configured = false;
  for (const argument of optionArguments(created, checker)) {
    const value = readOption(argument, option, checker);
    if (value === undefined) continue;
    search.push(value);
    // Pino replaces the inherited redactor when the child supplies its own.
    if (option === 'redact') return;
    configured = true;
  }
  if (child) searchLogger(callee.expression, option, checker, depth + 1, search);
  else if (!configured) search.push(undefined);
}

// The initializer and every `this.<name> = ...` write inside the class: any of them may be the
// logger in use.
function searchProperty(
  declaration: PropertyDeclaration,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionValue[],
): void {
  if (declaration.initializer) searchLogger(declaration.initializer, option, checker, depth + 1, search);
  (function visit(node: Node): void {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const target = unwrapExpression(node.left);
      if (
        ts.isPropertyAccessExpression(target) &&
        unwrapExpression(target.expression).kind === ts.SyntaxKind.ThisKeyword &&
        checker.getSymbolAtLocation(target.name)?.valueDeclaration === declaration
      )
        searchLogger(node.right, option, checker, depth + 1, search);
    }
    ts.forEachChild(node, visit);
  })(declaration.parent);
}

function typeCanBeUndefined(type: TypeAdapter): boolean {
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Undefined | ts.TypeFlags.Void)) return true;
  return Boolean(type.isUnion() && type.types?.some(typeCanBeUndefined));
}

function propertyCanBeUndefined(
  propertySymbol: SymbolAdapter | undefined,
  property: Node | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!propertySymbol || !property) return true;
  if (ts.isPropertyAssignment(property)) return typeCanBeUndefined(checker.getTypeAtLocation(property.initializer));
  if (ts.isShorthandPropertyAssignment(property)) return typeCanBeUndefined(checker.getTypeAtLocation(property.name));
  return (
    Boolean(propertySymbol.flags & ts.SymbolFlags.Optional) || typeCanBeUndefined(checker.getTypeAtLocation(property))
  );
}

// `const { logger } = deps`: the property of the object type the destructured value has. A source
// whose logger property is not a visible object-literal property may hold a configured logger.
function searchBinding(
  element: BindingElement,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionValue[],
): void {
  const holder = element.parent.parent;
  // A destructured parameter, like a parameter, is a logger whose creation is not visible.
  if (ts.isParameter(holder)) {
    search.push(undefined);
    if (element.initializer) searchLogger(element.initializer, option, checker, depth + 1, search);
    return;
  }
  const key = element.propertyName ? staticPropertyName(element.propertyName) : element.name.getText();
  const source = ts.isVariableDeclaration(holder) ? holder.initializer : undefined;
  const propertySymbol =
    key !== undefined && source && !element.dotDotDotToken && ts.isObjectBindingPattern(element.parent)
      ? checker.getPropertyOfType(checker.getTypeAtLocation(source), key)
      : undefined;
  const property = propertySymbol?.valueDeclaration;
  if (element.initializer && propertyCanBeUndefined(propertySymbol, property, checker))
    searchLogger(element.initializer, option, checker, depth + 1, search);
  if (
    !source ||
    !(holder.parent.flags & ts.NodeFlags.Const) ||
    !property ||
    !(ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property))
  ) {
    if (!element.initializer || property !== undefined) search.push('unknown');
    return;
  }
  if (
    element.initializer &&
    ts.isPropertyAssignment(property) &&
    isUndefinedValue(unwrapExpression(property.initializer), checker)
  )
    return;
  searchDeclaration(property, option, checker, depth + 1, search);
}

function searchDeclaration(
  declaration: Node,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionValue[],
): void {
  if (depth > maxCreationDepth) {
    search.push('unknown');
    return;
  }
  if (ts.isVariableDeclaration(declaration)) {
    // A `let` or `var` logger may be replaced later.
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) search.push('unknown');
    else if (declaration.initializer) searchLogger(declaration.initializer, option, checker, depth + 1, search);
    else search.push(undefined);
  } else if (ts.isPropertyDeclaration(declaration)) searchProperty(declaration, option, checker, depth, search);
  else if (ts.isBindingElement(declaration)) searchBinding(declaration, option, checker, depth, search);
  else if (ts.isPropertyAssignment(declaration) || ts.isExportAssignment(declaration)) {
    const value = ts.isPropertyAssignment(declaration) ? declaration.initializer : declaration.expression;
    searchLogger(value, option, checker, depth + 1, search);
  } else if (ts.isShorthandPropertyAssignment(declaration)) {
    const value = checker.getShorthandAssignmentValueSymbol(declaration)?.valueDeclaration;
    if (value) searchDeclaration(value, option, checker, depth + 1, search);
    else search.push(undefined);
  } else search.push(undefined);
}

function searchLogger(
  receiver: Expression,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionValue[],
): void {
  if (depth > maxCreationDepth) {
    search.push('unknown');
    return;
  }
  const logger = unwrapExpression(receiver);
  if (ts.isCallExpression(logger) || ts.isNewExpression(logger))
    return searchCreation(logger, option, checker, depth, search);
  // Either branch may be the logger in use.
  if (ts.isConditionalExpression(logger)) {
    searchLogger(logger.whenTrue, option, checker, depth + 1, search);
    return searchLogger(logger.whenFalse, option, checker, depth + 1, search);
  }
  const name = ts.isIdentifier(logger) ? logger : ts.isPropertyAccessExpression(logger) ? logger.name : undefined;
  let symbol = name && checker.getSymbolAtLocation(name);
  // An imported logger: its creation in the exporting module.
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (declaration) searchDeclaration(declaration, option, checker, depth, search);
  else search.push(undefined);
}

// A known missing option is preserved separately from a creation whose options are opaque.
function loggerOptionValues(receiver: Expression, option: string, checker: CheckerAdapter): OptionValue[] {
  const search: OptionValue[] = [];
  searchLogger(receiver, option, checker, 0, search);
  return search;
}

// Whether a creation of this logger may have set the option.
function createdWithOption(receiver: Expression, option: string, checker: CheckerAdapter): boolean {
  return loggerOptionValues(receiver, option, checker).some((value) => value !== undefined);
}

export { createdWithOption, loggerOptionValues, optionObject, optionSpread };
