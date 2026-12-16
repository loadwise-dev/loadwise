import { isBuiltin } from 'node:module';
import {
  identifiersByName,
  immediateInvocation,
  memberAccess,
  outermostExpression,
  referencesOf,
} from '../shared/analysis/ast-semantics.js';
import { syntaxKindSet, ts } from '../shared/analysis/compiler.js';
import { checkedStringArgument, replacedThroughAlias, STRING_METHODS } from './json-string-checks.js';
import { walkNodes } from './walk.js';
import { constInitializerOf, findingAt, isAccess, isIgnoredSource, MAX_ALIAS_DEPTH } from './source-helpers.js';
import type {
  BindingName,
  AsExpression,
  CallExpression,
  Expression,
  Identifier,
  Node,
  SourceFile,
  Statement,
  TypeAssertion,
  TypeNode,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

const RULE_ID = 'unchecked-json-cast';
const TYPESCRIPT_FILE = /\.[cm]?tsx?$/i;
const REQUEST_NAME = /^req(?:uest)?$/;
// Methods that check a value against a schema: zod, valibot, yup, joi, superstruct, io-ts, typia, ajv, TypeBox.
const VALIDATING_METHODS = new Set([
  'parse',
  'parseAsync',
  'safeParse',
  'safeParseAsync',
  'validate',
  'validateSync',
  'validateAsync',
  'assert',
  'assertEquals',
  'is',
  'check',
  'Check',
  'decode',
  'cast',
]);
// class-validator and class-transformer functions, plus named guards such as `isUser(value)` or `parseUser(value)`.
const VALIDATING_FUNCTIONS = new Set([
  'validate',
  'validateSync',
  'validateOrReject',
  'plainToInstance',
  'plainToClass',
]);
const VALIDATING_FUNCTION_NAME = /^(?:is|assert|validate|parse|ensure)[A-Z]/;
// celebrate and express-validator middleware passed next to a route handler.
const ROUTE_VALIDATORS = new Set(['celebrate', 'checkSchema', 'body']);
const NUMBER_PARSERS = new Set(['parseInt', 'parseFloat']);
// Global functions whose names look like guards but only test a number.
const BUILTIN_GLOBAL_PREDICATES = new Set(['isNaN', 'isFinite']);
const BUILTIN_GLOBAL_RECEIVERS = new Set(['JSON', 'Number', 'Date', 'Object', 'Array', 'Reflect', 'Math', 'String']);

// Targets that claim nothing beyond what the parser already guarantees.
const UNCLAIMED_TARGETS = syntaxKindSet(() => [
  ts.SyntaxKind.UnknownKeyword,
  ts.SyntaxKind.AnyKeyword,
  ts.SyntaxKind.StringKeyword,
  ts.SyntaxKind.NumberKeyword,
  ts.SyntaxKind.BooleanKeyword,
  ts.SyntaxKind.ObjectKeyword,
]);
const LOCAL_REASON =
  'The value comes from parsed text or a response body, not directly from a request; check whether its source is trusted.';
const GENERIC_REASON = 'The cast is to a type parameter, so the caller chooses the type and owns the check.';

type JsonSource = 'request body' | 'parsed JSON' | 'response body';

function isJsonCall(call: CallExpression, method: string): boolean {
  const callee = call.expression;
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'JSON' &&
    callee.name.text === method
  );
}

// The receiver of a body read such as `response.json()`.
function jsonBodyReceiver(node: Node): Expression | undefined {
  if (!ts.isCallExpression(node) || node.arguments.length > 0) return undefined;
  const callee = node.expression;
  return ts.isPropertyAccessExpression(callee) && callee.name.text === 'json' ? callee.expression : undefined;
}

function bindsName(name: BindingName, text: string): boolean {
  if (ts.isIdentifier(name)) return name.text === text;
  return name.elements.some((element) => !ts.isOmittedExpression(element) && bindsName(element.name, text));
}

// A handler receives its request as a parameter; a local `req` is usually a fetch response.
function isParameterName(identifier: Identifier): boolean {
  for (let ancestor: Node | undefined = identifier.parent; ancestor; ancestor = ancestor.parent) {
    if (ts.isFunctionLike(ancestor) && ancestor.parameters.some(({ name }) => bindsName(name, identifier.text))) {
      return true;
    }
  }
  return false;
}

function isRequestReceiver(node: Expression): boolean {
  const receiver = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(receiver)) return REQUEST_NAME.test(receiver.text) && isParameterName(receiver);
  // Koa keeps the request one level down: `ctx.request.body`.
  return ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'request';
}

// `req.body`, `ctx.request.body`, and a Lambda `event.body` string.
function isRequestBody(node: Expression): boolean {
  const body = ts.skipOuterExpressions(node);
  if (!ts.isPropertyAccessExpression(body) || body.name.text !== 'body') return false;
  const receiver = ts.skipOuterExpressions(body.expression);
  return (
    isRequestReceiver(receiver) || (ts.isIdentifier(receiver) && receiver.text === 'event' && isParameterName(receiver))
  );
}

function jsonSourceOf(
  expression: Expression,
  target: TypeNode,
): { source: JsonSource; fromRequest: boolean } | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isCallExpression(value) && isJsonCall(value, 'parse')) {
    const text = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
    // `JSON.parse(JSON.stringify(value))` clones a value the program already typed.
    if (text && ts.isCallExpression(text) && isJsonCall(text, 'stringify')) return undefined;
    return { source: 'parsed JSON', fromRequest: text !== undefined && isRequestBody(text) };
  }
  if (isRequestBody(value)) return { source: 'request body', fromRequest: true };
  const awaited = ts.isAwaitExpression(value) ? ts.skipOuterExpressions(value.expression) : undefined;
  const isPromiseTarget =
    ts.isTypeReferenceNode(target) && ts.isIdentifier(target.typeName) && target.typeName.text === 'Promise';
  const bodyCall = awaited ?? (isPromiseTarget ? value : undefined);
  const receiver = bodyCall && jsonBodyReceiver(bodyCall);
  if (!receiver) return undefined;
  const fromRequest = isRequestReceiver(receiver);
  return { source: fromRequest ? 'request body' : 'response body', fromRequest };
}

function isUntypedValue(type: TypeNode): boolean {
  return type.kind === ts.SyntaxKind.UnknownKeyword || type.kind === ts.SyntaxKind.AnyKeyword;
}

function isUnknownRecord(target: TypeNode): boolean {
  if (ts.isArrayTypeNode(target)) return isUntypedValue(target.elementType);
  if (!ts.isTypeReferenceNode(target) || !ts.isIdentifier(target.typeName)) return false;
  const name = target.typeName.text;
  const values = target.typeArguments ?? [];
  if (name === 'Promise' && values.length === 1) return claimsNothing(values[0]);
  // `Partial<T>` announces that every field is checked before use.
  if (name === 'Partial') return true;
  return name === 'Record' && values.length === 2 && isUntypedValue(values[1]);
}

function claimsNothing(target: TypeNode): boolean {
  const type = ts.isParenthesizedTypeNode(target) ? target.type : target;
  if (ts.isUnionTypeNode(type)) return type.types.every((member) => isNullish(member) || claimsNothing(member));
  // `{ id?: unknown }` names fields without claiming their types.
  if (ts.isTypeLiteralNode(type)) {
    return type.members.every(
      (member) => ts.isPropertySignature(member) && member.type?.kind === ts.SyntaxKind.UnknownKeyword,
    );
  }
  return UNCLAIMED_TARGETS.has(type.kind) || isUnknownRecord(type);
}

function isNullish(type: TypeNode): boolean {
  if (type.kind === ts.SyntaxKind.UndefinedKeyword) return true;
  return ts.isLiteralTypeNode(type) && type.literal.kind === ts.SyntaxKind.NullKeyword;
}

function isTypeParameterTarget(target: TypeNode, at: Node): boolean {
  if (!ts.isTypeReferenceNode(target) || !ts.isIdentifier(target.typeName)) return false;
  const name = target.typeName.text;
  for (let ancestor: Node | undefined = at.parent; ancestor; ancestor = ancestor.parent) {
    if (!ts.isFunctionLike(ancestor) && !ts.isClassLike(ancestor)) continue;
    if (ancestor.typeParameters?.some((parameter) => parameter.name.text === name)) return true;
  }
  return false;
}

// The innermost declaration `identifier` refers to in its file; undefined for a global.
function bindingOf(identifier: Identifier, checker?: CheckerAdapter): Node | undefined {
  // Boundary checks have a program. Use its index instead of scanning the same lexical scopes for every parse.
  if (checker) {
    const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
    if (!declaration || declaration.getSourceFile() !== identifier.getSourceFile()) return;
    return ts.findAncestor(declaration, ts.isImportDeclaration) ?? declaration;
  }
  for (let scope: Node | undefined = identifier.parent; scope; scope = scope.parent) {
    const declaration = bindingInScope(scope, identifier.text);
    if (declaration) return declaration;
  }
  return undefined;
}

// For `const { posix } = require('node:path')` the checker gives the binding element, while
// the syntax-only lookup gives the variable declaration that holds the require call.
function requiredSpecifier(binding: Node): string | undefined {
  const declaration = ts.isBindingElement(binding) ? binding.parent.parent : binding;
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return undefined;
  const call = ts.skipOuterExpressions(declaration.initializer);
  const isRequire = ts.isCallExpression(call) && ts.isIdentifier(call.expression) && call.expression.text === 'require';
  const specifier = isRequire ? call.arguments[0] : undefined;
  return specifier && ts.isStringLiteralLike(specifier) ? specifier.text : undefined;
}

function isBuiltinImport(declaration: Node): boolean {
  const specifier = ts.isImportDeclaration(declaration) ? declaration.moduleSpecifier : undefined;
  const moduleName = specifier && ts.isStringLiteral(specifier) ? specifier.text : requiredSpecifier(declaration);
  return moduleName !== undefined && isBuiltin(moduleName);
}

// A JavaScript global such as `Date` or `Object`, or a Node built-in module such as `path`: `Date.parse`, `Object.is`
// and `path.parse` read or compare a value without checking its shape.
function isBuiltinReceiver(receiver: Expression, checker?: CheckerAdapter, aliasDepth = 0): boolean {
  const member = memberAccess(receiver);
  if (member) {
    const owner = ts.skipOuterExpressions(member.receiver);
    return (
      ts.isIdentifier(owner) &&
      owner.text === 'globalThis' &&
      BUILTIN_GLOBAL_RECEIVERS.has(member.name) &&
      !bindingOf(owner, checker)
    );
  }
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = bindingOf(receiver, checker);
  if (!declaration) return BUILTIN_GLOBAL_RECEIVERS.has(receiver.text);
  if (isBuiltinImport(declaration)) return true;
  if (aliasDepth >= MAX_ALIAS_DEPTH) return false;
  const initializer = constInitializerOf(declaration);
  return initializer !== undefined && isBuiltinReceiver(ts.skipOuterExpressions(initializer), checker, aliasDepth + 1);
}

function isValidatingCall(call: CallExpression, checker?: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    const receiver = ts.skipOuterExpressions(callee.expression);
    if (ts.isIdentifier(receiver) && receiver.text === 'JSON') return false;
    // The name test comes first: resolving the receiver walks the enclosing function, too slow for every call.
    if (!VALIDATING_METHODS.has(callee.name.text)) return false;
    return !isBuiltinReceiver(receiver, checker);
  }
  if (!ts.isIdentifier(callee) || NUMBER_PARSERS.has(callee.text)) return false;
  if (!VALIDATING_FUNCTIONS.has(callee.text) && !VALIDATING_FUNCTION_NAME.test(callee.text)) return false;
  const declaration = bindingOf(callee, checker);
  return declaration ? !isBuiltinImport(declaration) : !BUILTIN_GLOBAL_PREDICATES.has(callee.text);
}

function validationArguments(scope: Node, checker: CheckerAdapter): Expression[] {
  const inputs: Expression[] = [];
  walkNodes(
    scope,
    (node) => {
      if (ts.isCallExpression(node) && isValidatingCall(node, checker)) {
        for (const argument of node.arguments) inputs.push(ts.skipOuterExpressions(argument));
      }
    },
    (node) => node !== scope && ts.isFunctionLike(node),
  );
  return inputs;
}

// Repeated reads of req.body can name the same input. Separate parse calls produce distinct objects.
function sameInput(input: Expression, value: Expression, checker: CheckerAdapter): boolean {
  if (input === value) return true;
  if (ts.isIdentifier(input) && ts.isIdentifier(value)) {
    const binding = checker.getSymbolAtLocation(input);
    return !!binding && binding === checker.getSymbolAtLocation(value);
  }
  const left = memberAccess(input);
  const right = memberAccess(value);
  return (
    !!left &&
    !!right &&
    left.name === right.name &&
    sameInput(ts.skipOuterExpressions(left.receiver), ts.skipOuterExpressions(right.receiver), checker)
  );
}

function validatesCast(
  inputs: Expression[],
  cast: AsExpression | TypeAssertion,
  checker: CheckerAdapter,
  alias?: Expression,
): boolean {
  const value = ts.skipOuterExpressions(cast.expression);
  let owner: Node = cast;
  while (ts.isParenthesizedExpression(owner.parent)) owner = owner.parent;
  const declaration = owner.parent;
  const named =
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer === owner &&
    ts.isIdentifier(declaration.name) &&
    declaration.name;
  return inputs.some(
    (input) =>
      sameInput(input, value, checker) ||
      (alias && sameInput(input, ts.skipOuterExpressions(alias), checker)) ||
      (named && sameInput(input, named, checker)),
  );
}

// The value of a static property `name: value`, `'name': value` or shorthand `{ name }`.
function propertyValue(literal: Node, name: string): Node | undefined {
  if (!ts.isObjectLiteralExpression(literal)) return undefined;
  for (const property of literal.properties) {
    if (ts.isShorthandPropertyAssignment(property) && property.name.text === name) return property.name;
    const staticName =
      ts.isPropertyAssignment(property) && (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name));
    if (staticName && property.name.text === name) return property.initializer;
  }
  return undefined;
}

function declarationBinding(declarations: readonly Node[], text: string): Node | undefined {
  return declarations.find(
    (declaration) =>
      (ts.isVariableDeclaration(declaration) || ts.isParameter(declaration)) && bindsName(declaration.name, text),
  );
}

// `var` declarations hoist to the enclosing function or file, whatever block they sit in.
function hoistedVarBinding(scope: Node, text: string): Node | undefined {
  let found: Node | undefined;
  const visit = (node: Node): void => {
    if (found || (node !== scope && ts.isFunctionLike(node))) return;
    if (ts.isVariableDeclarationList(node) && !(node.flags & ts.NodeFlags.BlockScoped)) {
      found = declarationBinding(node.declarations, text);
    }
    ts.forEachChild(node, visit);
  };
  visit(scope);
  return found;
}

function statementBinding(statement: Statement, text: string): Node | undefined {
  if (ts.isVariableStatement(statement)) return declarationBinding(statement.declarationList.declarations, text);
  if ((ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) && statement.name?.text === text) {
    return statement;
  }
  const clause = ts.isImportDeclaration(statement) ? statement.importClause : undefined;
  if (!clause) return undefined;
  const named = clause.namedBindings;
  const importsName =
    clause.name?.text === text ||
    (named && ts.isNamespaceImport(named)
      ? named.name.text === text
      : named?.elements.some((item) => item.name.text === text));
  return importsName ? statement : undefined;
}

function firstStatementBinding(statements: readonly Statement[], text: string): Node | undefined {
  for (const statement of statements) {
    const binding = statementBinding(statement, text);
    if (binding) return binding;
  }
  return undefined;
}

// The declaration that `text` binds to directly inside one lexical scope, if any.
function bindingInScope(scope: Node, text: string): Node | undefined {
  if (ts.isFunctionLike(scope)) {
    return declarationBinding(scope.parameters, text) ?? hoistedVarBinding(scope, text);
  }
  if (ts.isSourceFile(scope) || ts.isBlock(scope) || ts.isModuleBlock(scope)) {
    const own = firstStatementBinding(scope.statements, text);
    return own ?? (ts.isSourceFile(scope) ? hoistedVarBinding(scope, text) : undefined);
  }
  if (ts.isCaseBlock(scope))
    return firstStatementBinding(
      scope.clauses.flatMap((clause) => [...clause.statements]),
      text,
    );
  if (ts.isCatchClause(scope)) {
    return scope.variableDeclaration ? declarationBinding([scope.variableDeclaration], text) : undefined;
  }
  const isLoop = ts.isForStatement(scope) || ts.isForInStatement(scope) || ts.isForOfStatement(scope);
  const initializer = isLoop ? scope.initializer : undefined;
  if (!initializer || !ts.isVariableDeclarationList(initializer)) return undefined;
  return declarationBinding(initializer.declarations, text);
}

// Resolves `schema` to the innermost binding in scope at the reference, then accepts it only when it is
// `const schema = { ... }`, so a shadowing parameter or variable never borrows another scope's schema.
function constObjectNamed(identifier: Node): Node | undefined {
  if (!ts.isIdentifier(identifier)) return undefined;
  for (let scope: Node | undefined = identifier.parent; scope; scope = scope.parent) {
    const declaration = bindingInScope(scope, identifier.text);
    if (!declaration) continue;
    if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return undefined;
    const isConst = (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
    return isConst && declaration.initializer ? ts.skipOuterExpressions(declaration.initializer) : undefined;
  }
  return undefined;
}

// Fastify route options: `{ schema: { body: BodySchema } }`, or `{ schema }` naming a const with a `body` key.
function hasBodySchema(options: Node): boolean {
  const schema = propertyValue(options, 'schema');
  if (schema === undefined) return false;
  return propertyValue(constObjectNamed(schema) ?? schema, 'body') !== undefined;
}

function containsRouteValidator(middleware: Node): boolean {
  let found = false;
  walkNodes(middleware, (node) => {
    if (!ts.isCallExpression(node)) return false;
    const callee = ts.skipOuterExpressions(node.expression);
    found = isValidatingCall(node) || (ts.isIdentifier(callee) && ROUTE_VALIDATORS.has(callee.text));
    return found;
  });
  return found;
}

// `router.post('/', validate(schema), handler)`, `fastify.post('/', { schema: { body } }, handler)` and
// `fastify.route({ schema: { body }, handler })` validate the body before the handler runs.
function routeValidates(handler: Node): boolean {
  const { parent } = handler;
  if (!parent) return false;
  if (ts.isPropertyAssignment(parent)) return hasBodySchema(parent.parent);
  if (!ts.isCallExpression(parent) || !parent.arguments.some((argument) => argument === handler)) return false;
  return parent.arguments.some(
    (argument) => argument !== handler && (hasBodySchema(argument) || containsRouteValidator(argument)),
  );
}

type GuardTarget = string | { reference: Expression; checker: CheckerAdapter };

function matchesGuard(value: Expression, target: GuardTarget): boolean {
  const checked = ts.skipOuterExpressions(value);
  if (typeof target === 'string') return checked.getText() === target;
  return sameInput(checked, target.reference, target.checker);
}

function narrows(condition: Expression, target: GuardTarget, positive = true, allowAlias = true): boolean {
  const test = ts.skipOuterExpressions(condition);
  if (ts.isPrefixUnaryExpression(test) && test.operator === ts.SyntaxKind.ExclamationToken)
    return narrows(test.operand, target, !positive, allowAlias);
  if (allowAlias && typeof target !== 'string' && ts.isIdentifier(test)) {
    const alias = constInitializerOf(bindingOf(test, target.checker));
    return !!alias && narrows(alias, target, positive, false);
  }
  if (ts.isCallExpression(test) && positive && typeof target !== 'string') {
    const guarded = checkedStringArgument(test, target.checker);
    if (guarded && matchesGuard(guarded, target)) return true;
  }
  if (ts.isCallExpression(test) && ts.isPropertyAccessExpression(test.expression))
    return (
      positive &&
      ['isArray', 'isBuffer'].includes(test.expression.name.text) &&
      test.arguments.length === 1 &&
      matchesGuard(test.arguments[0], target)
    );
  if (!ts.isBinaryExpression(test)) return false;
  const operator = test.operatorToken.kind;
  if (operator === (positive ? ts.SyntaxKind.AmpersandAmpersandToken : ts.SyntaxKind.BarBarToken))
    return narrows(test.left, target, positive, allowAlias) || narrows(test.right, target, positive, allowAlias);
  if (operator === ts.SyntaxKind.InstanceOfKeyword) return positive && matchesGuard(test.left, target);
  const expected = positive
    ? [ts.SyntaxKind.EqualsEqualsToken, ts.SyntaxKind.EqualsEqualsEqualsToken]
    : [ts.SyntaxKind.ExclamationEqualsToken, ts.SyntaxKind.ExclamationEqualsEqualsToken];
  if (!expected.includes(operator)) return false;
  const checksType = (operand: Expression, kind: Expression) =>
    ts.isTypeOfExpression(operand) &&
    matchesGuard(operand.expression, target) &&
    ts.isStringLiteralLike(kind) &&
    (typeof target === 'string' || kind.text === 'string');
  return checksType(test.left, test.right) || checksType(test.right, test.left);
}

function exits(statement: Statement): boolean {
  if (ts.isBlock(statement)) {
    const last = statement.statements.at(-1);
    return last !== undefined && exits(last);
  }
  return (
    ts.isReturnStatement(statement) ||
    ts.isThrowStatement(statement) ||
    ts.isContinueStatement(statement) ||
    ts.isBreakStatement(statement)
  );
}

function assertsString(statement: Statement, target: GuardTarget): boolean {
  if (typeof target === 'string' || !ts.isExpressionStatement(statement)) return false;
  const call = ts.skipOuterExpressions(statement.expression);
  if (
    !ts.isCallExpression(call) ||
    ts.isOptionalChain(call) ||
    !call.arguments.some((argument) => matchesGuard(argument, target))
  )
    return false;
  const argument = checkedStringArgument(call, target.checker, 'assertion');
  return !!argument && matchesGuard(argument, target);
}

// `if (typeof req.body !== 'object') return;` before the cast rejects every value the cast would mistype.
function hasRejectionGuardBefore(parent: Node, child: Node, target: GuardTarget): boolean {
  if (!ts.isBlock(parent) && !ts.isSourceFile(parent) && !ts.isCaseOrDefaultClause(parent)) return false;
  const statements: readonly Statement[] = parent.statements;
  const index = statements.findIndex((statement) => statement === child);
  if (index <= 0) return false;
  return statements
    .slice(0, index)
    .some(
      (statement, position) =>
        ((position === index - 1 || (typeof target !== 'string' && ts.isIdentifier(target.reference))) &&
          assertsString(statement, target)) ||
        (ts.isIfStatement(statement) &&
          !statement.elseStatement &&
          exits(statement.thenStatement) &&
          narrows(statement.expression, target, false)),
    );
}

// `if (typeof req.body === 'string') return req.body as string` casts a value the condition already checked.
function isNarrowedBranch(cast: Expression, checker?: CheckerAdapter): boolean {
  const reference = ts.skipOuterExpressions(cast);
  const target = checker ? { reference, checker } : reference.getText();
  for (let child: Node = cast, parent = cast.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) return false;
    const condition =
      (ts.isIfStatement(parent) && parent.thenStatement === child && parent.expression) ||
      (ts.isConditionalExpression(parent) && parent.whenTrue === child && parent.condition);
    if (condition && narrows(condition, target)) return true;
    if (hasRejectionGuardBefore(parent, child, target)) return true;
  }
  return false;
}

// A write to a different top-level key leaves the candidate field intact.
// Computed writes and writes within the same branch are ambiguous.
function fieldAccess(reference: Identifier) {
  const root = outermostExpression(reference);
  let access = root;
  const member = memberAccess(root.parent);
  while (isAccess(access.parent) && access.parent.expression === access) access = outermostExpression(access.parent);
  return { access, key: member?.receiver === root ? member.name : undefined };
}

function fallbackField(access: Expression) {
  const value = access.parent;
  if (
    !ts.isBinaryExpression(value) ||
    value.left !== access ||
    !ts.isStringLiteralLike(ts.skipOuterExpressions(value.right))
  )
    return;
  if (
    value.operatorToken.kind !== ts.SyntaxKind.QuestionQuestionToken &&
    value.operatorToken.kind !== ts.SyntaxKind.BarBarToken
  )
    return;
  const variable = outermostExpression(value).parent;
  if (
    ts.isVariableDeclaration(variable) &&
    ts.isBlock(variable.parent.parent.parent) &&
    ts.isIdentifier(variable.name) &&
    constInitializerOf(variable)
  )
    return { variable, name: variable.name, block: variable.parent.parent.parent };
}

function unguardedStringCall(reference: Identifier, scope: Node, checker: CheckerAdapter): boolean {
  const receiver = outermostExpression(reference);
  const member = receiver.parent;
  const method = memberAccess(member);
  if (!method || method.receiver !== receiver || !STRING_METHODS.has(method.name)) return false;
  const call = member.parent;
  if (!ts.isCallExpression(call) || call.expression !== member || call.questionDotToken) return false;
  const target = { reference, checker };
  for (let child: Node = call; child !== scope; child = child.parent) {
    const parent = child.parent;
    if (
      ts.isFunctionLike(parent) &&
      (!immediateInvocation(parent) || (ts.isFunctionExpression(parent) && parent.asteriskToken))
    )
      return false;
    if (guardedStringUse(parent, child, target)) return false;
  }
  return true;
}

function guardedStringUse(parent: Node, child: Node, target: GuardTarget): boolean {
  if (ts.isBinaryExpression(parent) && parent.right === child) {
    if (parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken) return narrows(parent.left, target);
    if (parent.operatorToken.kind === ts.SyntaxKind.BarBarToken) return narrows(parent.left, target, false);
  }
  if (ts.isIfStatement(parent) && parent.expression !== child)
    return narrows(parent.expression, target, parent.thenStatement === child);
  if (ts.isConditionalExpression(parent) && parent.condition !== child)
    return narrows(parent.condition, target, parent.whenTrue === child);
  return hasRejectionGuardBefore(parent, child, target);
}

// A default string cannot make a nonzero numeric field safe to call string methods on.
function callsStringMethodOnField(cast: AsExpression | TypeAssertion, checker: CheckerAdapter): boolean {
  const binding = outermostExpression(cast).parent;
  if (!ts.isVariableDeclaration(binding) || !ts.isIdentifier(binding.name)) return false;
  const statement = binding.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const scope = statement.parent;
  const writes = new Set<string>();
  for (const reference of referencesOf(binding.name, scope, checker)) {
    if (reference.pos < binding.end) continue;
    const { access, key } = fieldAccess(reference);
    if (ts.isAssignmentTarget(access)) {
      if (key === undefined) return false;
      writes.add(key);
      continue;
    }
    const field = fallbackField(access);
    if (!field || (writes.size && (key === undefined || writes.has(key))) || isNarrowedBranch(access, checker))
      continue;
    if (replacedThroughAlias(field.variable, access, checker)) continue;
    // Sibling blocks often reuse the same name. Consult only this const's lexical block.
    const uses = identifiersByName(field.block).get(field.name.text);
    if (
      uses?.some(
        (use) =>
          use.pos >= field.variable.end &&
          bindingOf(use, checker) === field.variable &&
          unguardedStringCall(use, scope, checker),
      )
    )
      return true;
  }
  return false;
}

function checkJsonCasts(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!TYPESCRIPT_FILE.test(file) || isIgnoredSource(sourceFile, file)) return [];
  if (!/\bJSON\.parse\b|\.json\(\)|\.body\b/.test(sourceFile.text)) return [];
  const findings: Finding[] = [];
  const inputsByScope = new Map<Node, Expression[]>();
  walkNodes(sourceFile, (node) => {
    if (!ts.isAsExpression(node) && !ts.isTypeAssertionExpression(node)) return;
    if (claimsNothing(node.type)) return;
    const value = ts.skipOuterExpressions(node.expression);
    const alias = ts.isIdentifier(value) ? constInitializerOf(bindingOf(value, checker)) : undefined;
    const origin = jsonSourceOf(alias ?? value, node.type);
    if (!origin || isNarrowedBranch(node.expression)) return;
    const scope = ts.findAncestor(node.parent, ts.isFunctionLike) ?? sourceFile;
    if (routeValidates(scope)) return;
    const inputs = inputsByScope.get(scope) ?? validationArguments(scope, checker);
    inputsByScope.set(scope, inputs);
    if (validatesCast(inputs, node, checker, alias)) return;
    const finding = findingAt(
      sourceFile,
      file,
      node,
      RULE_ID,
      `The ${origin.source} is cast to \`${node.type.getText(sourceFile)}\` without being checked, so a missing or wrongly typed field passes the compiler and fails later, far from here. Validate it with a schema (zod, valibot, joi, typia) or a type guard before use.`,
    );
    const contextualReason = isTypeParameterTarget(node.type, node)
      ? GENERIC_REASON
      : origin.fromRequest || callsStringMethodOnField(node, checker)
        ? undefined
        : LOCAL_REASON;
    findings.push(contextualReason ? { ...finding, contextualReason } : finding);
  });
  return findings;
}

export { checkJsonCasts, isValidatingCall };
