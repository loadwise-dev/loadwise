import { isDefaultLibrary, ts } from './compiler.js';
import { isConst, returnStatements, valueLeaves } from './function-syntax.js';
import { requestParameterNames } from './function-summary-requests.js';
import { strip } from '../../security/request-forgery/shared.js';
import { isGuardedByCondition } from '../../security/taint/guards.js';
import type { Expression, Identifier, Node, ParameterDeclaration } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../types.js';
import type { FunctionWithBody } from '../types/function-summaries.js';

// Validators are short; a longer function is rarely a pure check and costs more to judge.
export const MAX_VALIDATOR_STATEMENTS = 20;

export function memberOnlyParametersOf(fn: FunctionWithBody, checker: CheckerAdapter): number[] {
  if (!ts.isBlock(fn.body) || fn.body.statements.length > MAX_VALIDATOR_STATEMENTS) return [];
  const returns = returnStatements(fn);
  const parameters: number[] = [];
  fn.parameters.forEach((parameter: ParameterDeclaration, parameterIndex: number) => {
    const symbol = ts.isIdentifier(parameter.name) ? checker.getSymbolAtLocation(parameter.name) : undefined;
    if (!symbol) return;
    let valued = 0;
    for (const statement of returns) {
      const leaves = statement.expression ? valueLeaves(statement.expression) : [];
      if (leaves.every(isNullishValue)) continue;
      const keyed = isGuardedByCondition(
        statement,
        (condition: Expression, truth: boolean) => truth && isTrustedMembership(condition, symbol, fn, checker),
      );
      if (!keyed) return;
      valued++;
    }
    if (valued > 0) parameters.push(parameterIndex);
  });
  return parameters;
}

function isNullishValue(node: Expression): boolean {
  const value = strip(node);
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isVoidExpression(value) ||
    (ts.isIdentifier(value) && value.text === 'undefined')
  );
}

// `known.has(parameter)` where `known` is a const built-in Map or Set that the function builds from
// values it does not take from its caller, only ever reads, and checks against the unmodified parameter.
function isTrustedMembership(
  condition: Expression,
  parameter: SymbolAdapter,
  fn: FunctionWithBody,
  checker: CheckerAdapter,
): boolean {
  const call = strip(condition);
  if (!ts.isCallExpression(call) || call.arguments.length !== 1) return false;
  const callee = strip(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'has' || call.questionDotToken) return false;
  const key = strip(call.arguments[0]);
  if (!ts.isIdentifier(key) || checker.getSymbolAtLocation(key) !== parameter) return false;
  const collection = strip(callee.expression);
  if (!ts.isIdentifier(collection)) return false;
  const collectionSymbol = checker.getSymbolAtLocation(collection);
  const declaration = collectionSymbol?.valueDeclaration;
  if (!declaration || !isConst(declaration) || ts.findAncestor(declaration, ts.isFunctionLike) !== fn) return false;
  return (
    isBuiltInCollection(collection, checker) &&
    !isReassigned(parameter, fn, checker) &&
    !refersToCallerInput(declaration.initializer, fn, checker, new Set()) &&
    isOnlyRead(collectionSymbol, declaration, fn, checker) &&
    !mentionsRequestObject(declaration.initializer)
  );
}

const builtInCollections = new Set(['Set', 'Map', 'ReadonlySet', 'ReadonlyMap']);

// Only the standard library's `has` is known to answer for the entries the collection was built from.
function isBuiltInCollection(collection: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(collection));
  const symbol = type.getSymbol();
  const declarations = symbol?.declarations ?? [];
  return (
    !!symbol &&
    builtInCollections.has(symbol.name) &&
    declarations.length > 0 &&
    declarations.every((declaration: Node) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

// A parameter is a caller value; a local is one when any value it was built from is, so aliases are
// followed. A local that is not const, or is used anywhere else and so could be filled there, counts
// as caller input.
function refersToCallerInput(
  node: Node | undefined,
  fn: FunctionWithBody,
  checker: CheckerAdapter,
  visited: Set<Node>,
): boolean {
  const value = strip(node);
  if (!value) return false;
  if (ts.isIdentifier(value)) {
    const symbol = checker.getSymbolAtLocation(value);
    const declaration = symbol?.valueDeclaration;
    if (!declaration) return false;
    if (ts.isParameter(declaration)) return true;
    if (!isWithin(declaration, fn) || visited.has(declaration)) return false;
    visited.add(declaration);
    if (!isConst(declaration)) return ts.isVariableDeclaration(declaration);
    if (usesOf(symbol, declaration, fn, checker) > 1) return true;
    return refersToCallerInput(declaration.initializer, fn, checker, visited);
  }
  return !!ts.forEachChild(value, (child: Node) => refersToCallerInput(child, fn, checker, visited) || undefined);
}

function isWithin(node: Node, fn: FunctionWithBody): boolean {
  return node.pos >= fn.pos && node.end <= fn.end && node.getSourceFile() === fn.getSourceFile();
}

function mentionsRequestObject(node: Node | undefined): boolean {
  const value = strip(node);
  if (!value) return false;
  if (ts.isIdentifier(value)) return requestParameterNames.has(value.text);
  return !!ts.forEachChild(value, (child: Node) => mentionsRequestObject(child) || undefined);
}

const readMethods = new Set(['has', 'get']);

// Every use of the collection, nested callbacks included, is a `.has()` or `.get()` call: any other
// use could add entries, directly or through an alias the collection escapes to.
function isOnlyRead(
  collection: SymbolAdapter | undefined,
  declaration: Node,
  fn: FunctionWithBody,
  checker: CheckerAdapter,
): boolean {
  return !someIdentifier(fn, (identifier: Identifier) => {
    if (identifier.parent === declaration || checker.getSymbolAtLocation(identifier) !== collection) return false;
    const access = identifier.parent;
    return !(
      ts.isPropertyAccessExpression(access) &&
      access.expression === identifier &&
      readMethods.has(access.name.text) &&
      ts.isCallExpression(access.parent) &&
      access.parent.expression === access
    );
  });
}

// Checking a reassigned parameter proves nothing about the value the caller still holds.
function isReassigned(parameter: SymbolAdapter, fn: FunctionWithBody, checker: CheckerAdapter): boolean {
  return someIdentifier(
    fn,
    (identifier: Identifier) => checker.getSymbolAtLocation(identifier) === parameter && isWriteTarget(identifier),
  );
}

function isWriteTarget(identifier: Identifier): boolean {
  let target: Node = identifier;
  while (
    ts.isParenthesizedExpression(target.parent) ||
    ts.isArrayLiteralExpression(target.parent) ||
    ts.isObjectLiteralExpression(target.parent) ||
    ts.isShorthandPropertyAssignment(target.parent) ||
    (ts.isPropertyAssignment(target.parent) && target.parent.initializer === target) ||
    ts.isSpreadElement(target.parent) ||
    ts.isSpreadAssignment(target.parent)
  )
    target = target.parent;
  const parent = target.parent;
  if (ts.isBinaryExpression(parent))
    return (
      parent.left === target &&
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    );
  if (ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent))
    return parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken;
  return (ts.isForOfStatement(parent) || ts.isForInStatement(parent)) && parent.initializer === target;
}

function usesOf(symbol: SymbolAdapter | undefined, declaration: Node, fn: FunctionWithBody, checker: CheckerAdapter) {
  let uses = 0;
  someIdentifier(fn, (identifier: Identifier) => {
    if (identifier.parent !== declaration && checker.getSymbolAtLocation(identifier) === symbol) uses++;
    return false;
  });
  return uses;
}

// Visits every identifier in `fn`, nested functions included, until `match` returns true.
function someIdentifier(fn: FunctionWithBody, match: (identifier: Identifier) => boolean): boolean {
  return !!(function walk(node: Node): true | undefined {
    if (ts.isIdentifier(node) && match(node)) return true;
    return ts.forEachChild(node, walk);
  })(fn.body);
}
