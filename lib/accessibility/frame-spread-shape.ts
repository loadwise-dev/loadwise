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
import { ts } from '../shared/analysis/compiler.js';
import { importedFrom } from '../security/bindings.js';
import type { CheckerAdapter, ProgramAdapter } from '../shared/types.js';
import { walkNodes } from '../reliability/walk.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { staticFalsy, staticNullish, staticTruthy } from '../shared/analysis/ast-semantics.js';

interface FrameGuard {
  path: string[];
  truthy: boolean;
}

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
  if (!symbol || !hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) return false;
  const resolved = checker.getAliasedSymbol(symbol).valueDeclaration;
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

function isStringResult(expression: Expression | undefined, input: Node, checker: CheckerAdapter): boolean {
  if (!expression) return false;
  const result = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(result) || ts.isTemplateExpression(result) || isIdentifierUse(result, input, checker))
    return true;
  if (!ts.isCallExpression(result) || !isIdentifierUse(result.arguments[0], input, checker)) return false;
  const helper = invocationDeclaration(result.expression, checker);
  if (!helper || !ts.isFunctionDeclaration(helper) || !helper.body || helper.asteriskToken) return false;
  if (helper.modifiers?.some(({ kind }) => kind === ts.SyntaxKind.AsyncKeyword)) return false;
  const parameter = helper.parameters[0];
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.initializer || parameter.dotDotDotToken) return false;
  const statements = helper.body.statements;
  const returned = statements.at(-1);
  if (!returned || !ts.isReturnStatement(returned) || !returned.expression) return false;
  if (statements.length === 1)
    return (
      isIdentifierUse(returned.expression, parameter, checker) ||
      ts.isStringLiteralLike(returned.expression) ||
      ts.isTemplateExpression(returned.expression)
    );
  if (statements.length !== 4) return false;
  const [setup, initialize, guard] = statements;
  if (
    !ts.isVariableStatement(setup) ||
    !ts.isVariableStatement(initialize) ||
    initialize.declarationList.declarations.length !== 1 ||
    !ts.isIfStatement(guard) ||
    guard.elseStatement ||
    !ts.isBlock(guard.thenStatement) ||
    guard.thenStatement.statements.length !== 1
  )
    return false;
  const [alias] = initialize.declarationList.declarations;
  const [assign] = guard.thenStatement.statements;
  if (
    !isIdentifierUse(alias.initializer, parameter, checker) ||
    !isIdentifierUse(returned.expression, alias, checker) ||
    !ts.isExpressionStatement(assign) ||
    !ts.isBinaryExpression(assign.expression) ||
    assign.expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !isIdentifierUse(assign.expression.left, alias, checker) ||
    !ts.isTemplateExpression(assign.expression.right)
  )
    return false;
  const assignmentTarget = assign.expression.left;
  let safe = true;
  walkNodes(helper.body, (node) => {
    if (!ts.isIdentifier(node) || !ts.isAssignmentTarget(node) || node === assignmentTarget) return;
    const binding = declarationAt(node, checker);
    if (binding === parameter || binding === alias) {
      safe = false;
      return true;
    }
  });
  return safe;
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
    ts.isReturnStatement(rewrite) &&
    isStringResult(rewrite.expression, item, checker)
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

function onlySchemaParse(schema: Node, receiver: Identifier, program: ProgramAdapter): boolean {
  const checker = program.getTypeChecker();
  let remaining = 16000;
  for (const file of program.getSourceFiles?.() ?? [schema.getSourceFile()]) {
    if (file.isDeclarationFile || !file.text.includes(receiver.text)) continue;
    let escaped = false;
    walkNodes(file, (node) => {
      if (--remaining <= 0) return true;
      if (!ts.isIdentifier(node) || node.text !== receiver.text || node === receiver || node.parent === schema) return;
      if (invocationDeclaration(node, checker) === schema) {
        escaped = true;
        return true;
      }
    });
    if (escaped || remaining <= 0) return false;
  }
  return true;
}

function parsedProjection(reference: Identifier, list: string, program: ProgramAdapter) {
  const checker = program.getTypeChecker();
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
    parsed.questionDotToken ||
    parsed.expression.questionDotToken ||
    parsed.expression.name.text !== 'parse' ||
    parsed.arguments.length !== 1
  )
    return;
  const receiver = parsed.expression.expression;
  const schema = declarationAt(receiver, checker);
  const rootKey = propertyName(binding.propertyName ?? binding.name);
  if (
    !schema ||
    !ts.isVariableDeclaration(schema) ||
    !ts.isIdentifier(receiver) ||
    !schema.initializer ||
    !rootKey ||
    !hasBitFlag(schema.parent.flags, ts.NodeFlags.Const) ||
    schema.getSourceFile() !== parsed.getSourceFile() ||
    !onlySchemaParse(schema, receiver, program)
  )
    return;
  const dataSchema = schemaField(schema.initializer, rootKey, checker);
  const listSchema = dataSchema && schemaField(dataSchema, list, checker);
  const value = listSchema && listElementSchema(listSchema, checker);
  return value ? { value, binding, rootKey, input: parsed.arguments[0] } : undefined;
}

function hasEarlyExit(statement: Statement): boolean {
  let remaining = 5000;
  let exits = false;
  function visit(node: Node): boolean | undefined {
    if (--remaining <= 0 || ts.isReturnStatement(node) || ts.isThrowStatement(node)) return (exits = true);
    if (!ts.isFunctionLike(node)) return ts.forEachChild(node, visit);
  }
  visit(statement);
  return exits;
}

function alwaysExits(statement: Statement, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > 12) return true;
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  if (ts.isBlock(statement)) return statement.statements.some((child) => alwaysExits(child, checker, depth + 1));
  if (!ts.isIfStatement(statement)) return false;
  const condition = ts.skipOuterExpressions(statement.expression);
  const exitsThen = alwaysExits(statement.thenStatement, checker, depth + 1);
  if (staticTruthy(condition, checker)) return exitsThen;
  const exitsElse = !!statement.elseStatement && alwaysExits(statement.elseStatement, checker, depth + 1);
  if (staticFalsy(condition, checker)) return exitsElse;
  return exitsThen && exitsElse;
}

function reachableReturn(returned: ReturnStatement, checker: CheckerAdapter): boolean {
  return (
    ts.isBlock(returned.parent) &&
    ts.isFunctionLike(returned.parent.parent) &&
    'body' in returned.parent.parent &&
    returned.parent.parent.body === returned.parent &&
    returned.parent.statements.at(-1) === returned &&
    !returned.parent.statements.slice(0, -1).some((statement) => alwaysExits(statement, checker))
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

function satisfiesGuards(expression: Expression, guards: readonly FrameGuard[], checker: CheckerAdapter): boolean {
  return guards.every(({ path, truthy }) => {
    const value = returnedField(expression, path);
    return !!value && (truthy ? staticTruthy(value, checker) : staticFalsy(value, checker));
  });
}

function guardsBlockRender(expression: Expression, guards: readonly FrameGuard[], checker: CheckerAdapter): boolean {
  return guards.some(({ path, truthy }) => {
    const value = returnedField(expression, path);
    return !!value && (truthy ? staticFalsy(value, checker) : staticTruthy(value, checker));
  });
}

function earlierReturnsCannotRender(
  statements: readonly Statement[],
  guards: readonly FrameGuard[],
  checker: CheckerAdapter,
  allowNonRenderingAlternates: boolean,
): boolean {
  let remaining = 5000;
  function visit(node: Node): true | undefined {
    if (--remaining <= 0) return true;
    if (ts.isFunctionLike(node)) return;
    if (ts.isThrowStatement(node)) return true;
    if (ts.isReturnStatement(node)) {
      // A fixed call may always take this return, even when it returns no rendered props.
      if (!allowNonRenderingAlternates) return true;
      if (
        node.expression &&
        !staticNullish(node.expression, checker) &&
        !guardsBlockRender(node.expression, guards, checker)
      )
        return true;
      return;
    }
    if (ts.isIfStatement(node)) {
      if (!staticFalsy(node.expression, checker) && visit(node.thenStatement)) return true;
      return node.elseStatement && !staticTruthy(node.expression, checker) ? visit(node.elseStatement) : undefined;
    }
    return ts.forEachChild(node, visit);
  }
  return !statements.some(visit);
}

function inputCannotYieldObject(expression: Expression, keys: readonly string[]): boolean {
  let current = ts.skipOuterExpressions(expression);
  for (const key of keys) {
    if (!ts.isObjectLiteralExpression(current)) return false;
    const fields = closedFields(current);
    if (!fields) return false;
    const next = fields.get(key);
    if (!next) return true;
    current = ts.skipOuterExpressions(next);
  }
  return ts.isArrayLiteralExpression(current) && current.elements.every((item) => ts.isStringLiteralLike(item));
}

function proveUnnamedFrameSource(
  call: Expression,
  resultPath: readonly string[],
  frameProperty: string,
  program: ProgramAdapter,
  guards: readonly FrameGuard[],
) {
  if (!ts.isCallExpression(call) || resultPath.length < 2) return;
  const checker = program.getTypeChecker();
  const declaration = invocationDeclaration(call.expression, checker);
  if (!declaration) return;
  const producer = ts.isFunctionDeclaration(declaration)
    ? declaration
    : ts.isVariableDeclaration(declaration) &&
        hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) &&
        declaration.initializer &&
        ts.isArrowFunction(declaration.initializer)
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
  if (
    !list ||
    !last ||
    !ts.isReturnStatement(last) ||
    !last.expression ||
    !reachableReturn(last, checker) ||
    !earlierReturnsCannotRender(
      producer.body.statements.slice(0, -1),
      guards,
      checker,
      call.arguments.some((argument) => !staticTruthy(argument, checker) && !staticFalsy(argument, checker)),
    ) ||
    !satisfiesGuards(last.expression, guards, checker)
  )
    return;
  const node = returnedField(last.expression, resultPath.slice(0, -1));
  if (!node || !ts.isIdentifier(node)) return;
  const projection = parsedProjection(node, list, program);
  if (!projection || !unusedOutsideProjection(producer, node, projection.binding, list, checker)) return;
  const parameterIndex = producer.parameters.findIndex((parameter) =>
    isIdentifierUse(projection.input, parameter, checker),
  );
  const input = parameterIndex < 0 ? projection.input : call.arguments[parameterIndex];
  if (input && inputCannotYieldObject(input, [projection.rootKey, list])) return;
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

export { declarationAt, hasEarlyExit, iframePresentationProps, proveUnnamedFrameSource, reachableReturn };
export type { FrameGuard };
