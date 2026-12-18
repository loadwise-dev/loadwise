import { identifiersByName } from '../shared/analysis/ast-semantics.js';
import { ts } from '../shared/analysis/compiler.js';
import type { Node } from 'typescript';

const ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'all', 'use', 'head', 'options']);
// A whole word of the name, so `userValidator` and `validate_body` count but `invalidateCache` does not.
const VALIDATOR_WORD = /^validat(?:e|ed|es|ing|ion|ions|or|ors)$/;
// express-validator and celebrate builders: `body('email').isEmail()`.
const VALIDATOR_BUILDERS = new Set(['body', 'param', 'query', 'check', 'checkSchema', 'celebrate']);

export const ROUTE_VALIDATOR_REASON =
  'A middleware registered before this handler is named as a validator, so the request may already be checked; confirm it covers the fields read here.';

function nameWords(name: string): string[] {
  return name
    .replaceAll(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replaceAll(/([A-Z]+)([A-Z][a-z])/g, '$1 $2')
    .split(/[^A-Za-z0-9]+/)
    .map((word) => word.toLowerCase());
}

function isValidatorName(name: string): boolean {
  return nameWords(name).some((word) => VALIDATOR_WORD.test(word));
}

function isExportOnly(entry: Node): boolean {
  return ts.isExportSpecifier(entry.parent) || ts.isExportAssignment(entry.parent);
}

function namesValidator(node: Node): boolean {
  const value = ts.isExpression(node) ? ts.skipOuterExpressions(node) : node;
  if (ts.isIdentifier(value)) return isValidatorName(value.text);
  if (ts.isPropertyAccessExpression(value)) return isValidatorName(value.name.text) || namesValidator(value.expression);
  if (ts.isArrayLiteralExpression(value)) return value.elements.some(namesValidator);
  if (ts.isCallExpression(value)) {
    // A builder counts only when called: `cache(query)` passes the name as a value.
    const callee = ts.skipOuterExpressions(value.expression);
    if (ts.isIdentifier(callee) && VALIDATOR_BUILDERS.has(callee.text)) return true;
    return namesValidator(value.expression) || value.arguments.some(namesValidator);
  }
  return false;
}

function functionName(fn: Node): string | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name?.text;
  const declaration = fn.parent;
  return ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
}

// The block, module or function whose names include the handler's own name.
function declaringScope(fn: Node): Node | undefined {
  const holder = ts.isFunctionDeclaration(fn) ? fn : fn.parent.parent?.parent;
  return holder?.parent;
}

function declaresName(scope: Node, name: string): boolean {
  if (ts.isFunctionLike(scope))
    return scope.parameters.some((parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === name);
  if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) return false;
  return scope.statements.some(
    (statement) =>
      (ts.isFunctionDeclaration(statement) && statement.name?.text === name) ||
      (ts.isVariableStatement(statement) &&
        statement.declarationList.declarations.some(
          (declaration) => ts.isIdentifier(declaration.name) && declaration.name.text === name,
        )),
  );
}

// The reference reaches the handler's declaration without a nearer declaration of the same name in between.
function refersTo(reference: Node, name: string, scope: Node): boolean {
  const parent = reference.parent;
  if ((ts.isPropertyAccessExpression(parent) || ts.isPropertyAssignment(parent)) && parent.name === reference)
    return false;
  for (let current = parent; current; current = current.parent) {
    if (current === scope) return true;
    if (declaresName(current, name)) return false;
  }
  return false;
}

// The handler as it appears in a route registration: itself, or `wrapper(handler)` such as `asyncMiddleware(handler)`.
function registrationEntries(fn: Node): Node[] {
  const name = functionName(fn);
  const scope = declaringScope(fn);
  if (!name || !scope) return [fn];
  const references = (identifiersByName(fn.getSourceFile()).get(name) ?? []).filter(
    (reference) =>
      reference.parent !== fn &&
      reference.parent.kind !== ts.SyntaxKind.VariableDeclaration &&
      refersTo(reference, name, scope),
  );
  return [fn, ...references];
}

function unwrapped(entry: Node): Node {
  const call = entry.parent;
  const isWrapper =
    call !== undefined &&
    ts.isCallExpression(call) &&
    ts.isIdentifier(call.expression) &&
    call.arguments.length === 1 &&
    call.arguments[0] === entry &&
    (ts.isCallExpression(call.parent) || ts.isArrayLiteralExpression(call.parent));
  return isWrapper ? call : entry;
}

// The middleware registered before the handler, or undefined when this entry is not a route registration.
function middlewareBefore(entry: Node): readonly Node[] | undefined {
  const handler = unwrapped(entry);
  const container = handler.parent;
  if (!container) return undefined;
  if (ts.isArrayLiteralExpression(container))
    return container.elements.slice(
      0,
      container.elements.findIndex((element) => element === handler),
    );
  if (!ts.isCallExpression(container) || !ts.isPropertyAccessExpression(container.expression)) return undefined;
  if (!ROUTE_METHODS.has(container.expression.name.text)) return undefined;
  return container.arguments.slice(
    0,
    container.arguments.findIndex((argument) => argument === handler),
  );
}

// Whether the code runs in a handler registered after a middleware whose name says it validates the request, as in
// `router.post('/', userValidator, handler)` or `[body('id').isInt(), handler]`. The name is evidence, not proof.
// A handler shared by several routes counts only when every registration has such a middleware.
export function isBehindValidatorMiddleware(node: Node): boolean {
  for (let current: Node | undefined = node.parent; current; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    // Any other use of the handler, such as a direct call, reaches it with no middleware in front;
    // exporting it does not call it.
    const registrations = registrationEntries(current)
      .map((entry) => middlewareBefore(entry) ?? (entry === current || isExportOnly(entry) ? undefined : []))
      .filter((middleware) => middleware !== undefined);
    if (registrations.length && registrations.every((middleware) => middleware.some(namesValidator))) return true;
  }
  return false;
}
