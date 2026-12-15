// plaintext-password-storage: a request-supplied password is written to the database without being
// hashed. Only writes are judged; a bare password column proves nothing because the hash may be
// applied in a service.
import { ts } from '../../shared/analysis/compiler.js';
import { propertyKeyName, lastSegment, nameWords, referencesOf } from './shared.js';
import {
  unwrap,
  unwrapAwaited,
  objectLiteralOf,
  findProperty,
  methodName,
  effectiveDataProperty,
} from '../exposure/literals.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../../shared/types.js';
import { enclosingFunction, hasBitFlag, isMemberCall } from '../../shared/analysis/ast-helpers.js';
import { constInitializer, effectiveProperty, importedMember } from '../../shared/analysis/ast-semantics.js';
import { declaringModule } from '../bindings.js';
import { isProjectSource } from '../taint/summaries.js';
import { bodyOf } from '../declarations.js';

const ruleId = 'plaintext-password-storage';
const traceSinkKind = 'html';
const passwordKeys = new Set(['password', 'passwd', 'pwd', 'userpassword', 'userpasswd', 'user_password']);
// A value named like one of these words is already a digest or ciphertext.
const hashedWords = new Set(['hash', 'hashed', 'digest', 'encrypted', 'crypt', 'cipher', 'bcrypt', 'argon', 'salted']);
const ormWriteMethods = new Set([
  'create',
  'createMany',
  'bulkCreate',
  'insert',
  'insertOne',
  'insertMany',
  'update',
  'updateOne',
  'updateMany',
  'upsert',
  'save',
  'values',
  'set',
  'findOneAndUpdate',
  'findByIdAndUpdate',
  'merge',
]);
// Properties that wrap the written columns: Prisma `data`/`create`/`update`, Mongo `$set`, Drizzle
// `set`.
const wrapperProperties = new Set(['data', 'create', 'update', '$set', 'set', 'values', 'defaults']);
const sqlRunMethods = new Set(['query', 'execute', 'run', 'exec', 'raw', 'unsafe', 'prepare', 'all', 'get']);
const sqlWritesPassword = /\b(?:insert\s+into|update)\b[\s\S]*\b(?:password|passwd|pwd)\b/i;
const maxWrapperDepth = 3;
const hashFunction = /^(?:hash(?:Sync|Password)?|scrypt(?:Sync)?|pbkdf2(?:Sync)?)$/i;
const hookOperations = new Map<string, string[]>([
  ['beforeinsert', ['create', 'insert', 'save']],
  ['beforecreate', ['create']],
  ['beforesave', ['create', 'save']],
  ['beforeupdate', ['update', 'save']],
  ['beforevalidate', ['create', 'save']],
  ['beforebulkcreate', ['bulkCreate']],
]);
// Value objects and message builders also have `create`; their receivers say so
// (`LoginCommand.create`).
const nonDatabaseReceiver =
  /(?:Command|Dto|Request|Response|Schema|Event|Builder|Factory|Payload|Input|Params|Props|Form|Mock)$/;
const hookCache = new WeakMap<ProgramAdapter, Set<string>>();

const hashingAdvice = 'Hash it with `bcrypt` or `argon2` before the write and store only the hash.';
const untracedReason = 'The value is a function parameter; confirm callers hash it before it reaches this write.';
const secondHopReason = 'Reached through two calls; confirm the intermediate functions hash the value.';

function isPasswordKey(name: string | undefined) {
  return name !== undefined && passwordKeys.has(name.toLowerCase());
}

function isHashedName(name: string | undefined) {
  return name !== undefined && nameWords(name).some((word) => hashedWords.has(word));
}

function assignsPasswordHash(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    isPasswordKey(lastSegment(node.left))
  ) {
    const value = unwrapAwaited(node.right);
    return ts.isCallExpression(value) && hashFunction.test(lastSegment(value.expression) ?? '');
  }
  return !!ts.forEachChild(node, assignsPasswordHash);
}

const sequelizeModules = new Set(['sequelize', 'sequelize-typescript', '@sequelize/core']);
const decoratorModules = new Set([
  'typeorm',
  '@mikro-orm/core',
  'sequelize-typescript',
  '@sequelize/core/decorators-legacy',
]);

function isOrmRegistration(call: CallExpression, receiver: Expression, pre: boolean, checker: CheckerAdapter) {
  const registration = checker.getResolvedSignature(call)?.declaration;
  if (registration) {
    const module = declaringModule(registration, checker);
    return pre ? module === 'mongoose' : !!module && sequelizeModules.has(module);
  }
  // With package types absent, require a schema constructor or model base from the ORM.
  if (!ts.isIdentifier(receiver)) return false;
  if (pre) {
    const schema = constInitializer(receiver, checker);
    if (!schema || (!ts.isNewExpression(schema) && !ts.isCallExpression(schema))) return false;
    const binding = importedMember(schema.expression, checker);
    return binding?.module === 'mongoose' && binding.exported === 'Schema';
  }
  const model = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!model || !ts.isClassDeclaration(model)) return false;
  const base = model.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
  const binding = base && importedMember(base.expression, checker);
  return !!binding && sequelizeModules.has(binding.module) && binding.exported === 'Model';
}

function registeredHook(node: Node, checker: CheckerAdapter) {
  if (ts.isMethodDeclaration(node) && ts.isClassDeclaration(node.parent) && node.body) {
    const operations = (ts.getDecorators(node) ?? []).flatMap(({ expression }) => {
      const callee = ts.isCallExpression(expression) ? expression.expression : expression;
      const binding = importedMember(callee, checker);
      if (!binding?.exported || !decoratorModules.has(binding.module)) return [];
      return hookOperations.get(binding.exported.toLowerCase()) ?? [];
    });
    return { model: node.parent.name?.text, operations, body: node.body };
  }
  if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return;
  const method = node.expression.name.text;
  const [event] = node.arguments;
  const callback = node.arguments.at(-1);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const name = method === 'pre' && event && ts.isStringLiteralLike(event) ? 'before' + event.text : method;
  const operations = hookOperations.get(name.toLowerCase());
  const receiver = node.expression.expression;
  if (operations && isOrmRegistration(node, receiver, method === 'pre', checker))
    return { model: lastSegment(receiver), operations, body: callback.body };
}

function modelKey(name: string) {
  return name.replace(/(?:Entity|Schema|Model)$/i, '').toLowerCase();
}

// Only a hash written by this model's lifecycle callback can excuse a matching ORM write.
function hashingHooks(program: ProgramAdapter, checker: CheckerAdapter) {
  const cached = hookCache.get(program);
  if (cached) return cached;
  const hooks = new Set<string>();
  function visit(node: Node): void {
    const hook = registeredHook(node, checker);
    if (hook?.model && hook.operations.length && assignsPasswordHash(hook.body))
      for (const operation of hook.operations) hooks.add(modelKey(hook.model) + '.' + operation);
    ts.forEachChild(node, visit);
  }
  for (const source of program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [])
    if (isProjectSource(source) && /before|\.pre\b/i.test(source.text)) visit(source);
  hookCache.set(program, hooks);
  return hooks;
}

// Object literals a write call stores, looking through the wrappers ORMs put around the columns.
function writtenObjects(expression: Expression, checker: CheckerAdapter, depth = 0): ObjectLiteralExpression[] {
  const node = unwrap(expression);
  if (!node || depth > maxWrapperDepth) return [];
  if (ts.isArrayLiteralExpression(node))
    return node.elements.flatMap((element) => writtenObjects(element, checker, depth + 1));
  const literal = objectLiteralOf(node, checker);
  if (!literal) return [];
  const nested = literal.properties
    .filter(
      (property): property is PropertyAssignment =>
        ts.isPropertyAssignment(property) && wrapperProperties.has(propertyKeyName(property.name) ?? ''),
    )
    .flatMap((property) => writtenObjects(property.initializer, checker, depth + 1));
  return [literal, ...nested];
}

function passwordValues(literal: ObjectLiteralExpression) {
  return literal.properties.flatMap((property) => {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return [];
    const key = propertyKeyName(property.name);
    const value = key !== undefined && isPasswordKey(key) ? findProperty(literal, key)?.value : undefined;
    return value && key ? [{ key, value }] : [];
  });
}

type DelegatedUpdate = 'transformed' | 'forwarded' | false;

function describeWrite(label: string, delegated: DelegatedUpdate) {
  if (delegated === 'transformed')
    return `A password from ${label} reaches a project update method. Confirm the payload is hashed before storage.`;
  if (delegated === 'forwarded')
    return `A password from ${label} is forwarded to updateMany without visible hashing. Verify that the bulk update hashes it before storage.`;
  return `A plaintext password from ${label} is stored without hashing, so a database leak exposes every user's password. ${hashingAdvice}`;
}

// A value that reaches the write from the request is a finding; a bare password parameter is only
// contextual.
function checkStoredValue(value: Expression, context: SecurityRuleContext, delegated: DelegatedUpdate = false) {
  if (isHashedName(lastSegment(value)) || isHashedName(value.getText())) return;
  const traced = context.taint.trace(value, traceSinkKind);
  if (traced) {
    const message = describeWrite(traced.label, delegated);
    const reason = traced.hops >= 2 ? secondHopReason : undefined;
    return context.report(value, ruleId, message, reason, { taint: traced });
  }
  if (!context.taint.isUntracedParameter(value) || !isPasswordKey(lastSegment(value))) return;
  context.report(value, ruleId, describeWrite('a function parameter', delegated), untracedReason);
}

const hashesByParameter = new WeakMap<Identifier, { checker: CheckerAdapter; fields: Map<string, boolean> }>();

// `userService.create({ password })` where the project's own `create` hashes before its write; the
// write inside it is judged on its own.
function callsHashingProjectFunction(call: CallExpression, index: number, key: string, context: SecurityRuleContext) {
  const declaration = context.checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration) || !isProjectSource(declaration.getSourceFile())) return false;
  const body = bodyOf(declaration);
  const parameter = declaration.parameters[index]?.name;
  if (!body || !parameter || !ts.isIdentifier(parameter)) return false;
  let cache = hashesByParameter.get(parameter);
  if (!cache || cache.checker !== context.checker) {
    cache = { checker: context.checker, fields: new Map() };
    hashesByParameter.set(parameter, cache);
  }
  const known = cache.fields.get(key);
  if (known !== undefined) return known;
  const hashed = onlyUsedForHashing(parameter, body, key, context.checker);
  cache.fields.set(key, hashed);
  return hashed;
}

function onlyUsedForHashing(parameter: Identifier, body: Node, key: string, checker: CheckerAdapter) {
  let hashed = false;
  for (const reference of referencesOf(parameter, body, checker)) {
    const access = reference.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) return false;
    if (access.name.text !== key) continue;
    const use = access.parent;
    if (
      !ts.isCallExpression(use) ||
      use.arguments[0] !== access ||
      !/^(?:hash\w*|scrypt|pbkdf2)$/i.test(methodName(use) ?? '')
    )
      return false;
    hashed = true;
  }
  return hashed;
}

function checkOrmWrite(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  const callee = unwrap(call.expression);
  if (!method || !ormWriteMethods.has(method) || !ts.isPropertyAccessExpression(callee)) return;
  if (nonDatabaseReceiver.test(callee.expression.getText())) return;
  for (const [index, argument] of call.arguments.entries()) checkWriteArgument(call, index, argument, context);
}

function hasHashingSetter(attributes: Expression | undefined, key: string) {
  if (!attributes || !ts.isObjectLiteralExpression(attributes)) return false;
  const column = effectiveDataProperty(attributes, key)?.value;
  if (!column || !ts.isObjectLiteralExpression(column)) return false;
  const setter = effectiveProperty(column, 'set');
  if (!setter || setter === 'unknown' || !ts.isMethodDeclaration(setter)) return false;
  const statements = setter.body?.statements;
  if (statements?.length !== 1 || !ts.isExpressionStatement(statements[0])) return false;
  const write = statements[0].expression;
  if (!isMemberCall(write) || write.expression.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  if (write.expression.name.text !== 'setDataValue') return false;
  const [field, value] = write.arguments;
  if (!field || !ts.isStringLiteralLike(field) || field.text !== key) return false;
  return !!value && ts.isCallExpression(value) && hashFunction.test(lastSegment(value.expression) ?? '');
}

// Follow the instance back to its class, even when the model was imported under an alias.
function updatesThroughSetter(call: CallExpression, key: string, checker: CheckerAdapter) {
  if (!isMemberCall(call) || call.expression.name.text !== 'update' || call.arguments.length !== 1) return false;
  const receiver = call.expression.expression;
  if (!ts.isIdentifier(receiver)) return false;
  const lookup = unwrapAwaited(constInitializer(receiver, checker));
  if (!lookup || !isMemberCall(lookup) || lookup.expression.name.text !== 'findByPk') return false;
  const symbol = checker.getSymbolAtLocation(lookup.expression.expression);
  if (!symbol) return false;
  const model = hasBitFlag(symbol.flags, ts.SymbolFlags.Alias) ? checker.getAliasedSymbol(symbol) : symbol;
  const declaration = model.valueDeclaration;
  if (!declaration || !ts.isClassDeclaration(declaration) || !declaration.name) return false;
  return referencesOf(declaration.name, declaration.getSourceFile(), checker).some(({ parent }) => {
    if (!ts.isPropertyAccessExpression(parent) || parent.name.text !== 'init') return false;
    const init = parent.parent;
    return ts.isCallExpression(init) && init.expression === parent && hasHashingSetter(init.arguments[0], key);
  });
}

function writesTransformedPayload(body: Node, parameter: Identifier, checker: CheckerAdapter) {
  const forwarded = new Set<Node>(referencesOf(parameter, body, checker));
  let transformed = false;
  let direct = false;
  function visit(node: Node): void {
    if (ts.isCallExpression(node) && methodName(node) === 'update') {
      const payload = unwrapAwaited(node.arguments[0]);
      const source = payload && ts.isIdentifier(payload) ? unwrapAwaited(constInitializer(payload, checker)) : payload;
      if (
        source &&
        ts.isCallExpression(source) &&
        source.arguments.some((argument) => forwarded.has(ts.skipOuterExpressions(argument)))
      )
        transformed = true;
      else direct = true;
    }
    ts.forEachChild(node, visit);
  }
  visit(body);
  return transformed && !direct;
}

// A thin project wrapper can forward the full patch to a bulk method that prepares
// the stored payload. The wrapper itself is not proof of what reaches the database.
function delegatedUpdate(call: CallExpression, index: number, checker: CheckerAdapter): DelegatedUpdate {
  if (methodName(call) !== 'updateOne') return false;
  const method = checker.getResolvedSignature(call)?.declaration;
  if (!method || !ts.isMethodDeclaration(method) || !method.body || !isProjectSource(method.getSourceFile()))
    return false;
  const parameter = method.parameters[index]?.name;
  if (!parameter || !ts.isIdentifier(parameter)) return false;
  const uses = referencesOf(parameter, method.body, checker);
  if (uses.length !== 1) return false;
  const delegate = uses[0].parent;
  if (!isMemberCall(delegate) || delegate.expression.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  if (delegate.expression.name.text !== 'updateMany' || delegate.arguments[index] !== uses[0]) return false;
  const bulk = checker.getResolvedSignature(delegate)?.declaration;
  if (!bulk || !ts.isMethodDeclaration(bulk) || !bulk.body || !isProjectSource(bulk.getSourceFile())) return false;
  const fields = bulk.parameters[index]?.name;
  if (!fields || !ts.isIdentifier(fields)) return false;
  return writesTransformedPayload(bulk.body, fields, checker) ? 'transformed' : 'forwarded';
}

function checkWriteArgument(call: CallExpression, index: number, argument: Expression, context: SecurityRuleContext) {
  for (const literal of writtenObjects(argument, context.checker))
    for (const { key, value } of passwordValues(literal)) {
      if (literal === unwrap(argument) && callsHashingProjectFunction(call, index, key, context)) continue;
      if (literal === unwrap(argument) && updatesThroughSetter(call, key, context.checker)) continue;
      checkStoredValue(value, context, literal === unwrap(argument) && delegatedUpdate(call, index, context.checker));
    }
}

// `user.password = req.body.password; await user.save()`: assignments to the saved document in the
// same function.
function checkAssignThenSave(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (methodName(call) !== 'save' || !ts.isPropertyAccessExpression(callee)) return;
  const receiver = unwrap(callee.expression);
  if (!ts.isIdentifier(receiver)) return;
  const scope = enclosingFunction(call) ?? context.sourceFile;
  for (const reference of referencesOf(receiver, scope, context.checker)) {
    const access = reference.parent;
    const assignment = access?.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) continue;
    if (!isPasswordKey(access.name.text)) continue;
    if (!ts.isBinaryExpression(assignment) || assignment.left !== access) continue;
    if (assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) continue;
    checkStoredValue(unwrap(assignment.right), context);
  }
}

function sqlText(expression: Expression): string | undefined {
  const node = unwrap(expression);
  if (!node) return;
  if (ts.isStringLiteralLike(node)) return node.text;
  if (ts.isTemplateExpression(node))
    return node.head.text + node.templateSpans.map((span) => '?' + span.literal.text).join('');
}

// Raw `INSERT`/`UPDATE` on a password column: a bound parameter or interpolation named like the
// password.
function checkRawSql(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  if (!method || !sqlRunMethods.has(method) || !sqlWritesPassword.test(sqlText(call.arguments[0]) ?? '')) return;
  const first = unwrap(call.arguments[0]);
  const interpolated = ts.isTemplateExpression(first) ? first.templateSpans.map((span) => span.expression) : [];
  const bound = unwrap(call.arguments[1]);
  const parameters = bound && ts.isArrayLiteralExpression(bound) ? bound.elements : [];
  for (const value of [...interpolated, ...parameters])
    if (isPasswordKey(lastSegment(value))) checkStoredValue(unwrap(value), context);
}

function checkPlaintextPassword(node: Node, context: SecurityRuleContext) {
  if (!ts.isCallExpression(node)) return;
  const callee = unwrap(node.expression);
  if (ts.isPropertyAccessExpression(callee) && ormWriteMethods.has(callee.name.text)) {
    const model = lastSegment(callee.expression);
    if (model && hashingHooks(context.program, context.checker).has(modelKey(model) + '.' + callee.name.text)) return;
  }
  checkOrmWrite(node, context);
  checkAssignThenSave(node, context);
  checkRawSql(node, context);
}

export { checkPlaintextPassword };
