// The options a logger was created with, read from its visible creations: the creating call, the
// parents of child loggers, `const` aliases, imports, destructurings and object-literal properties,
// and every write to a class logger property.
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal, staticPropertyName, unwrapExpression } from './ast-semantics.js';
import { declaringPackage, loggerLibraryOf } from './logger-libraries.js';
import type { BindingElement, CallExpression, Expression, NewExpression, Node, PropertyDeclaration } from 'typescript';
import type { CheckerAdapter } from '../types.js';

// Aliases, parents, imports and destructurings followed before the creation is treated as unknown.
const maxCreationDepth = 6;

// The values the visible creations write for one option, and whether some creation may set it in a
// way that cannot be read.
interface OptionSearch {
  values: Expression[];
  unknown: boolean;
}

function isUndefinedValue(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  return ts.isIdentifier(value) && isUnshadowedGlobal(value, 'undefined', checker);
}

// An option set to `undefined` is unset. A spread, a computed key that cannot be resolved, or
// options that are not an object literal may set it.
function readOptions(argument: Expression, option: string, checker: CheckerAdapter, search: OptionSearch): void {
  const options = unwrapExpression(argument);
  if (isUndefinedValue(options, checker)) return;
  if (!ts.isObjectLiteralExpression(options)) {
    search.unknown = true;
    return;
  }
  for (const property of options.properties) {
    if (ts.isSpreadAssignment(property)) {
      search.unknown = true;
      continue;
    }
    const name = staticPropertyName(property.name);
    if (name === undefined && ts.isComputedPropertyName(property.name)) search.unknown = true;
    if (name !== option) continue;
    if (ts.isPropertyAssignment(property)) {
      if (!isUndefinedValue(property.initializer, checker)) search.values.push(property.initializer);
    } else if (ts.isShorthandPropertyAssignment(property)) search.values.push(property.name);
    else search.unknown = true;
  }
}

// pino's `child(bindings, options)` takes its options second: the bindings are log fields, not
// options. A pino creation takes them first; a later argument is its destination stream.
function optionArguments(created: CallExpression | NewExpression, checker: CheckerAdapter): readonly Expression[] {
  const parameters = created.arguments ?? [];
  const callee = unwrapExpression(created.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'child')
    return loggerLibraryOf(callee, checker) === 'pino' ? parameters.slice(1) : parameters;
  const declaration = checker.getResolvedSignature(created)?.declaration;
  return declaration && declaringPackage(declaration) === 'pino' ? parameters.slice(0, 1) : parameters;
}

// A child logger inherits its parent's options.
function searchCreation(
  created: CallExpression | NewExpression,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionSearch,
): void {
  for (const argument of optionArguments(created, checker)) readOptions(argument, option, checker, search);
  const callee = unwrapExpression(created.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'child')
    searchLogger(callee.expression, option, checker, depth + 1, search);
}

// The initializer and every `this.<name> = ...` write inside the class: any of them may be the
// logger in use.
function searchProperty(
  declaration: PropertyDeclaration,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionSearch,
): void {
  if (declaration.initializer) searchLogger(declaration.initializer, option, checker, depth + 1, search);
  (function visit(node: Node): void {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const target = unwrapExpression(node.left);
      if (
        ts.isPropertyAccessExpression(target) &&
        checker.getSymbolAtLocation(target.name)?.valueDeclaration === declaration
      )
        searchLogger(node.right, option, checker, depth + 1, search);
    }
    ts.forEachChild(node, visit);
  })(declaration.parent);
}

// `const { logger } = deps`: the property of the object type the destructured value has. A source
// whose logger property is not a visible object-literal property may hold a configured logger.
function searchBinding(
  element: BindingElement,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionSearch,
): void {
  const holder = element.parent.parent;
  // A destructured parameter, like a parameter, is a logger whose creation is not visible.
  if (ts.isParameter(holder)) return;
  const key = element.propertyName ? staticPropertyName(element.propertyName) : element.name.getText();
  const source = ts.isVariableDeclaration(holder) ? holder.initializer : undefined;
  const property =
    key !== undefined && source && !element.dotDotDotToken && ts.isObjectBindingPattern(element.parent)
      ? checker.getPropertyOfType(checker.getTypeAtLocation(source), key)?.valueDeclaration
      : undefined;
  if (
    !source ||
    !(holder.parent.flags & ts.NodeFlags.Const) ||
    !property ||
    !(ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property))
  ) {
    search.unknown = true;
    return;
  }
  searchDeclaration(property, option, checker, depth + 1, search);
}

function searchDeclaration(
  declaration: Node,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionSearch,
): void {
  if (depth > maxCreationDepth) {
    search.unknown = true;
    return;
  }
  if (ts.isVariableDeclaration(declaration)) {
    // A `let` or `var` logger may be replaced later.
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) search.unknown = true;
    else if (declaration.initializer) searchLogger(declaration.initializer, option, checker, depth + 1, search);
  } else if (ts.isPropertyDeclaration(declaration)) searchProperty(declaration, option, checker, depth, search);
  else if (ts.isBindingElement(declaration)) searchBinding(declaration, option, checker, depth, search);
  else if (ts.isPropertyAssignment(declaration) || ts.isExportAssignment(declaration)) {
    const value = ts.isPropertyAssignment(declaration) ? declaration.initializer : declaration.expression;
    searchLogger(value, option, checker, depth + 1, search);
  } else if (ts.isShorthandPropertyAssignment(declaration)) {
    const value = checker.getShorthandAssignmentValueSymbol(declaration)?.valueDeclaration;
    if (value) searchDeclaration(value, option, checker, depth + 1, search);
  }
}

function searchLogger(
  receiver: Expression,
  option: string,
  checker: CheckerAdapter,
  depth: number,
  search: OptionSearch,
): void {
  if (depth > maxCreationDepth) {
    search.unknown = true;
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
}

// What the visible creations of `receiver` set for `option`, or undefined when some creation may set
// it in a way that cannot be read.
function loggerOptionValues(receiver: Expression, option: string, checker: CheckerAdapter): Expression[] | undefined {
  const search: OptionSearch = { values: [], unknown: false };
  searchLogger(receiver, option, checker, 0, search);
  return search.unknown ? undefined : search.values;
}

// Whether the logger `receiver` stands for may have been created with `option`. A logger whose
// creation is not visible (a parameter, an unknown factory's result) gives false.
function createdWithOption(receiver: Expression, option: string, checker: CheckerAdapter): boolean {
  const values = loggerOptionValues(receiver, option, checker);
  return values === undefined || values.length > 0;
}

export { createdWithOption, loggerOptionValues };
