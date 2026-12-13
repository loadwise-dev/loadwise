// ssrf-request-url: an outgoing HTTP request whose host a caller chooses.
import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  referencesOf,
  outermostExpression,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { bodyOf } from '../declarations.js';
import { importedFrom } from '../bindings.js';
import {
  strip,
  propertyValue,
  hopReason,
  isAllowedHost,
  isAllowedOriginPrefix,
  isHostHeader,
  scopeOf,
} from './shared.js';
import { isParsedHostAllowlisted } from './parsed-host-guard.js';
import { hasFixedRewrittenOrigin } from './rewritten-origin.js';
import { isReassigned } from '../taint/guards.js';
import type {
  Block,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type { SecurityRuleContext, UrlControl } from '../../shared/types.js';
import { isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';

/** How a client's calls take a URL: see `clients`. */
type ClientStyle = 'url' | 'method-url' | 'options';

/** A call to a known HTTP client; `method` is undefined when the client itself is called. */
interface ClientCall {
  module: string;
  method: string | undefined;
}

/**
 * A URL-bearing expression of a client call; `hostOnly` marks an options object's `host` and
 * `hostname`.
 */
interface UrlArgument {
  expression: Expression;
  hostOnly: boolean;
  /** `baseURL` is ignored by the client when the request URL is absolute. */
  overridable?: boolean;
}

const ruleId = 'ssrf-request-url';
const message = (label: string) =>
  `The request URL host comes from \`${label}\`, so a caller can make this server reach internal addresses. Parse it with \`new URL()\` and allow only known hosts, or build the URL from a fixed origin.`;
const hostHeaderReason =
  'The host comes from the Host header; a reverse proxy that accepts only known hosts makes this unreachable.';

const verbMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'head', 'options', 'request', 'stream']);
const clientPropertyMethods = new Set([...verbMethods, 'fetch', 'default']);
// Module -> how its calls take a URL: 'url' (first argument, a URL or a config object),
// 'method-url' (the method name first, as `needle('get', url)`), or 'options' (a URL or an
// http.request options object).
const clients: Record<string, ClientStyle> = {
  axios: 'url',
  got: 'url',
  ky: 'url',
  'node-fetch': 'url',
  'cross-fetch': 'url',
  'isomorphic-fetch': 'url',
  undici: 'url',
  superagent: 'url',
  needle: 'method-url',
  http: 'options',
  https: 'options',
  '@nestjs/axios': 'url',
  request: 'url',
  'request-promise': 'url',
  'request-promise-native': 'url',
  'postman-request': 'url',
};
// The `request` family also takes the URL as an options object's `uri`.
const requestModules = new Set(['request', 'request-promise', 'request-promise-native', 'postman-request']);
const fetchModules = new Set(['node-fetch', 'cross-fetch', 'isomorphic-fetch', 'undici']);
const nodeAgentModules = new Set(['node-fetch', 'cross-fetch', 'isomorphic-fetch', 'needle']);
// Agents from these packages refuse private and loopback addresses.
const filterModules = new Set(['ssrf-req-filter', 'request-filtering-agent']);

type Transport = 'http' | 'https';
const allTransports: readonly Transport[] = ['http', 'https'];

// `const api = axios.create(...)`, so `api.get(url)` is recognised without installed types.
function createdClient(receiver: Expression, context: SecurityRuleContext): string | undefined {
  const node = strip(receiver);
  if (!ts.isIdentifier(node)) return;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  const initializer = declaration && ts.isVariableDeclaration(declaration) ? strip(declaration.initializer) : undefined;
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const callee = strip(initializer.expression);
  if (!ts.isPropertyAccessExpression(callee) || !['create', 'extend'].includes(callee.name.text)) return;
  const root = strip(callee.expression);
  const binding = ts.isIdentifier(root) ? importedFrom(root, context.checker) : undefined;
  return binding && clients[binding.module] === 'url' ? binding.module : undefined;
}

// { module, method } for a call to a known HTTP client, or undefined.
function clientCall(call: CallExpression, context: SecurityRuleContext): ClientCall | undefined {
  if (!call.arguments.length) return;
  const callee = strip(call.expression);
  if (ts.isIdentifier(callee) && callee.text === 'fetch' && isGlobalIdentifier(callee, context.checker))
    return { module: 'fetch', method: undefined };
  if (ts.isPropertyAccessExpression(callee)) {
    if (!clientPropertyMethods.has(callee.name.text)) return;
    const created = createdClient(callee.expression, context);
    if (created) return { module: created, method: callee.name.text };
  }
  const library = context.libraryCall(call);
  if (!library || library.module === undefined || !Object.hasOwn(clients, library.module)) return;
  // A namespace call (`https.get`) names the export; a default or instance call names the method. A
  // whole required module (`const got = require('got'); got(url)`) is the client itself.
  const calledItself = library.exported === 'default' || library.exported === '*';
  const method = library.method ?? (calledItself ? undefined : library.exported);
  return { module: library.module, method };
}

// The options object a call passes inline, or through a const initialized with an object literal
// that no code changes or hands elsewhere. A named object with a property write, spread, accessor
// or computed key can take its URL from elsewhere, so the caller keeps it whole.
function urlOptions(argument: Expression, context: SecurityRuleContext): ObjectLiteralExpression | undefined {
  const value = strip(argument);
  if (ts.isObjectLiteralExpression(value)) return value.properties.every(isPlainField) ? value : undefined;
  if (!ts.isIdentifier(value)) return;
  const symbol = context.checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  const initializer = constInitializer(value, context.checker);
  if (!symbol || !declaration || !initializer || !ts.isObjectLiteralExpression(initializer)) return;
  if (isReassigned(scopeOf(declaration), symbol, context.checker, true)) return;
  const named = optionsObject(argument, context);
  return named?.properties.every(isPlainField) ? named : undefined;
}

function isPlainField(property: Node) {
  return (
    (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
    !ts.isComputedPropertyName(property.name)
  );
}

// Whole-object taint does not include property writes through a second name. Follow aliases and
// direct parameter assignments, retaining the caller's expression as the taint source.
function optionWrites(argument: Expression, context: SecurityRuleContext): UrlArgument[] {
  const value = strip(argument);
  if (!ts.isIdentifier(value)) return [];
  const declaration = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    !declaration.initializer ||
    !ts.isObjectLiteralExpression(strip(declaration.initializer))
  )
    return [];
  const writes: UrlArgument[] = [];
  const scope = scopeOf(declaration);
  const aliases = new Set([declaration.name]);
  for (const alias of aliases) {
    for (const reference of referencesOf(alias, scope, context.checker)) {
      if (reference.pos >= value.pos) continue;
      const use = outermostExpression(reference);
      const parent = use.parent;
      if (ts.isVariableDeclaration(parent) && parent.initializer === use && ts.isIdentifier(parent.name))
        aliases.add(parent.name);
      const write = assignedOption(use);
      if (write) writes.push(write);
      if (ts.isCallExpression(parent) && parent.expression !== use && !clientCall(parent, context)) {
        writes.push(...helperWrites(parent, use, context));
      }
    }
  }
  return writes;
}

const addressFields = new Set(['url', 'uri', 'baseURL', 'prefixUrl', 'origin', 'host', 'hostname']);

function assignedOption(receiver: Expression): UrlArgument | undefined {
  const access = receiver.parent;
  if (
    (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
    access.expression !== receiver
  )
    return;
  const name = staticMemberName(access);
  const assignment = access.parent;
  if (
    !name ||
    !addressFields.has(name) ||
    !ts.isBinaryExpression(assignment) ||
    assignment.left !== access ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken
  )
    return;
  return { expression: assignment.right, hostOnly: name === 'hostname' || name === 'host' };
}

function helperWrites(call: CallExpression, options: Expression, context: SecurityRuleContext): UrlArgument[] {
  const declaration = context.checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration)) return [];
  const parameter = declaration.parameters[call.arguments.indexOf(options)]?.name;
  const body = bodyOf(declaration);
  if (!body || !parameter || !ts.isIdentifier(parameter)) return [];
  return referencesOf(parameter, body, context.checker).flatMap((reference) => {
    const write = assignedOption(outermostExpression(reference));
    if (!write) return [];
    const source = strip(write.expression);
    if (!ts.isIdentifier(source)) return [write];
    const sourceDeclaration = context.checker.getSymbolAtLocation(source)?.valueDeclaration;
    const index = declaration.parameters.findIndex((entry) => entry === sourceDeclaration);
    return [{ ...write, expression: call.arguments[index] ?? source }];
  });
}

// The URL-bearing expressions of a client call: [{ expression, hostOnly }].
function urlArguments(call: CallExpression, client: ClientCall, context: SecurityRuleContext): UrlArgument[] {
  const { module, method } = client;
  const style = module === 'fetch' ? 'url' : clients[module];
  if (fetchModules.has(module) && method && !['fetch', 'request', 'stream'].includes(method)) return [];
  if (style !== 'options' && method && !verbMethods.has(method)) return [];
  if (style === 'options' && (method === undefined || !['get', 'request'].includes(method))) return [];
  const methodFirst = style === 'method-url' && (!method || method === 'request');
  const first = call.arguments[methodFirst ? 1 : 0];
  if (!first) return [];
  const options = urlOptions(first, context);
  if (!options) return [{ expression: first, hostOnly: false }, ...optionWrites(first, context)];
  const urlNames = requestModules.has(module) ? ['url', 'uri'] : ['url', 'baseURL', 'prefixUrl', 'origin'];
  const found: UrlArgument[] = [];
  for (const name of urlNames) {
    const value = effectiveOption(options, name, context);
    if (value) found.push({ expression: value, hostOnly: false, overridable: name === 'baseURL' });
  }
  for (const name of ['hostname', 'host']) {
    const value = effectiveOption(options, name, context);
    if (value) found.push({ expression: value, hostOnly: true });
  }
  return found;
}

// Options the filtering-agent proof reads, including got's `agent: { http, https }` object. A write
// to another field, such as `headers` or `timeout`, cannot replace the agent.
const transportOptionNames = new Set(['agent', 'httpAgent', 'httpsAgent', 'dispatcher', 'http', 'https']);

function writesTransportOption(access: PropertyAccessExpression | ElementAccessExpression): boolean {
  if (ts.isPropertyAccessExpression(access)) return transportOptionNames.has(access.name.text);
  const key = unwrapExpression(access.argumentExpression);
  // A computed key can name any field.
  return !key || !ts.isStringLiteralLike(key) || transportOptionNames.has(key.text);
}

function isMutatedPropertyAccess(access: Node): boolean {
  const parent = access.parent;
  if (ts.isDeleteExpression(parent)) return true;
  if (
    (ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent)) &&
    (parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken)
  )
    return true;
  return (
    ts.isBinaryExpression(parent) &&
    parent.left === access &&
    parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

// Calls that read an options object without keeping or changing it.
const readOnlyCallees = new Set([
  'JSON.stringify',
  'Object.keys',
  'Object.values',
  'Object.entries',
  'structuredClone',
]);
const mutatingCallees = new Set(['Object.assign', 'Object.defineProperty', 'Object.defineProperties']);

// A reference to an options object that can change it or let another name reach it.
interface OptionsHazard {
  node: Node;
  inNestedFunction: boolean;
}

const hazardsByDeclaration = new WeakMap<VariableDeclaration, OptionsHazard[]>();

function isWrapperNode(node: Node): boolean {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isTypeAssertionExpression(node)
  );
}

function isHazardousReference(reference: Identifier, context: SecurityRuleContext): boolean {
  let child: Node = reference;
  while (isWrapperNode(child.parent)) child = child.parent;
  const parent = child.parent;
  if ((ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === child)
    return isMutatedPropertyAccess(parent) && writesTransportOption(parent);
  if (ts.isCallExpression(parent) || ts.isNewExpression(parent)) {
    if (!parent.arguments?.some((argument) => argument === child)) return false;
    if (ts.isNewExpression(parent)) return true;
    const calleeText = parent.expression.getText();
    if (mutatingCallees.has(calleeText)) return parent.arguments[0] === child;
    if (readOnlyCallees.has(calleeText) || calleeText.startsWith('console.')) return false;
    return !clientCall(parent, context);
  }
  if (ts.isVariableDeclaration(parent)) return parent.initializer === child && ts.isIdentifier(parent.name);
  if (ts.isBinaryExpression(parent))
    return (
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    );
  return (
    ts.isShorthandPropertyAssignment(parent) ||
    ts.isPropertyAssignment(parent) ||
    ts.isReturnStatement(parent) ||
    ts.isArrayLiteralExpression(parent) ||
    ts.isArrowFunction(parent) ||
    ts.isExportAssignment(parent) ||
    ts.isYieldExpression(parent)
  );
}

// Every hazardous reference to the options object, found once per declaration.
function optionsHazards(
  declaration: VariableDeclaration,
  symbol: NonNullable<ReturnType<SecurityRuleContext['checker']['getSymbolAtLocation']>>,
  context: SecurityRuleContext,
): OptionsHazard[] {
  const cached = hazardsByDeclaration.get(declaration);
  if (cached) return cached;
  const declarationScope = scopeOf(declaration);
  const hazards: OptionsHazard[] = [];
  const referencesOptions = (identifier: Identifier) => {
    const parent = identifier.parent;
    // `typeof options` names the variable in a type; it reads no runtime value.
    if (ts.isTypeQueryNode(parent)) return false;
    const referenced =
      ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
        ? context.checker.getShorthandAssignmentValueSymbol(parent)
        : context.checker.getSymbolAtLocation(identifier);
    return referenced === symbol;
  };
  (function visit(node: Node) {
    if (
      ts.isIdentifier(node) &&
      node !== declaration.name &&
      referencesOptions(node) &&
      isHazardousReference(node, context)
    )
      hazards.push({ node, inNestedFunction: scopeOf(node) !== declarationScope });
    ts.forEachChild(node, visit);
  })(declarationScope);
  hazardsByDeclaration.set(declaration, hazards);
  return hazards;
}

// The loops around `use` inside its function: a later statement in a loop runs before the next pass.
function enclosingLoops(use: Node): Node[] {
  const loops: Node[] = [];
  for (let node = use.parent; node && !ts.isFunctionLike(node); node = node.parent)
    if (ts.isIterationStatement(node, false)) loops.push(node);
  return loops;
}

// True when the options object may change, or be reached through another name, before `use` reads it.
function optionsMutatedOrEscaped(
  use: Identifier,
  declaration: VariableDeclaration,
  context: SecurityRuleContext,
): boolean {
  const symbol = context.checker.getSymbolAtLocation(declaration.name);
  if (!symbol) return true;
  if (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) return true;
  const hazards = optionsHazards(declaration, symbol, context);
  if (!hazards.length) return false;
  if (scopeOf(declaration) !== scopeOf(use)) return true;
  const useStart = use.getStart();
  // A loop body that also declares the options builds a fresh object each pass; a `for` initializer runs once, so that loop carries it.
  const loops = enclosingLoops(use).filter(
    (loop) =>
      declaration.getStart() < loop.getStart() ||
      declaration.getEnd() > loop.getEnd() ||
      (ts.isForStatement(loop) && loop.initializer === declaration.parent),
  );
  return hazards.some(
    ({ node, inNestedFunction }) =>
      inNestedFunction ||
      node.getStart() < useStart ||
      loops.some((loop) => node.getStart() >= loop.getStart() && node.getEnd() <= loop.getEnd()),
  );
}

function optionsObject(expression: Expression, context: SecurityRuleContext): ObjectLiteralExpression | undefined {
  let current = unwrapExpression(expression);
  for (let depth = 0; depth < 4 && ts.isIdentifier(current); depth++) {
    const declaration = context.checker.getSymbolAtLocation(current)?.valueDeclaration;
    if (declaration && ts.isVariableDeclaration(declaration) && optionsMutatedOrEscaped(current, declaration, context))
      return;
    const initializer = constInitializer(current, context.checker);
    if (!initializer) return;
    current = initializer;
  }
  return ts.isObjectLiteralExpression(current) ? current : undefined;
}

function effectiveOption(
  options: ObjectLiteralExpression,
  name: string,
  context: SecurityRuleContext,
): Expression | undefined {
  const property = effectiveProperty(options, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) {
    return constInitializer(property.name, context.checker) ?? property.name;
  }
}

function protocolFromPrefix(text: string): Transport | undefined {
  if (/^https:\/\//i.test(text)) return 'https';
  if (/^http:\/\//i.test(text)) return 'http';
}

function possibleTransports(expression: Expression, context: SecurityRuleContext, depth = 0): Set<Transport> {
  if (depth >= 4) return new Set(allTransports);
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, context.checker);
    return initializer ? possibleTransports(initializer, context, depth + 1) : new Set(allTransports);
  }
  if (ts.isStringLiteralLike(value)) {
    const fixed = protocolFromPrefix(value.text);
    return fixed ? new Set([fixed]) : new Set(allTransports);
  }
  if (ts.isTemplateExpression(value)) {
    const fixed = protocolFromPrefix(value.head.text);
    return fixed ? new Set([fixed]) : new Set(allTransports);
  }
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = possibleTransports(value.left, context, depth + 1);
    if (left.size === 1) return left;
  }
  if (ts.isNewExpression(value) && (value.arguments?.length === 1 || value.arguments?.length === 2)) {
    return possibleTransports(value.arguments[0], context, depth + 1);
  }
  return new Set(allTransports);
}

function requiredTransports(
  candidates: readonly UrlArgument[],
  client: ClientCall,
  context: SecurityRuleContext,
): Set<Transport> {
  if (client.module === 'http') return new Set(['http']);
  if (client.module === 'https') return new Set(['https']);
  const required = new Set<Transport>();
  const hasAbsoluteUrl = candidates.some(
    (candidate) => !candidate.overridable && possibleTransports(candidate.expression, context).size === 1,
  );
  for (const candidate of candidates) {
    if (candidate.overridable && hasAbsoluteUrl) continue;
    for (const transport of possibleTransports(candidate.expression, context)) required.add(transport);
  }
  return required;
}

function singleReturnExpression(body: Block): Expression | undefined {
  const [statement] = body.statements;
  if (body.statements.length !== 1 || !ts.isReturnStatement(statement)) return;
  return statement.expression;
}

function filteringFactoryTransports(
  value: CallExpression | NewExpression,
  context: SecurityRuleContext,
): Set<Transport> | undefined {
  let root = unwrapExpression(value.expression);
  const memberName = ts.isPropertyAccessExpression(root) ? root.name.text : undefined;
  while (root && (ts.isCallExpression(root) || ts.isNewExpression(root) || ts.isPropertyAccessExpression(root)))
    root = unwrapExpression(root.expression);
  const binding = root && ts.isIdentifier(root) && importedFrom(root, context.checker);
  if (!binding || !filterModules.has(binding.module)) return;
  const exported = memberName ?? binding.exported;
  if (binding.module === 'request-filtering-agent') {
    if (exported === 'RequestFilteringHttpAgent') return new Set(['http']);
    if (exported === 'RequestFilteringHttpsAgent') return new Set(['https']);
  }
  return new Set(allTransports);
}

function filteringSingletonTransports(
  value: PropertyAccessExpression,
  context: SecurityRuleContext,
): Set<Transport> | undefined {
  const root = unwrapExpression(value.expression);
  const binding = ts.isIdentifier(root) && importedFrom(root, context.checker);
  if (!binding || !filterModules.has(binding.module)) return;
  if (binding.module === 'request-filtering-agent') {
    if (value.name.text === 'globalHttpAgent') return new Set(['http']);
    if (value.name.text === 'globalHttpsAgent') return new Set(['https']);
  }
  return new Set(allTransports);
}

function filteringAgentTransports(
  expression: Expression,
  context: SecurityRuleContext,
  depth = 0,
): Set<Transport> | undefined {
  if (depth >= 4) return;
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const binding = importedFrom(value, context.checker);
    if (binding && filterModules.has(binding.module)) return new Set(allTransports);
    const initializer = constInitializer(value, context.checker);
    return initializer ? filteringAgentTransports(initializer, context, depth + 1) : undefined;
  }
  if (ts.isArrowFunction(value) && !ts.isBlock(value.body))
    return filteringAgentTransports(value.body, context, depth + 1);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) {
    const returned = ts.isBlock(value.body) ? singleReturnExpression(value.body) : undefined;
    return returned && filteringAgentTransports(returned, context, depth + 1);
  }
  if (ts.isPropertyAccessExpression(value)) return filteringSingletonTransports(value, context);
  if (ts.isCallExpression(value) || ts.isNewExpression(value)) return filteringFactoryTransports(value, context);
}

function addOptionTransports(
  target: Set<Transport>,
  expr: Expression | undefined,
  restrictTo: Transport | undefined,
  context: SecurityRuleContext,
): void {
  const transports = expr ? filteringAgentTransports(expr, context) : undefined;
  if (!transports) return;
  for (const transport of transports) {
    if (!restrictTo || transport === restrictTo) target.add(transport);
  }
}

function coveredTransports(call: CallExpression, client: ClientCall, context: SecurityRuleContext): Set<Transport> {
  const covered = new Set<Transport>();
  for (const argument of call.arguments) {
    const options = optionsObject(argument, context);
    if (!options) continue;
    if (client.module === 'axios' || client.module === '@nestjs/axios') {
      addOptionTransports(covered, effectiveOption(options, 'httpAgent', context), 'http', context);
      addOptionTransports(covered, effectiveOption(options, 'httpsAgent', context), 'https', context);
    } else if (client.module === 'http') {
      addOptionTransports(covered, effectiveOption(options, 'agent', context), 'http', context);
    } else if (client.module === 'https') {
      addOptionTransports(covered, effectiveOption(options, 'agent', context), 'https', context);
    } else if (client.module === 'got') {
      const agent = effectiveOption(options, 'agent', context);
      const agentOptions = agent && optionsObject(agent, context);
      if (agentOptions) {
        addOptionTransports(covered, effectiveOption(agentOptions, 'http', context), 'http', context);
        addOptionTransports(covered, effectiveOption(agentOptions, 'https', context), 'https', context);
      }
    } else if (requestModules.has(client.module)) {
      // Redirects and environment proxies can switch to a different transport.
      if (
        effectiveOption(options, 'followRedirect', context)?.kind !== ts.SyntaxKind.FalseKeyword ||
        effectiveOption(options, 'proxy', context)?.kind !== ts.SyntaxKind.NullKeyword
      )
        continue;
      addOptionTransports(covered, effectiveOption(options, 'agent', context), undefined, context);
    } else if (nodeAgentModules.has(client.module)) {
      addOptionTransports(covered, effectiveOption(options, 'agent', context), undefined, context);
    }
  }
  return covered;
}

function hasFilteringAgent(
  call: CallExpression,
  candidates: readonly UrlArgument[],
  client: ClientCall,
  context: SecurityRuleContext,
): boolean {
  const required = requiredTransports(candidates, client, context);
  if (!required.size) return false;
  const covered = coveredTransports(call, client, context);
  return [...required].every((transport) => covered.has(transport));
}

function checkRequestUrl(call: CallExpression, context: SecurityRuleContext) {
  const client = clientCall(call, context);
  if (!client) return;
  const candidates = urlArguments(call, client, context);
  if (!candidates.length || hasFilteringAgent(call, candidates, client, context)) return;
  for (const { expression, hostOnly } of candidates) {
    const control = hostOnly ? hostControl(expression, context) : context.taint.urlControl(expression);
    if (!control || (control.part === 'path' && !control.rawPathname)) continue;
    if (!hostOnly && isAllowedOriginPrefix(call, expression, context.checker)) continue;
    if (isAllowedHost(call, expression, context, hostOnly)) continue;
    if (!hostOnly && isParsedHostAllowlisted(call, optionsUrl(expression, context), context.checker)) continue;
    if (!hostOnly && hasFixedRewrittenOrigin(call, optionsUrl(expression, context), context)) continue;
    const { trace } = control;
    const reason =
      (control.part === 'path' ? 'The host is fixed; only the URL path is derived from input.' : undefined) ??
      hopReason(trace) ??
      (isHostHeader(trace) ? hostHeaderReason : undefined);
    context.report(call, ruleId, message(trace.label), reason, { taint: trace });
    return;
  }
}

// The `url` of a named options object (`axios.request(options)`) when no other field picks the host.
function optionsUrl(expression: Expression, context: SecurityRuleContext): Expression {
  const options = ts.isIdentifier(unwrapExpression(expression)) && optionsObject(expression, context);
  if (!options || ['baseURL', 'prefixUrl', 'origin', 'hostname', 'host'].some((name) => propertyValue(options, name)))
    return expression;
  return effectiveOption(options, 'url', context) ?? expression;
}

function hostControl(expression: Expression, context: SecurityRuleContext): UrlControl | undefined {
  const trace = context.taint.trace(expression, 'url');
  return trace && { part: 'host', trace };
}

export { checkRequestUrl };
