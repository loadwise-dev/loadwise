// Shared by the rules that only matter when the work happens for a request: which function is a
// request handler, and whether a value ends up in its response.
import { ts } from '../../shared/analysis/compiler.js';
import { isProvenFastifyReceiver } from './fastify-receivers.js';
import {
  frameworkHandlerKind,
  hasNamedExportModifier,
  isAdonisResponseCall,
  isFrameworkResponseCall,
  isH3SendCall,
  isKoaBodyWrite,
} from './framework-request-handlers.js';
import type {
  BindingName,
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  HasModifiers,
  Identifier,
  Node,
  NodeArray,
  ParameterDeclaration,
  PropertyAssignment,
  SourceFile,
  Statement,
  VariableStatement,
} from 'typescript';
import type { MethodCall } from '../types/method-call.js';
import type { RequestHandlerFunction } from '../types/request-handler.js';
import { isMemberCall } from '../../shared/analysis/ast-helpers.js';
import { bindingScopeOf } from '../../security/lexical-declaration.js';

const ROUTE_DECORATORS = new Set([
  'Get',
  'Post',
  'Put',
  'Patch',
  'Delete',
  'All',
  'Head',
  'Options',
  'Query',
  'Mutation',
  'ResolveField',
]);
const HTTP_VERB_EXPORTS = new Set(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']);
const REQUEST_PARAMETER = /^_?req(?:uest)?$/;
const RESPONSE_PARAMETER = /^(?:_?(?:res|response|reply)|h)$/;
const RESPONSE_RECEIVER = /^(?:res|response|reply|ctx|c|NextResponse|Response)$/;
const RESPONSE_METHODS = new Set(['json', 'send', 'jsonp', 'text', 'html']);
// `exportToExcel(res, rows)`, `buildPdf(rows)`: a file generated from the rows is the response,
// sized by the rows.
const EXPORT_HELPER_NAME =
  /^(?:export|generate|build|create|make|write|render|send|stream)\w*(?:excel|xlsx|csv|pdf|workbook|spreadsheet)/i;
// `app/**/route.ts` (App Router) and `pages/api/**` (Pages Router) are handler files by location
// alone.
const NEXT_ROUTE_FILE = /(?:^|[/\\])app[/\\](?:.*[/\\])?route\.[cm]?[jt]sx?$/;
const NEXT_PAGES_API_FILE = /(?:^|[/\\])pages[/\\]api[/\\].+\.[cm]?[jt]sx?$/;
const USE_SERVER_DIRECTIVE = 'use server';
const HONO_MODULE = /^@?hono(?:[/-]|$)/;
const FASTIFY_MODULE = /^(?:fastify|@fastify\/|fastify-)/;
const ROUTE_METHODS = new Set(['get', 'post', 'put', 'patch', 'delete', 'all', 'head', 'options', 'on', 'route']);
const LEGACY_FASTIFY_OPTIONS = new Set(['handler', 'preHandler', 'onRequest', 'preValidation', 'preParsing']);
const FASTIFY_REQUEST_HOOKS = new Set([
  'onRequest',
  'preParsing',
  'preValidation',
  'preHandler',
  'preSerialization',
  'onError',
  'onSend',
  'onResponse',
  'onTimeout',
  'onRequestAbort',
]);
const FASTIFY_RESPONSE_TRANSFORMS = new Set(['preSerialization', 'onSend']);
const FASTIFY_HOOKS_WITHOUT_REPLY = new Set(['onError', 'onResponse', 'onTimeout', 'onRequestAbort']);
const TYPED_REQUEST_PARAMETERS = new Set(['FastifyRequest', 'NextApiRequest']);
const HONO_CONTEXT_NAME = 'c';
const HONO_CONTEXT_MEMBERS = new Set(['req', 'json', 'text', 'html']);
const TRPC_RESOLVERS = new Set(['query', 'mutation', 'subscription']);
const TRPC_PROCEDURE_BASE = /procedure$/i;
// Reading these off a result takes one element or a count, so the full list never reaches the
// response.
const NARROWING_MEMBERS = new Set(['length', 'slice', 'splice', 'at', 'find', 'findIndex', 'some', 'every']);
// Scalar result metadata drivers return next to the rows (pg, mysql2, Sequelize's findAndCountAll).
const QUERY_METADATA_FIELDS = new Set([
  'rowCount',
  'affectedRows',
  'changedRows',
  'insertId',
  'command',
  'oid',
  'count',
  'fields',
]);
const SIZE_PRESERVING_METHODS = new Set(['map', 'filter', 'sort', 'toSorted', 'reverse', 'flatMap']);
const TRANSPARENT_KINDS = [
  'isParenthesizedExpression',
  'isAwaitExpression',
  'isAsExpression',
  'isNonNullExpression',
  'isSatisfiesExpression',
  'isObjectLiteralExpression',
  'isPropertyAssignment',
  'isShorthandPropertyAssignment',
  'isArrayLiteralExpression',
  'isSpreadElement',
  'isSpreadAssignment',
] as const satisfies readonly (keyof typeof ts)[];
function isFallbackOperator(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken ||
    kind === ts.SyntaxKind.AmpersandAmpersandToken
  );
}
const MAX_ALIAS_DEPTH = 3;

// Kinds that can be handlers: unlike signatures and function types, these can carry a body.
function isFunctionLikeDeclaration(node: Node): node is FunctionLikeDeclaration {
  return (
    ts.isFunctionDeclaration(node) ||
    ts.isMethodDeclaration(node) ||
    ts.isGetAccessorDeclaration(node) ||
    ts.isSetAccessorDeclaration(node) ||
    ts.isConstructorDeclaration(node) ||
    ts.isFunctionExpression(node) ||
    ts.isArrowFunction(node)
  );
}

const nestRouteImports = new WeakMap<SourceFile, { aliases: Set<string>; namespaces: Set<string> }>();

function nestBindings(file: SourceFile) {
  const cached = nestRouteImports.get(file);
  if (cached) return cached;
  const aliases = new Set<string>();
  const namespaces = new Set<string>();
  for (const statement of file.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteralLike(statement.moduleSpecifier)) continue;
    const module = statement.moduleSpecifier.text;
    if (module !== '@nestjs/common' && module !== '@nestjs/graphql') continue;
    const bindings = statement.importClause?.namedBindings;
    if (statement.importClause?.isTypeOnly || !bindings) continue;
    if (ts.isNamespaceImport(bindings)) {
      namespaces.add(bindings.name.text);
      continue;
    }
    for (const item of bindings.elements) {
      if (item.isTypeOnly) continue;
      if (ROUTE_DECORATORS.has((item.propertyName ?? item.name).text)) aliases.add(item.name.text);
    }
  }
  const result = { aliases, namespaces };
  nestRouteImports.set(file, result);
  return result;
}

function isRouteDecorator(modifier: Node): boolean {
  if (!ts.isDecorator(modifier) || !ts.isCallExpression(modifier.expression)) return false;
  const callee = modifier.expression.expression;
  if (ts.isIdentifier(callee) && ROUTE_DECORATORS.has(callee.text)) return true;
  // File-level classes can use renamed or namespaced Nest imports without the packages being installed.
  const declaration = modifier.parent.parent;
  if (!ts.isClassDeclaration(declaration) || !ts.isSourceFile(declaration.parent)) return false;
  const { aliases, namespaces } = nestBindings(declaration.parent);
  if (ts.isIdentifier(callee)) return aliases.has(callee.text);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    namespaces.has(callee.expression.text) &&
    ROUTE_DECORATORS.has(callee.name.text)
  );
}

function parameterName(parameter: ParameterDeclaration | undefined): string | undefined {
  return parameter && ts.isIdentifier(parameter.name) ? parameter.name.text : undefined;
}

function isExported(node: HasModifiers): boolean {
  return !!node.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword);
}

const importedModulesByFile = new WeakMap<SourceFile, string[]>();

function requiredModule(expression: Expression): string | undefined {
  if (!ts.isCallExpression(expression)) return undefined;
  const isRequire = ts.isIdentifier(expression.expression) && expression.expression.text === 'require';
  if (!isRequire) return requiredModule(expression.expression);
  const [specifier] = expression.arguments;
  return specifier && ts.isStringLiteralLike(specifier) ? specifier.text : undefined;
}

function requiredModules(variableStatement: VariableStatement): string[] {
  const modules: string[] = [];
  for (const declaration of variableStatement.declarationList.declarations) {
    const module = declaration.initializer && requiredModule(declaration.initializer);
    if (module) modules.push(module);
  }
  return modules;
}

// Top-level `import ... from 'x'` and `const x = require('x')`, which are visible without installed
// packages.
function importedModules(sourceFile: SourceFile): string[] {
  const cached = importedModulesByFile.get(sourceFile);
  if (cached) return cached;
  const modules: string[] = [];
  for (const statement of sourceFile.statements) {
    if (ts.isImportDeclaration(statement) && ts.isStringLiteralLike(statement.moduleSpecifier)) {
      modules.push(statement.moduleSpecifier.text);
    } else if (ts.isVariableStatement(statement)) {
      modules.push(...requiredModules(statement));
    }
  }
  importedModulesByFile.set(sourceFile, modules);
  return modules;
}

function importsModule(node: Node, modulePattern: RegExp): boolean {
  return importedModules(node.getSourceFile()).some((module) => modulePattern.test(module));
}

function directivePrologue(statements: NodeArray<Statement>): string[] {
  const directives: string[] = [];
  for (const statement of statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression)) break;
    directives.push(statement.expression.text);
  }
  return directives;
}

function isDefaultExported(node: FunctionLikeDeclaration): boolean {
  const modifiers = node.modifiers ?? [];
  const isDefaultModifier = modifiers.some((modifier) => modifier.kind === ts.SyntaxKind.DefaultKeyword);
  if (isExported(node) && isDefaultModifier) return true;
  if (ts.isExportAssignment(node.parent)) return true;
  const name = ts.isFunctionDeclaration(node) ? node.name : ts.isVariableDeclaration(node.parent) && node.parent.name;
  if (!name || !ts.isIdentifier(name)) return false;
  return node
    .getSourceFile()
    .statements.some(
      (statement: Statement) =>
        ts.isExportAssignment(statement) &&
        ts.isIdentifier(statement.expression) &&
        statement.expression.text === name.text,
    );
}

// The name `fn` is exported under: `export function GET() {}` or `export const GET = () => {}`.
function exportedName(fn: FunctionLikeDeclaration): string | undefined {
  if (ts.isFunctionDeclaration(fn)) return hasNamedExportModifier(fn) ? fn.name?.text : undefined;
  const declaration = fn.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return undefined;
  const statement = declaration.parent.parent;
  return ts.isVariableStatement(statement) && isExported(statement) ? declaration.name.text : undefined;
}

function isNextRouteHandler(node: FunctionLikeDeclaration): boolean {
  const exported = exportedName(node);
  return (
    NEXT_ROUTE_FILE.test(node.getSourceFile().fileName) && exported !== undefined && HTTP_VERB_EXPORTS.has(exported)
  );
}

function isPagesApiHandler(node: Node): boolean {
  return (
    isFunctionLikeDeclaration(node) &&
    NEXT_PAGES_API_FILE.test(node.getSourceFile().fileName) &&
    node.parameters.length > 0 &&
    isDefaultExported(node)
  );
}

// An exported async function of a file that starts with 'use server', or a function whose own body
// starts with it.
function isServerAction(node: Node): boolean {
  if (!isFunctionLikeDeclaration(node)) return false;
  if (node.body && ts.isBlock(node.body) && directivePrologue(node.body.statements).includes(USE_SERVER_DIRECTIVE))
    return true;
  if (!node.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)) return false;
  const fileIsServerOnly = directivePrologue(node.getSourceFile().statements).includes(USE_SERVER_DIRECTIVE);
  return fileIsServerOnly && (exportedName(node) !== undefined || isDefaultExported(node));
}

function routeCall(fn: FunctionLikeDeclaration): MethodCall | undefined {
  const call = fn.parent;
  if (!isMemberCall(call) || !call.arguments.some((argument) => argument === fn)) return undefined;
  return ROUTE_METHODS.has(call.expression.name.text) || call.expression.name.text === 'use' ? call : undefined;
}

function hasRoutePath(call: CallExpression, fn: FunctionLikeDeclaration): boolean {
  return call.arguments
    .slice(
      0,
      call.arguments.findIndex((argument) => argument === fn),
    )
    .some((argument) => ts.isStringLiteralLike(argument) && /^[/*]/.test(argument.text));
}

function usesHonoContext(fn: FunctionLikeDeclaration, contextName: string): boolean {
  let found = false;
  function visit(node: Node): void {
    if (found) return;
    if (
      ts.isPropertyAccessExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === contextName &&
      HONO_CONTEXT_MEMBERS.has(node.name.text)
    )
      found = true;
    else ts.forEachChild(node, visit);
  }
  if (fn.body) visit(fn.body);
  return found;
}

// `app.get('/x', (c) => ...)` and `app.use(async (c, next) => ...)` where the callback reads or
// answers through `c`.
function isHonoHandler(node: Node): boolean {
  if (!isFunctionLikeDeclaration(node)) return false;
  const call = routeCall(node);
  const contextName = parameterName(node.parameters[0]);
  if (!call || !contextName) return false;
  const isMiddleware = call.expression.name.text === 'use';
  if (!isMiddleware && !hasRoutePath(call, node)) return false;
  const looksLikeHono = importsModule(node, HONO_MODULE) || contextName === HONO_CONTEXT_NAME;
  return looksLikeHono && usesHonoContext(node, contextName);
}

function fastifyRouteOption(node: FunctionLikeDeclaration): string | undefined {
  let value: Node = ts.isMethodDeclaration(node) ? node : node.parent;
  const array = ts.isArrayLiteralExpression(value);
  if (array) value = value.parent;
  const property = value;
  if (!ts.isPropertyAssignment(property) && !ts.isMethodDeclaration(property)) return;
  if (!ts.isIdentifier(property.name) && !ts.isStringLiteralLike(property.name)) return;
  if (!FASTIFY_REQUEST_HOOKS.has(property.name.text) && (array || property.name.text !== 'handler')) return;
  const options = property.parent;
  const call = ts.isObjectLiteralExpression(options) && options.parent;
  if (!call || !isMemberCall(call)) return;
  if (!ROUTE_METHODS.has(call.expression.name.text)) return;
  const name = property.name.text;
  // New hook shapes need actual receiver evidence. The old route shapes keep their existing coverage.
  const fastify =
    array || !LEGACY_FASTIFY_OPTIONS.has(name)
      ? isProvenFastifyReceiver(call.expression.expression)
      : isFastifyReceiver(call);
  return fastify ? name : undefined;
}

function isFastifyReceiver(call: MethodCall): boolean {
  const receiver = call.expression.expression;
  return importsModule(call, FASTIFY_MODULE) || (ts.isIdentifier(receiver) && receiver.text === 'fastify');
}

function fastifyHook(node: FunctionLikeDeclaration): string | undefined {
  const call = node.parent;
  if (!isMemberCall(call) || call.expression.name.text !== 'addHook') return;
  const [name, callback] = call.arguments;
  return !!name &&
    ts.isStringLiteralLike(name) &&
    FASTIFY_REQUEST_HOOKS.has(name.text) &&
    callback === node &&
    isProvenFastifyReceiver(call.expression.expression)
    ? name.text
    : undefined;
}

function isFastifyHandler(node: Node): boolean {
  if (!isFunctionLikeDeclaration(node)) return false;
  if (fastifyRouteOption(node) || fastifyHook(node)) return true;
  const call = routeCall(node);
  if (!call || !node.parameters.length || call.expression.name.text === 'use') return false;
  return hasRoutePath(call, node) && isFastifyReceiver(call);
}

function isTrpcProcedureChain(receiver: Expression): boolean {
  for (let node: Expression = receiver; node;) {
    if (ts.isIdentifier(node)) return TRPC_PROCEDURE_BASE.test(node.text);
    if (ts.isPropertyAccessExpression(node)) {
      if (node.name.text === 'procedure') return true;
      node = node.expression;
    } else if (ts.isCallExpression(node)) {
      const [argument] = node.arguments;
      const isInput = ts.isPropertyAccessExpression(node.expression) && node.expression.name.text === 'input';
      if (isInput && argument && !ts.isStringLiteralLike(argument)) return true;
      node = node.expression;
    } else return false;
  }
  return false;
}

// `publicProcedure.input(schema).query(({ input, ctx }) => ...)`: the resolver answers a client
// request.
function isTrpcResolver(node: Node): boolean {
  const call = node.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== node || !ts.isPropertyAccessExpression(call.expression))
    return false;
  return TRPC_RESOLVERS.has(call.expression.name.text) && isTrpcProcedureChain(call.expression.expression);
}

function hasTypedRequestParameter(node: FunctionLikeDeclaration): boolean {
  const type = node.parameters[0]?.type;
  return (
    node.parameters.length > 1 &&
    !!type &&
    ts.isTypeReferenceNode(type) &&
    ts.isIdentifier(type.typeName) &&
    TYPED_REQUEST_PARAMETERS.has(type.typeName.text)
  );
}

function isFrameworkHandler(node: FunctionLikeDeclaration): boolean {
  return (
    isNextRouteHandler(node) ||
    isPagesApiHandler(node) ||
    isServerAction(node) ||
    isHonoHandler(node) ||
    isFastifyHandler(node) ||
    isTrpcResolver(node) ||
    hasTypedRequestParameter(node) ||
    frameworkHandlerKind(node) !== undefined
  );
}

const requestHandlerCache = new WeakMap<Node, boolean>();

function computeIsRequestHandler(node: FunctionLikeDeclaration): boolean {
  if (!node.body) return false;
  if (ts.isMethodDeclaration(node))
    return (
      node.modifiers?.some(isRouteDecorator) === true ||
      fastifyRouteOption(node) !== undefined ||
      frameworkHandlerKind(node) !== undefined
    );
  const [first, second] = node.parameters.map(parameterName);
  if (first && REQUEST_PARAMETER.test(first)) {
    if (second && RESPONSE_PARAMETER.test(second)) return true;
    if (
      ts.isFunctionDeclaration(node) &&
      hasNamedExportModifier(node) &&
      node.name !== undefined &&
      HTTP_VERB_EXPORTS.has(node.name.text)
    )
      return true;
  }
  return isFrameworkHandler(node);
}

function isRequestHandler(node: Node): node is RequestHandlerFunction {
  if (!isFunctionLikeDeclaration(node)) return false;
  const cached = requestHandlerCache.get(node);
  if (cached !== undefined) return cached;
  const result = computeIsRequestHandler(node);
  requestHandlerCache.set(node, result);
  return result;
}

function enclosingRequestHandler(node: Node): RequestHandlerFunction | undefined {
  return ts.findAncestor(node.parent, isRequestHandler);
}

function isResponseCall(call: CallExpression): boolean {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || !RESPONSE_METHODS.has(callee.name.text)) return false;
  let receiver = ts.skipOuterExpressions(callee.expression);
  while (ts.isCallExpression(receiver) && ts.isPropertyAccessExpression(receiver.expression)) {
    receiver = ts.skipOuterExpressions(receiver.expression.expression);
  }
  return ts.isIdentifier(receiver) && RESPONSE_RECEIVER.test(receiver.text);
}

function isExportHelperCall(call: CallExpression): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  return ts.isIdentifier(name) && EXPORT_HELPER_NAME.test(name.text);
}

function identifiersNamed(root: Node, name: string, declaration: Node): Identifier[] {
  const found: Identifier[] = [];
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node.text === name && node !== declaration) found.push(node);
    ts.forEachChild(node, visit);
  })(root);
  return found;
}

function passesResponseValue(parent: Node, value: Node): boolean {
  if (TRANSPARENT_KINDS.some((kind) => ts[kind](parent))) return true;
  if (ts.isConditionalExpression(parent)) return parent.condition !== value;
  return ts.isBinaryExpression(parent) && (parent.left === value || isFallbackOperator(parent.operatorToken.kind));
}

function returnsFromHandler(parent: Node, value: Node, handler: RequestHandlerFunction): boolean {
  if (ts.isReturnStatement(parent)) return ts.findAncestor(parent, ts.isFunctionLike) === handler;
  return ts.isArrowFunction(parent) && parent.body === value && parent === handler;
}

function reachesResponse(value: Node, handler: RequestHandlerFunction): boolean {
  const fastify = fastifyRouteOption(handler) ?? fastifyHook(handler);
  if (fastify && FASTIFY_HOOKS_WITHOUT_REPLY.has(fastify)) return false;
  // Ordinary hooks continue the lifecycle on return. Only payload hooks forward a returned value.
  // Koa ignores what a middleware returns: it answers with `ctx.body`.
  const sendsReturnValue =
    (!fastify || fastify === 'handler' || FASTIFY_RESPONSE_TRANSFORMS.has(fastify)) &&
    frameworkHandlerKind(handler) !== 'koa';
  return followsResponse(value, handler, sendsReturnValue, 0);
}

function responseCallUse(
  call: CallExpression,
  value: Node,
  handler: RequestHandlerFunction,
): 'wrapped' | 'sent' | undefined {
  if (isFrameworkResponseCall(call)) {
    return call.arguments[0] === value ? 'wrapped' : undefined;
  }
  // A sender that runs inside a closure the handler never invokes does not send this value.
  const direct = ts.findAncestor(call, ts.isFunctionLike) === handler;
  if (isH3SendCall(call, value)) return direct ? 'sent' : undefined;
  const hasValue = call.arguments.some((argument) => argument === value);
  if (hasValue && (isResponseCall(call) || (direct && isAdonisResponseCall(call, handler)) || isExportHelperCall(call)))
    return 'sent';
}

// True when `value` is returned from `handler` or passed to a response call, possibly after being
// wrapped in an object or array, mapped, or stored in a local that is then returned. Stops at
// nested callbacks.
function followsResponse(
  value: Node,
  handler: RequestHandlerFunction,
  sendsReturnValue: boolean,
  depth: number,
): boolean {
  let next = value;
  while (next.parent) {
    const current = next;
    const parent = current.parent;
    next = parent;
    if (returnsFromHandler(parent, current, handler)) return sendsReturnValue;
    if (ts.isFunctionLike(parent)) return false;
    if (ts.isBinaryExpression(parent) && isKoaBodyWrite(parent, current, handler)) return true;
    if (passesResponseValue(parent, current)) continue;
    if (ts.isCallExpression(parent)) {
      const response = responseCallUse(parent, current, handler);
      if (response === 'wrapped') continue;
      return response === 'sent';
    }
    if (ts.isPropertyAccessExpression(parent) && parent.expression === current) {
      const call = parent.parent;
      const isMethodCall = ts.isCallExpression(call) && call.expression === parent;
      if (isMethodCall && SIZE_PRESERVING_METHODS.has(parent.name.text)) {
        next = call;
        continue;
      }
      if (isMethodCall || NARROWING_MEMBERS.has(parent.name.text)) return false;
      continue;
    }
    if (ts.isVariableDeclaration(parent) && parent.initializer === current) {
      return (
        depth < MAX_ALIAS_DEPTH &&
        boundAliases(parent.name).some((alias) => usesReachResponse(alias, handler, sendsReturnValue, depth))
      );
    }
    return false;
  }
  return false;
}

// The locals that carry the value on: the name itself, or the fields of `const { rows } = result`
// as `result.rows` would. Array patterns pick single elements and metadata fields are scalars, so they
// narrow the value.
function boundAliases(name: BindingName): Identifier[] {
  if (ts.isIdentifier(name)) return [name];
  if (!ts.isObjectBindingPattern(name)) return [];
  return name.elements.flatMap((element) => {
    const property = element.propertyName ?? element.name;
    if (!ts.isIdentifier(element.name) || !ts.isIdentifier(property)) return [];
    if (NARROWING_MEMBERS.has(property.text) || QUERY_METADATA_FIELDS.has(property.text)) return [];
    return [element.name];
  });
}

// A same-named local in a nested scope, a binding in another branch, or an object key names
// something other than the alias.
function namesBinding(use: Identifier, scope: Node): boolean {
  const parent = use.parent;
  if (ts.isPropertyAssignment(parent) && parent.name === use) return false;
  return bindingScopeOf(use) === scope;
}

function usesReachResponse(
  declaredName: Identifier,
  handler: RequestHandlerFunction,
  sendsReturnValue: boolean,
  depth: number,
): boolean {
  const scope = bindingScopeOf(declaredName);
  if (!scope) return false;
  return identifiersNamed(handler.body, declaredName.text, declaredName).some(
    (use) => namesBinding(use, scope) && followsResponse(use, handler, sendsReturnValue, depth + 1),
  );
}

const USER_SCOPED_FIELDS = new Set([
  'userId',
  'UserId',
  'user_id',
  'email',
  'ownerId',
  'owner_id',
  'accountId',
  'memberId',
]);
const USER_SCOPED_REASON =
  'The query is scoped to a single user or owner; verify the per-user list cannot grow unbounded.';

function isUserScopedQuery(call: CallExpression): boolean {
  const options = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  const where = options.properties.find(
    (p): p is PropertyAssignment => ts.isPropertyAssignment(p) && ts.isIdentifier(p.name) && p.name.text === 'where',
  );
  const whereLiteral = where && ts.skipOuterExpressions(where.initializer);
  if (!whereLiteral || !ts.isObjectLiteralExpression(whereLiteral)) return false;
  return whereLiteral.properties.some((property) => {
    const name =
      (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
      ts.isIdentifier(property.name)
        ? property.name.text
        : undefined;
    return !!name && USER_SCOPED_FIELDS.has(name);
  });
}

export {
  isFunctionLikeDeclaration,
  enclosingRequestHandler,
  reachesResponse,
  identifiersNamed,
  isRequestHandler,
  parameterName,
  isHonoHandler,
  isNextRouteHandler,
  isFastifyHandler,
  isPagesApiHandler,
  isServerAction,
  isUserScopedQuery,
  USER_SCOPED_REASON,
};
