import { ts } from '../../shared/analysis/compiler.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { constInitializer, effectiveProperty, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { uncappedCallSites } from '../taint/index.js';
import { isGuardedByCondition, isReassigned } from '../taint/guards.js';
import { returnedExpressions } from '../taint/summaries.js';
import { pathCall, sameValue, strip } from './shared.js';
import type { CallExpression, Expression, Identifier, MethodDeclaration } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, Trace } from '../../shared/types.js';

function memberCall(expression: Expression | undefined, method?: string) {
  const call = strip(expression);
  if (
    !call ||
    !ts.isCallExpression(call) ||
    !ts.isPropertyAccessExpression(call.expression) ||
    ts.isOptionalChain(call)
  )
    return;
  if (method && call.expression.name.text !== method) return;
  return { call, receiver: call.expression.expression };
}

function directoryMethod(expression: Expression | undefined, checker: CheckerAdapter) {
  const access = memberCall(expression);
  if (!access || access.receiver.kind !== ts.SyntaxKind.ThisKeyword || access.call.arguments.length) return;
  const method = checker.getResolvedSignature(access.call)?.declaration;
  if (method && ts.isMethodDeclaration(method) && method.body) return method;
}

// The projected field must still be the original directory entry on every return.
function projectsEntry(callback: Expression, key: string, checker: CheckerAdapter) {
  if (
    !ts.isArrowFunction(callback) ||
    callback.modifiers ||
    callback.parameters.length !== 1 ||
    callback.parameters[0].dotDotDotToken ||
    callback.parameters[0].initializer
  )
    return false;
  const entry = callback.parameters[0].name;
  if (!ts.isIdentifier(entry)) return false;
  const symbol = checker.getSymbolAtLocation(entry);
  const values = returnedExpressions(callback);
  if (!symbol || isReassigned(callback.body, symbol, checker) || !values?.length) return false;
  let projected = false;
  for (const value of values) {
    const row = strip(value);
    if (row.kind === ts.SyntaxKind.NullKeyword) continue;
    if (!ts.isObjectLiteralExpression(row)) return false;
    const field = effectiveProperty(row, key);
    if (!field || field === 'unknown') return false;
    if (ts.isShorthandPropertyAssignment(field)) {
      if (checker.getShorthandAssignmentValueSymbol(field) !== symbol) return false;
    } else if (!ts.isPropertyAssignment(field) || !sameValue(field.initializer, entry, checker)) return false;
    projected = true;
  }
  return projected;
}

function listsDirectory(
  method: MethodDeclaration,
  directory: MethodDeclaration,
  key: string,
  context: SecurityRuleContext,
) {
  if (method.parent !== directory.parent || method.body?.statements.length !== 1) return false;
  const [result] = method.body.statements;
  if (!ts.isReturnStatement(result)) return false;
  const filter = memberCall(result.expression, 'filter');
  if (filter) {
    const [predicate] = filter.call.arguments;
    if (
      filter.call.arguments.length !== 1 ||
      !ts.isArrowFunction(predicate) ||
      predicate.parameters.length !== 1 ||
      !ts.isIdentifier(predicate.parameters[0].name) ||
      !ts.isIdentifier(predicate.body) ||
      !sameValue(predicate.body, predicate.parameters[0].name, context.checker)
    )
      return false;
  }
  const mapping = memberCall(filter ? filter.receiver : result.expression, 'map');
  if (
    !mapping ||
    mapping.call.arguments.length !== 1 ||
    !projectsEntry(mapping.call.arguments[0], key, context.checker)
  )
    return false;
  const listing = memberCall(mapping.receiver, 'readdirSync');
  if (!listing || listing.call.arguments.length !== 1) return false;
  const library = context.libraryCall(listing.call);
  return (
    (library?.module === 'fs' || library?.module === 'fs-extra') &&
    directoryMethod(listing.call.arguments[0], context.checker) === directory
  );
}

function listedNames(
  names: Identifier,
  service: Identifier,
  directory: MethodDeclaration,
  context: SecurityRuleContext,
) {
  const { checker } = context;
  const mapping = memberCall(constInitializer(names, checker), 'map');
  if (!mapping || mapping.call.arguments.length !== 1) return false;
  const [projection] = mapping.call.arguments;
  if (
    !ts.isArrowFunction(projection) ||
    projection.modifiers ||
    projection.parameters.length !== 1 ||
    projection.parameters[0].initializer ||
    projection.parameters[0].dotDotDotToken ||
    !ts.isPropertyAccessExpression(projection.body)
  )
    return false;
  const row = projection.parameters[0].name;
  if (!ts.isIdentifier(row) || !sameValue(projection.body.expression, row, checker)) return false;
  const listing = memberCall(mapping.receiver);
  if (!listing || listing.call.arguments.length || !sameValue(listing.receiver, service, checker)) return false;
  const declaration = checker.getSymbolAtLocation(service)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    referencesOf(declaration.name, service.getSourceFile(), checker).some(
      (reference) => reference !== service && reference !== listing.receiver,
    )
  )
    return false;
  const method = checker.getResolvedSignature(listing.call)?.declaration;
  return (
    !!method && ts.isMethodDeclaration(method) && listsDirectory(method, directory, projection.body.name.text, context)
  );
}

function guardedByListing(
  call: CallExpression,
  directory: MethodDeclaration,
  trace: Trace,
  context: SecurityRuleContext,
) {
  const { checker } = context;
  const service = memberCall(call)?.receiver;
  const [value] = call.arguments;
  if (!service || !ts.isIdentifier(service) || !constInitializer(service, checker) || !ts.isIdentifier(value))
    return false;
  const binding = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || binding.initializer || binding.dotDotDotToken) return false;
  const declaration = binding.parent.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== trace.sourceNode ||
    !isConstDeclaration(declaration)
  )
    return false;
  return isGuardedByCondition(call, (condition, truth) => {
    const check = memberCall(condition, 'includes');
    if (!truth || !check || check.call.arguments.length !== 1 || !sameValue(check.call.arguments[0], value, checker))
      return false;
    const names = check.receiver;
    if (!ts.isIdentifier(names) || !listedNames(names, service, directory, context)) return false;
    const list = checker.getSymbolAtLocation(names)?.valueDeclaration;
    if (!list || !ts.isVariableDeclaration(list) || !ts.isIdentifier(list.name)) return false;
    const references = referencesOf(list.name, names.getSourceFile(), checker);
    return references.length === 1 && references[0] === names;
  });
}

// A resolved service may still be replaced at runtime, so retain the review warning.
export function directoryListingReason(
  sink: CallExpression,
  argument: Expression,
  trace: Trace,
  context: SecurityRuleContext,
) {
  if (trace.hops !== 1 || !ts.isIdentifier(argument)) return;
  const { checker } = context;
  const join = constInitializer(argument, checker);
  if (!pathCall(join, 'join', context) || join.arguments.length < 2) return;
  const [root, segment, ...suffix] = join.arguments;
  if (
    !ts.isIdentifier(segment) ||
    !suffix.every((part) => ts.isStringLiteralLike(part) && /^[\w.-]+$/.test(part.text) && part.text !== '..')
  )
    return;
  const directory = directoryMethod(root, checker);
  if (!directory || context.taint.trace(root, 'path')) return;
  const method = ts.findAncestor(sink, ts.isFunctionLike);
  if (!method || !ts.isMethodDeclaration(method) || !method.body || method.parent !== directory.parent) return;
  const [parameter] = method.parameters;
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken || parameter.initializer) return;
  const symbol = checker.getSymbolAtLocation(parameter.name);
  if (!symbol || isReassigned(method.body, symbol, checker)) return;
  if (!sameValue(segment, parameter.name, checker)) {
    const fallback = constInitializer(segment, checker);
    if (
      !fallback ||
      !ts.isBinaryExpression(fallback) ||
      fallback.operatorToken.kind !== ts.SyntaxKind.QuestionQuestionToken ||
      !sameValue(fallback.left, parameter.name, checker) ||
      context.taint.trace(fallback.right, 'path')
    )
      return;
  }
  const calls = uncappedCallSites(context.program, method);
  const dynamic = calls?.filter((call) => call.arguments.length && !ts.isStringLiteralLike(call.arguments[0]));
  if (dynamic?.length === 1 && guardedByListing(dynamic[0], directory, trace, context))
    return 'The caller checks this value against directory names listed by the same service. Verify that the service binding and storage root remain stable.';
}
