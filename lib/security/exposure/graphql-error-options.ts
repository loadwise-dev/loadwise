// GraphQL server options that send error stacks or unmasked error messages to clients: Apollo
// `includeStacktraceInErrorResponses: true`, stack reads in `formatError`/`errorFormatter`, and Yoga
// `maskedErrors: false`.
import { ts } from '../../performance/engine/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { isServerOptions } from './graphql.js';
import { projectUsesDatabase } from './error-responses.js';
import { unwrap, isTrue, isFalse, methodName, underNonProductionGuard } from './literals.js';
import type {
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SignatureDeclaration,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const stackRuleId = 'error-stack-in-response';
const stackMessage =
  'This GraphQL server sends error stacks to clients, which reveal file paths, dependencies and code structure. Keep stacks in server logs.';
const databaseRuleId = 'database-error-in-response';
const databaseMessage =
  'This GraphQL server sends raw resolver error messages to clients, so driver errors reveal table, column and constraint names. Keep error masking on.';
const unmaskedReason = 'Yoga stops masking unexpected errors; confirm no resolver can throw a database driver error.';
const stacktraceOption = 'includeStacktraceInErrorResponses';
const maskingOption = 'maskedErrors';
// Apollo and Nest `formatError`, Mercurius `errorFormatter`, express-graphql `customFormatErrorFn`.
const formatterOptions = new Set(['formatError', 'errorFormatter', 'customFormatErrorFn']);
// Callbacks of these calls build the formatted result; other calls (loggers) only receive the stack.
const resultBuilders = new Set(['map', 'flatMap']);

// `delete error.stack` and `error.stack = undefined` remove the stack instead of sending it.
function isRemoval(read: PropertyAccessExpression) {
  const parent = read.parent;
  if (ts.isDeleteExpression(parent)) return true;
  return (
    ts.isBinaryExpression(parent) && parent.left === read && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  );
}

// A later readable property replaces `property`; an unreadable spread or computed key cannot be proven
// to replace it, so the visible definition stays effective.
function isEffective(object: ObjectLiteralExpression, name: string, property: Node, checker: CheckerAdapter): boolean {
  const effective = effectiveProperty(object, name, { checker });
  return effective === property || effective === 'unknown';
}

// `child` is an argument of a call other than a result builder such as `map`.
function isLoggedArgument(parent: Node, child: Node) {
  if (!ts.isCallExpression(parent) || !parent.arguments.some((argument) => argument === child)) return false;
  return !resultBuilders.has(methodName(parent) ?? '');
}

// `child` is tested by an `if` or a `?:` rather than placed in the result.
function isCondition(parent: Node, child: Node) {
  if (ts.isIfStatement(parent)) return parent.expression === child;
  return ts.isConditionalExpression(parent) && parent.condition === child;
}

// The stack read reaches the formatter's result rather than a condition, an argument of some other
// call (a logger) or a local variable whose later use is not followed.
function reachesResult(read: PropertyAccessExpression, formatter: SignatureDeclaration) {
  if (isRemoval(read)) return false;
  let child: Node = read;
  for (let parent = read.parent; parent && parent !== formatter; child = parent, parent = parent.parent) {
    if (isCondition(parent, child) || isLoggedArgument(parent, child)) return false;
    if (ts.isVariableDeclaration(parent)) return false;
  }
  return true;
}

// `error.stack`, `error.originalError.stack` or `e.stack` in `errors.map((e) => ...)`: the chain
// starts at a parameter of the formatter or of a callback inside it, which holds the GraphQL error.
function readsErrorParameter(
  read: PropertyAccessExpression,
  formatter: SignatureDeclaration,
  context: SecurityRuleContext,
) {
  let receiver = unwrap(read.expression);
  while (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver))
    receiver = unwrap(receiver.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = context.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  return Boolean(
    declaration && ts.isParameter(declaration) && ts.findAncestor(declaration, (node) => node === formatter),
  );
}

function stackReads(node: Node, found: PropertyAccessExpression[] = []) {
  if (ts.isPropertyAccessExpression(node) && node.name.text === 'stack') found.push(node);
  ts.forEachChild(node, (child) => {
    stackReads(child, found);
  });
  return found;
}

// A formatter passed by name (`formatError: format` or `{ formatError }`): a function declaration
// or a `const` function in this file.
function namedFormatter(reference: Node, context: SecurityRuleContext): Node | undefined {
  if (!ts.isIdentifier(reference)) return;
  const symbol = ts.isShorthandPropertyAssignment(reference.parent)
    ? context.checker.getShorthandAssignmentValueSymbol(reference.parent)
    : context.checker.getSymbolAtLocation(reference);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || declaration.getSourceFile() !== context.sourceFile) return;
  if (ts.isFunctionDeclaration(declaration)) return declaration;
  if (ts.isVariableDeclaration(declaration) && hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const))
    return unwrap(declaration.initializer);
}

function checkFormatter(value: Node, context: SecurityRuleContext) {
  const formatter = namedFormatter(value, context) ?? value;
  if (
    !ts.isArrowFunction(formatter) &&
    !ts.isFunctionExpression(formatter) &&
    !ts.isFunctionDeclaration(formatter) &&
    !ts.isMethodDeclaration(formatter)
  )
    return;
  if (!formatter.body) return;
  for (const read of stackReads(formatter.body))
    if (
      readsErrorParameter(read, formatter, context) &&
      reachesResult(read, formatter) &&
      !underNonProductionGuard(read)
    )
      context.report(read, stackRuleId, stackMessage);
}

// `formatError(formatted, error) { ... }` written as a method of the server options.
function checkMethod(method: MethodDeclaration, context: SecurityRuleContext) {
  if (!ts.isIdentifier(method.name) || !formatterOptions.has(method.name.text)) return;
  if (!ts.isObjectLiteralExpression(method.parent) || !isServerOptions(method.parent, context)) return;
  if (!isEffective(method.parent, method.name.text, method, context.checker)) return;
  if (!underNonProductionGuard(method)) checkFormatter(method, context);
}

function checkShorthand(property: ShorthandPropertyAssignment, context: SecurityRuleContext) {
  if (!formatterOptions.has(property.name.text) || !ts.isObjectLiteralExpression(property.parent)) return;
  if (!isEffective(property.parent, property.name.text, property, context.checker)) return;
  if (isServerOptions(property.parent, context) && !underNonProductionGuard(property))
    checkFormatter(property.name, context);
}

function checkProperty(property: PropertyAssignment, context: SecurityRuleContext) {
  if (!ts.isIdentifier(property.name) || !ts.isObjectLiteralExpression(property.parent)) return;
  const name = property.name.text;
  const value = unwrap(property.initializer);
  const isStackOption = name === stacktraceOption && isTrue(value);
  const isMaskingOff = name === maskingOption && isFalse(value);
  if (!isStackOption && !isMaskingOff && !formatterOptions.has(name)) return;
  if (!isEffective(property.parent, name, property, context.checker)) return;
  if (!isServerOptions(property.parent, context) || underNonProductionGuard(property)) return;
  if (isStackOption) context.report(property, stackRuleId, stackMessage);
  else if (isMaskingOff) {
    if (projectUsesDatabase(context)) context.report(property, databaseRuleId, databaseMessage, unmaskedReason);
  } else checkFormatter(value, context);
}

export { checkMethod, checkProperty, checkShorthand };
