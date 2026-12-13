import { ts } from '../../shared/analysis/compiler.js';
import { consumesPrismaQuery, prismaModelName } from '../orm/prisma.js';
import { isProjectFunction, operationFamily, signatureDeclaration } from '../query-loops/service-call-resolution.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { isReassigned } from '../../security/taint/guards.js';
import { constSource, containsMatchingNode, MAX_SOURCE_DEPTH, valueSymbol } from './phase5-ast.js';
import type {
  CallExpression,
  ClassLikeDeclaration,
  Expression,
  ElementAccessExpression,
  Identifier,
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter, SymbolAdapter } from '../../shared/types.js';

const resolverDecorators = new Set(['Resolver']);
const listDecorators = new Set(['Query', 'ResolveField', 'ResolveProperty']);
const httpClients = ['@nestjs/axios', 'axios', 'got', 'ky', 'undici', 'node-fetch'];
const httpMethods = new Set(['get', 'request', 'fetch']);
const maxServiceHops = 3;
const listModelsByProgram = new WeakMap<ProgramAdapter, ReadonlySet<SymbolAdapter>>();

function decoratorCall(node: MethodDeclaration | ClassLikeDeclaration, names: ReadonlySet<string>) {
  for (const modifier of node.modifiers ?? []) {
    if (!ts.isDecorator(modifier) || !ts.isCallExpression(modifier.expression)) continue;
    const { expression } = modifier.expression;
    if (ts.isIdentifier(expression) && names.has(expression.text)) return modifier.expression;
  }
}

function decoratorResult(call: CallExpression | undefined): Expression | undefined {
  const callback = call?.arguments[0];
  if (!callback || !ts.isArrowFunction(callback) || ts.isBlock(callback.body)) return;
  return unwrapExpression(callback.body);
}

function modelSymbol(expression: Expression | undefined, checker: CheckerAdapter): SymbolAdapter | undefined {
  if (!expression || !ts.isIdentifier(expression)) return;
  const symbol = checker.getSymbolAtLocation(expression);
  const resolved = symbol && (symbol.flags & ts.SymbolFlags.Alias) !== 0 ? checker.getAliasedSymbol(symbol) : symbol;
  return resolved?.declarations?.length ? resolved : undefined;
}

function declaredListModels(file: SourceFile, checker: CheckerAdapter): SymbolAdapter[] {
  if (file.isDeclarationFile || !file.text.includes('Resolver')) return [];
  const models: SymbolAdapter[] = [];
  for (const statement of file.statements) {
    if (!ts.isClassDeclaration(statement) || !decoratorCall(statement, resolverDecorators)) continue;
    for (const member of statement.members) {
      if (!ts.isMethodDeclaration(member)) continue;
      const result = decoratorResult(decoratorCall(member, listDecorators));
      if (!result || !ts.isArrayLiteralExpression(result) || result.elements.length !== 1) continue;
      const model = modelSymbol(unwrapExpression(result.elements[0]), checker);
      if (model) models.push(model);
    }
  }
  return models;
}

function listParent(resolver: Node, { program, checker }: PerformanceRuleContext): boolean {
  if (!ts.isMethodDeclaration(resolver) || !ts.isClassLike(resolver.parent)) return false;
  const model = modelSymbol(decoratorResult(decoratorCall(resolver.parent, resolverDecorators)), checker);
  if (!model) return false;
  const cached = listModelsByProgram.get(program);
  if (cached) return cached.has(model);
  const files = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.();
  if (!files) return declaredListModels(resolver.getSourceFile(), checker).includes(model);
  const listModels = new Set(files.flatMap((file) => declaredListModels(file, checker)));
  listModelsByProgram.set(program, listModels);
  return listModels.has(model);
}

function propertyText(node: Node): string | undefined {
  return ts.isIdentifier(node) || ts.isStringLiteralLike(node) || ts.isNumericLiteral(node) ? node.text : undefined;
}

// An element-access key is an expression: a bare identifier names a value, not a property.
function elementKeyText(key: Node, checker: CheckerAdapter): string | undefined {
  const expression = unwrapExpression(key);
  if (!ts.isIdentifier(expression)) return propertyText(expression);
  const source = constSource(expression, checker);
  return source && (ts.isStringLiteralLike(source) || ts.isNumericLiteral(source)) ? source.text : undefined;
}

function constBindingSource(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = valueSymbol(identifier, checker)?.declarations?.[0];
  const source = constSource(identifier, checker);
  if (!source || !declaration || !ts.isBindingElement(declaration) || !ts.isObjectLiteralExpression(source)) {
    return source;
  }
  const keyName = propertyText(declaration.propertyName ?? declaration.name);
  if (keyName === undefined) return;
  for (let index = source.properties.length - 1; index >= 0; index -= 1) {
    const property = source.properties[index];
    if (ts.isSpreadAssignment(property)) return;
    if (ts.isPropertyAssignment(property)) {
      if (ts.isComputedPropertyName(property.name)) return;
      if (propertyText(property.name) === keyName) return unwrapExpression(property.initializer);
      continue;
    }
    if (ts.isShorthandPropertyAssignment(property) && property.name.text === keyName) return property.name;
    if (
      (ts.isMethodDeclaration(property) ||
        ts.isGetAccessorDeclaration(property) ||
        ts.isSetAccessorDeclaration(property)) &&
      propertyText(property.name) === keyName
    ) {
      return;
    }
  }
  return declaration.initializer ? unwrapExpression(declaration.initializer) : undefined;
}

// A member write can replace the value the initializer supplied.
function hasMemberWrite(identifier: Identifier, checker: CheckerAdapter): boolean {
  const symbol = valueSymbol(identifier, checker);
  const scope = ts.findAncestor(identifier, ts.isFunctionLike) ?? identifier.getSourceFile();
  return symbol !== undefined && isReassigned(scope, symbol, checker, true);
}

// Provenance is tracked per value, so a container's members cannot be told apart.
function isContainerArgument(argument: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(argument);
  if (ts.isObjectLiteralExpression(value) || ts.isArrayLiteralExpression(value)) return true;
  if (!ts.isIdentifier(value)) return false;
  const source = constBindingSource(value, checker);
  return source !== undefined && (ts.isObjectLiteralExpression(source) || ts.isArrayLiteralExpression(source));
}

// The expression a literal supplies for one key, or undefined when the key cannot be settled.
function literalMemberSource(literal: ObjectLiteralExpression, keyName: string): Expression | undefined {
  for (let index = literal.properties.length - 1; index >= 0; index -= 1) {
    const property = literal.properties[index];
    if (ts.isSpreadAssignment(property)) return;
    if (ts.isShorthandPropertyAssignment(property)) {
      if (property.name.text === keyName) return property.name;
      continue;
    }
    if (ts.isComputedPropertyName(property.name)) return;
    if (propertyText(property.name) !== keyName) continue;
    return ts.isPropertyAssignment(property) ? unwrapExpression(property.initializer) : undefined;
  }
}

// Reading one member of a constant object depends only on that member's initializer.
function memberReadDependsOnSymbols(
  access: PropertyAccessExpression | ElementAccessExpression,
  symbols: ReadonlySet<SymbolAdapter>,
  checker: CheckerAdapter,
  depth: number,
): boolean | undefined {
  const base = unwrapExpression(access.expression);
  if (!ts.isIdentifier(base)) return;
  const symbol = valueSymbol(base, checker);
  if (!symbol || symbols.has(symbol)) return;
  const source = depth < MAX_SOURCE_DEPTH ? constBindingSource(base, checker) : undefined;
  if (source === undefined || !ts.isObjectLiteralExpression(source)) return;
  if (hasMemberWrite(base, checker)) return false;
  const key = ts.isPropertyAccessExpression(access) ? access.name : access.argumentExpression;
  const keyName = ts.isPropertyAccessExpression(access) ? propertyText(key) : elementKeyText(key, checker);
  // An unresolved element key may select any member, so only the key itself can carry the parent.
  if (keyName === undefined && ts.isElementAccessExpression(access)) {
    return dependsOnSymbols(key, symbols, checker, depth + 1);
  }
  const member = keyName === undefined ? undefined : literalMemberSource(source, keyName);
  return member !== undefined && dependsOnSymbols(member, symbols, checker, depth + 1);
}

// A project function's result carries the key only when a return expression reads a parameter fed by it.
function callResultDependsOnSymbols(
  call: CallExpression,
  symbols: ReadonlySet<SymbolAdapter>,
  checker: CheckerAdapter,
  depth: number,
): boolean | undefined {
  const declaration = signatureDeclaration(call, checker);
  if (!isProjectFunction(declaration) || depth >= MAX_SOURCE_DEPTH) return;
  if (call.arguments.some(ts.isSpreadElement)) return;
  const fed = new Set<SymbolAdapter>();
  for (const [index, parameter] of declaration.parameters.entries()) {
    const argument = call.arguments[index];
    if (!argument || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) continue;
    const symbol = valueSymbol(parameter.name, checker);
    if (symbol && dependsOnSymbols(argument, symbols, checker, depth + 1)) fed.add(symbol);
  }
  if (!fed.size) return false;
  const { body } = declaration;
  if (!ts.isBlock(body)) return dependsOnSymbols(body, fed, checker, depth + 1);
  return containsMatchingNode(
    body,
    (node) =>
      ts.isReturnStatement(node) &&
      node.expression !== undefined &&
      dependsOnSymbols(node.expression, fed, checker, depth + 1),
  );
}

function dependsOnSymbols(
  root: Node,
  symbols: ReadonlySet<SymbolAdapter>,
  checker: CheckerAdapter,
  depth = 0,
): boolean {
  if (ts.isFunctionLike(root) || ts.isTypeNode(root)) return false;
  if (ts.isIdentifier(root)) {
    const symbol = valueSymbol(root, checker);
    if (symbol && symbols.has(symbol)) return true;
    const source = depth < MAX_SOURCE_DEPTH ? constBindingSource(root, checker) : undefined;
    if (source !== undefined && ts.isObjectLiteralExpression(source) && hasMemberWrite(root, checker)) return false;
    return source !== undefined && dependsOnSymbols(source, symbols, checker, depth + 1);
  }
  if (ts.isPropertyAccessExpression(root) || ts.isElementAccessExpression(root)) {
    const member = memberReadDependsOnSymbols(root, symbols, checker, depth);
    if (member !== undefined) return member;
  }
  if (ts.isCallExpression(root)) {
    const result = callResultDependsOnSymbols(root, symbols, checker, depth);
    if (result !== undefined) return result;
  }
  return ts.forEachChild(root, (child) => dependsOnSymbols(child, symbols, checker, depth) || undefined) === true;
}

function isClientQuery(call: CallExpression, declaration: Node | undefined, context: PerformanceRuleContext): boolean {
  const callee = unwrapExpression(call.expression);
  if (isUnshadowedGlobal(callee, 'fetch', context.checker)) return true;
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const { name, expression: receiver } = callee;
  const family = declaration && operationFamily(name.text, declaration);
  if (family === 'prisma' || prismaModelName(name, context.checker)) return consumesPrismaQuery(call, context.checker);
  if (family && family !== 'queue') return true;
  return httpMethods.has(name.text) && context.isPackageType(receiver, httpClients);
}

interface ServiceTraversal {
  context: PerformanceRuleContext;
  usesDataLoader(node: Node): boolean;
}

function forwardsKeyToQuery(
  call: CallExpression,
  symbols: ReadonlySet<SymbolAdapter>,
  traversal: ServiceTraversal,
  remaining = maxServiceHops,
): boolean {
  const { context, usesDataLoader } = traversal;
  const { checker } = context;
  if (call.arguments.some(ts.isSpreadElement)) return false;
  const positions = call.arguments.map((argument) => dependsOnSymbols(argument, symbols, checker));
  if (!positions.some(Boolean)) return false;
  const declaration = signatureDeclaration(call, checker);
  if (!isProjectFunction(declaration)) return isClientQuery(call, declaration, context);
  if (!remaining || usesDataLoader(declaration.body)) return false;
  const forwarded = new Set<SymbolAdapter>();
  for (const [index, parameter] of declaration.parameters.entries()) {
    if (!positions[index] || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) continue;
    if (isContainerArgument(call.arguments[index], checker)) continue;
    const symbol = valueSymbol(parameter.name, checker);
    if (symbol && !isReassigned(declaration.body, symbol, checker)) forwarded.add(symbol);
  }
  return (
    forwarded.size > 0 &&
    containsMatchingNode(
      declaration.body,
      (node) => ts.isCallExpression(node) && forwardsKeyToQuery(node, forwarded, traversal, remaining - 1),
    )
  );
}

export { dependsOnSymbols, forwardsKeyToQuery, listParent };
