import type {
  ArrowFunction,
  Expression,
  FunctionDeclaration,
  Identifier,
  Node,
  ObjectLiteralExpression,
  ReturnStatement,
  Statement,
} from 'typescript';
import { ts } from '../performance/engine/compiler.js';
import { importedFrom } from '../security/bindings.js';
import type { CheckerAdapter } from '../shared/types.js';
import { walkNodes } from '../reliability/walk.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';

const iframePresentationProps = new Set([
  'title',
  'aria-label',
  'aria-labelledby',
  'aria-hidden',
  'hidden',
  'style',
  'inert',
  'popover',
  'dangerouslysetinnerhtml',
]);

function propertyName(node: Node | undefined): string | undefined {
  return node && (ts.isIdentifier(node) || ts.isStringLiteral(node)) ? node.text : undefined;
}

function closedFields(object: ObjectLiteralExpression): ReadonlyMap<string, Expression> | undefined {
  const fields = new Map<string, Expression>();
  for (const member of object.properties) {
    if (!ts.isPropertyAssignment(member) && !ts.isShorthandPropertyAssignment(member)) return;
    const key = propertyName(member.name);
    if (key === undefined || key === '__proto__' || fields.has(key)) return;
    fields.set(key, ts.isPropertyAssignment(member) ? member.initializer : member.name);
  }
  return fields;
}

function standardZodImport(receiver: Expression, checker: CheckerAdapter): boolean {
  const imported = importedFrom(receiver, checker);
  if (imported?.module !== 'zod' || imported.exported !== 'z') return false;
  const symbol = checker.getSymbolAtLocation(receiver);
  const resolved = symbol && checker.getAliasedSymbol(symbol).valueDeclaration;
  return !resolved || /[/\\]node_modules[/\\]zod[/\\]/.test(resolved.getSourceFile().fileName);
}

function schemaMethod(expression: Expression, name: string, checker: CheckerAdapter) {
  if (
    !ts.isCallExpression(expression) ||
    !ts.isPropertyAccessExpression(expression.expression) ||
    expression.expression.name.text !== name
  )
    return;
  if (!standardZodImport(expression.expression.expression, checker)) return;
  return expression.arguments.length === 1 ? expression.arguments[0] : undefined;
}

function withoutOptional(schema: Expression): Expression {
  return ts.isCallExpression(schema) &&
    !schema.arguments.length &&
    ts.isPropertyAccessExpression(schema.expression) &&
    schema.expression.name.text === 'optional'
    ? schema.expression.expression
    : schema;
}

function knownStringSchema(schema: Expression, checker: CheckerAdapter): boolean {
  const call = withoutOptional(schema);
  return (
    ts.isCallExpression(call) &&
    !call.arguments.length &&
    ts.isPropertyAccessExpression(call.expression) &&
    call.expression.name.text === 'string' &&
    standardZodImport(call.expression.expression, checker)
  );
}

function schemaField(schema: Expression, name: string, checker: CheckerAdapter): Expression | undefined {
  const object = schemaMethod(schema, 'object', checker);
  const fields = object && ts.isObjectLiteralExpression(object) ? closedFields(object) : undefined;
  if (fields && [...fields].every(([key, field]) => key === name || knownStringSchema(field, checker)))
    return fields.get(name);
}

function listElementSchema(schema: Expression, checker: CheckerAdapter) {
  const array = schemaMethod(withoutOptional(schema), 'array', checker);
  const alternatives = array && schemaMethod(array, 'union', checker);
  if (!alternatives || !ts.isArrayLiteralExpression(alternatives) || alternatives.elements.length !== 2) return;
  const [text, object] = alternatives.elements;
  return withoutOptional(text) === text && knownStringSchema(text, checker) ? object : undefined;
}

function declarationAt(node: Node, checker: CheckerAdapter): Node | undefined {
  const binding =
    ts.isIdentifier(node) && ts.isShorthandPropertyAssignment(node.parent)
      ? checker.getShorthandAssignmentValueSymbol(node.parent)
      : checker.getSymbolAtLocation(node);
  return binding?.valueDeclaration;
}

function invocationDeclaration(call: Expression, checker: CheckerAdapter): Node | undefined {
  let symbol = checker.getSymbolAtLocation(call);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  return symbol?.valueDeclaration;
}

function isIdentifierUse(value: Expression | undefined, declaration: Node, checker: CheckerAdapter): boolean {
  return !!value && ts.isIdentifier(value) && declarationAt(value, checker) === declaration;
}

function isStringBranchMap(callback: Expression, checker: CheckerAdapter): boolean {
  if (
    !ts.isArrowFunction(callback) ||
    !ts.isBlock(callback.body) ||
    callback.parameters.length !== 1 ||
    callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  )
    return false;
  const [item] = callback.parameters;
  const [guard, original] = callback.body.statements;
  if (
    callback.body.statements.length !== 2 ||
    !ts.isIfStatement(guard) ||
    guard.elseStatement ||
    !ts.isBlock(guard.thenStatement) ||
    guard.thenStatement.statements.length !== 1 ||
    !ts.isReturnStatement(original) ||
    !isIdentifierUse(original.expression, item, checker)
  )
    return false;
  const test = guard.expression;
  const [rewrite] = guard.thenStatement.statements;
  return (
    ts.isBinaryExpression(test) &&
    test.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    ts.isTypeOfExpression(test.left) &&
    isIdentifierUse(test.left.expression, item, checker) &&
    ts.isStringLiteral(test.right) &&
    test.right.text === 'string' &&
    // A successful array containing only projected objects never evaluates the string branch.
    ts.isReturnStatement(rewrite) &&
    rewrite.expression !== undefined
  );
}

function safeArrayUse(reference: Identifier, list: string, checker: CheckerAdapter): boolean {
  const access = reference.parent;
  if (
    !ts.isPropertyAccessExpression(access) ||
    access.expression !== reference ||
    access.name.text !== list ||
    access.questionDotToken
  )
    return false;
  const use = access.parent;
  if (ts.isIfStatement(use)) return use.expression === access;
  if (ts.isBinaryExpression(use) && use.left === access && use.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return mapPreservesObject(use.right, reference, list, checker);
  if (!ts.isPropertyAccessExpression(use) || use.expression !== access || use.name.text !== 'map') return false;
  const call = use.parent;
  const assignment = call.parent;
  return (
    ts.isCallExpression(call) &&
    call.expression === use &&
    ts.isBinaryExpression(assignment) &&
    assignment.right === call &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isPropertyAccessExpression(assignment.left) &&
    assignment.left.name.text === list &&
    declarationAt(assignment.left.expression, checker) === declarationAt(reference, checker) &&
    mapPreservesObject(call, reference, list, checker)
  );
}

function mapPreservesObject(
  expression: Expression,
  receiver: Identifier,
  list: string,
  checker: CheckerAdapter,
): boolean {
  if (
    !ts.isCallExpression(expression) ||
    !ts.isPropertyAccessExpression(expression.expression) ||
    expression.expression.name.text !== 'map' ||
    expression.arguments.length !== 1
  )
    return false;
  const array = expression.expression.expression;
  return (
    ts.isPropertyAccessExpression(array) &&
    array.name.text === list &&
    declarationAt(array.expression, checker) === declarationAt(receiver, checker) &&
    isStringBranchMap(expression.arguments[0], checker)
  );
}

function unusedOutsideProjection(
  producer: ArrowFunction | FunctionDeclaration,
  reference: Identifier,
  binding: Node,
  list: string,
  checker: CheckerAdapter,
): boolean {
  if (!producer.body) return false;
  let safe = true;
  let remaining = 5000;
  walkNodes(producer.body, (node) => {
    if (--remaining <= 0) safe = false;
    if (!safe) return true;
    if (
      ts.isIdentifier(node) &&
      node !== reference &&
      node.text === reference.text &&
      declarationAt(node, checker) === binding &&
      !(ts.isBindingElement(node.parent) && node.parent.name === node)
    )
      safe = safeArrayUse(node, list, checker);
  });
  return safe;
}

function parsedProjection(reference: Identifier, list: string, checker: CheckerAdapter) {
  const binding = declarationAt(reference, checker);
  if (
    !binding ||
    !ts.isBindingElement(binding) ||
    binding.initializer ||
    binding.dotDotDotToken ||
    !ts.isObjectBindingPattern(binding.parent) ||
    !ts.isVariableDeclaration(binding.parent.parent)
  )
    return;
  const declaration = binding.parent.parent;
  const parsed = declaration.initializer;
  if (
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
    !parsed ||
    !ts.isCallExpression(parsed) ||
    !ts.isPropertyAccessExpression(parsed.expression) ||
    parsed.expression.name.text !== 'parse' ||
    parsed.arguments.length !== 1
  )
    return;
  const schema = declarationAt(parsed.expression.expression, checker);
  const rootKey = propertyName(binding.propertyName ?? binding.name);
  if (
    !schema ||
    !ts.isVariableDeclaration(schema) ||
    !schema.initializer ||
    !rootKey ||
    !hasBitFlag(schema.parent.flags, ts.NodeFlags.Const) ||
    schema.getSourceFile() !== parsed.getSourceFile()
  )
    return;
  const dataSchema = schemaField(schema.initializer, rootKey, checker);
  const listSchema = dataSchema && schemaField(dataSchema, list, checker);
  const value = listSchema && listElementSchema(listSchema, checker);
  return value ? { value, binding } : undefined;
}

function alwaysExits(statement: Statement, depth = 0): boolean {
  if (depth > 12) return true;
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  if (ts.isBlock(statement)) return statement.statements.some((child) => alwaysExits(child, depth + 1));
  if (!ts.isIfStatement(statement)) return false;
  const condition = ts.skipOuterExpressions(statement.expression);
  const exitsThen = alwaysExits(statement.thenStatement, depth + 1);
  if (condition.kind === ts.SyntaxKind.TrueKeyword) return exitsThen;
  const exitsElse = !!statement.elseStatement && alwaysExits(statement.elseStatement, depth + 1);
  if (condition.kind === ts.SyntaxKind.FalseKeyword) return exitsElse;
  return exitsThen && exitsElse;
}

function reachableReturn(returned: ReturnStatement): boolean {
  return (
    ts.isBlock(returned.parent) &&
    ts.isFunctionLike(returned.parent.parent) &&
    'body' in returned.parent.parent &&
    returned.parent.parent.body === returned.parent &&
    returned.parent.statements.at(-1) === returned &&
    !returned.parent.statements.slice(0, -1).some((statement) => alwaysExits(statement))
  );
}

function returnedField(expression: Expression, path: readonly string[]): Expression | undefined {
  let current = ts.skipOuterExpressions(expression);
  for (const key of path) {
    const next = ts.isObjectLiteralExpression(current) ? closedFields(current)?.get(key) : undefined;
    if (!next) return;
    current = ts.skipOuterExpressions(next);
  }
  return current;
}

function proveUnnamedFrameSource(
  call: Expression,
  resultPath: readonly string[],
  frameProperty: string,
  checker: CheckerAdapter,
  falsyGuards: readonly (readonly string[])[],
) {
  if (!ts.isCallExpression(call) || resultPath.length < 2) return;
  const declaration = invocationDeclaration(call.expression, checker);
  if (!declaration) return;
  const producer = ts.isFunctionDeclaration(declaration)
    ? declaration
    : ts.isVariableDeclaration(declaration) && declaration.initializer && ts.isArrowFunction(declaration.initializer)
      ? declaration.initializer
      : undefined;
  if (
    !producer?.body ||
    !ts.isBlock(producer.body) ||
    !producer.modifiers?.some((mod) => mod.kind === ts.SyntaxKind.AsyncKeyword)
  )
    return;
  const list = resultPath.at(-1);
  const last = producer.body.statements.at(-1);
  if (!list || !last || !ts.isReturnStatement(last) || !reachableReturn(last) || !last.expression) return;
  for (const keys of falsyGuards) {
    const value = returnedField(last.expression, keys);
    if (value?.kind !== ts.SyntaxKind.FalseKeyword && value?.kind !== ts.SyntaxKind.NullKeyword) return;
  }
  const node = returnedField(last.expression, resultPath.slice(0, -1));
  if (!node || !ts.isIdentifier(node)) return;
  const projection = parsedProjection(node, list, checker);
  if (!projection || !unusedOutsideProjection(producer, node, projection.binding, list, checker)) return;
  const schema = schemaField(projection.value, frameProperty, checker);
  const wrapped = schema && schemaMethod(schema, 'object', checker);
  const fields = wrapped && ts.isObjectLiteralExpression(wrapped) ? closedFields(wrapped) : undefined;
  if (
    !fields ||
    [...fields].some(
      ([name, value]) => iframePresentationProps.has(name.toLowerCase()) || !knownStringSchema(value, checker),
    )
  )
    return;
  return schema;
}

export { alwaysExits, declarationAt, iframePresentationProps, proveUnnamedFrameSource, reachableReturn };
