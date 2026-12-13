// http-call-without-timeout for the clients beside global fetch and axios: got, undici, node-fetch,
// superagent and Node's http/https. `describeCall` stays fetch/axios only because
// sequential-http-in-loop and retry-without-backoff read its answer as "fetch or axios".
import { ts } from '../../shared/analysis/compiler.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import {
  isEffectivelySet,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { moduleName } from '../../security/bindings.js';
import { bindingUses } from './http-options-writes.js';
import {
  contextualReason,
  isClientFile,
  isRacedAgainstTimer,
  isUrlSyntax,
  unchangedOptionsLiteral,
} from './http-timeouts.js';
import type { CallExpression, Expression, Identifier, Node, SourceFile, Statement } from 'typescript';
import type { CheckerAdapter, ModuleBinding, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';
import type { HttpCallDescription } from '../types/http-call.js';

type BindingResolver = (identifier: Identifier) => ModuleBinding | undefined;

const rule = 'http-call-without-timeout';
// `import got from 'got'`, `import { got } from 'got'` (v12+) and `require('got')`.
const gotExports = new Set(['default', 'got', '*']);
const gotMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'head']);
const moduleObjectExports = new Set(['default', '*']);
const undiciCalls = new Set(['fetch', 'request']);
const superagentMethods = new Set(['get', 'post', 'put', 'patch', 'del', 'delete', 'head', 'options']);
// superagent sends the request when one of these consumes the chain.
const superagentConsumers = new Set(['then', 'catch', 'end']);
const nodeHttpModules = new Set(['http', 'https']);
const nodeHttpCalls = new Set(['request', 'get']);
const listenerMethods = new Set(['on', 'once']);
// Node's `timeout` option and `'timeout'` event only notify; the request waits until it is destroyed.
const emitOnlyLimit = 'timeout';
const abortMethods = new Set(['destroy', 'abort']);
// Neither library takes a positional options object; the limit is chained or set on the request.
const noOptionsIndex = -1;
// `setGlobalDispatcher(new Agent({ headersTimeout }))` limits every undici call in the process.
const globalDispatcherCall = /\bsetGlobalDispatcher\s*\(/;
const globalDispatcherSetter = 'setGlobalDispatcher';
const globalDispatcherByProgram = new WeakMap<ProgramAdapter, boolean>();

function gotCall(call: CallExpression, receiver: Identifier, isMethod: boolean): HttpCallDescription {
  // `got(options)` carries the URL inside its options; `got(url, options)` and the methods do not.
  const [first, second] = call.arguments;
  const isConfig = !isMethod && !second && !!first && ts.isObjectLiteralExpression(unwrapExpression(first));
  return {
    library: 'got',
    receiver,
    optionsIndex: isConfig ? 0 : 1,
    limitKeys: ['timeout', 'signal'],
    limitProperty: 'timeout',
  };
}

function undiciCall(receiver: Identifier, name: string): HttpCallDescription {
  const ownLimits = name === 'request' ? ['headersTimeout', 'bodyTimeout'] : [];
  return {
    library: 'undici',
    receiver,
    optionsIndex: 1,
    // A custom dispatcher may carry its own timeouts.
    limitKeys: ['signal', 'dispatcher', ...ownLimits],
    limitProperty: 'signal',
  };
}

function describeFunction(
  call: CallExpression,
  receiver: Identifier,
  binding: ModuleBinding,
): HttpCallDescription | undefined {
  const { module, exported = '' } = binding;
  if (module === 'got' && gotExports.has(exported)) return gotCall(call, receiver, false);
  if (module === 'undici' && undiciCalls.has(exported)) return undiciCall(receiver, exported);
  if (module === 'node-fetch' && moduleObjectExports.has(exported)) {
    // node-fetch v2 also reads its own `timeout` option.
    return {
      library: 'node-fetch',
      receiver,
      optionsIndex: 1,
      limitKeys: ['signal', 'timeout'],
      limitProperty: 'signal',
    };
  }
  if (nodeHttpModules.has(module) && nodeHttpCalls.has(exported)) return nodeHttpCall(receiver);
}

function describeMethod(
  call: CallExpression,
  receiver: Identifier,
  binding: ModuleBinding,
  method: string,
): HttpCallDescription | undefined {
  const { module, exported = '' } = binding;
  if (module === 'got' && gotExports.has(exported) && gotMethods.has(method)) return gotCall(call, receiver, true);
  if (!moduleObjectExports.has(exported)) return;
  if (module === 'undici' && undiciCalls.has(method)) return undiciCall(receiver, method);
  if (module === 'superagent' && superagentMethods.has(method)) {
    return {
      library: 'superagent',
      receiver,
      optionsIndex: noOptionsIndex,
      limitKeys: ['timeout'],
      limitProperty: 'timeout',
    };
  }
  if (nodeHttpModules.has(module) && nodeHttpCalls.has(method)) return nodeHttpCall(receiver);
}

function nodeHttpCall(receiver: Identifier): HttpCallDescription {
  return {
    library: 'http',
    receiver,
    optionsIndex: noOptionsIndex,
    // An agent may set a socket timeout for every request it serves.
    limitKeys: ['timeout', 'signal', 'agent'],
    limitProperty: 'timeout',
  };
}

// Which client an outgoing call goes through, from the import its callee or receiver comes from.
function describeTimeoutCall(call: CallExpression, resolve: BindingResolver): HttpCallDescription | undefined {
  const callee = unwrapExpression(call.expression);
  if (ts.isIdentifier(callee)) {
    const binding = resolve(callee);
    return binding && describeFunction(call, callee, binding);
  }
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const receiver = unwrapExpression(callee.expression);
  const method = staticMemberName(callee);
  if (!ts.isIdentifier(receiver) || method === undefined) return;
  const binding = resolve(receiver);
  return binding && describeMethod(call, receiver, binding, method);
}

// The module of a top-level `require('module')` initializer.
function requiredModule(initializer: Expression | undefined): string | undefined {
  const value = initializer && unwrapExpression(initializer);
  if (!value || !ts.isCallExpression(value) || !ts.isIdentifier(value.expression)) return;
  const [specifier] = value.arguments;
  if (value.expression.text !== 'require' || value.arguments.length !== 1 || !ts.isStringLiteralLike(specifier)) return;
  return moduleName(specifier.text);
}

// `const http = require('http')` or `const { request } = require('undici')`.
function requiredBinding(statement: Statement, name: string): ModuleBinding | undefined {
  if (!ts.isVariableStatement(statement)) return;
  for (const declaration of statement.declarationList.declarations) {
    const module = requiredModule(declaration.initializer);
    if (!module) continue;
    if (ts.isIdentifier(declaration.name) && declaration.name.text === name) return { module, exported: '*' };
    if (!ts.isObjectBindingPattern(declaration.name)) continue;
    const element = declaration.name.elements.find(
      (candidate) => ts.isIdentifier(candidate.name) && candidate.name.text === name,
    );
    const exported = element && (element.propertyName ?? element.name);
    if (exported && ts.isIdentifier(exported)) return { module, exported: exported.text };
  }
}

// The import or require an identifier names in its own file, read from syntax for fix builders that
// have no checker. The checker has already resolved the binding for the finding.
function importedBindingInFile(identifier: Identifier): ModuleBinding | undefined {
  for (const statement of identifier.getSourceFile().statements) {
    const required = requiredBinding(statement, identifier.text);
    if (required) return required;
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const module = moduleName(statement.moduleSpecifier.text);
    const clause = statement.importClause;
    if (clause?.name?.text === identifier.text) return { module, exported: 'default' };
    const bindings = clause?.namedBindings;
    if (bindings && ts.isNamespaceImport(bindings) && bindings.name.text === identifier.text) {
      return { module, exported: '*' };
    }
    if (!bindings || !ts.isNamedImports(bindings)) continue;
    const element = bindings.elements.find((candidate) => candidate.name.text === identifier.text);
    if (element) return { module, exported: (element.propertyName ?? element.name).text };
  }
}

function isUrlArgument(argument: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!argument) return false;
  if (isUrlSyntax(argument)) return true;
  const type = checker.getTypeAtLocation(argument);
  return !!(type.flags & ts.TypeFlags.StringLike) || type.getSymbol()?.name === 'URL';
}

// True when the options are known to lack every limit key.
function lacksLimit(options: Expression, limitKeys: readonly string[], checker: CheckerAdapter): boolean {
  let literal: Expression | undefined = unwrapExpression(options);
  if (ts.isIdentifier(literal)) literal = unchangedOptionsLiteral(literal, limitKeys, checker);
  return (
    !!literal &&
    ts.isObjectLiteralExpression(literal) &&
    limitKeys.every((key) => isEffectivelySet(literal, key, checker) === false)
  );
}

// A real `setGlobalDispatcher(...)` call, not a mention in a comment or string.
function callsGlobalDispatcher(file: SourceFile): boolean {
  if (!globalDispatcherCall.test(file.text)) return false;
  return (function visit(node: Node): boolean {
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      const name = ts.isIdentifier(callee)
        ? callee.text
        : ts.isPropertyAccessExpression(callee)
          ? callee.name.text
          : '';
      if (name === globalDispatcherSetter) return true;
    }
    return ts.forEachChild(node, visit) ?? false;
  })(file);
}

function setsGlobalDispatcher(program: ProgramAdapter, sourceFile: SourceFile): boolean {
  const files = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.();
  if (!files) return callsGlobalDispatcher(sourceFile);
  let known = globalDispatcherByProgram.get(program);
  if (known === undefined) {
    known = files.some(
      (file) => !file.isDeclarationFile && !/[\\/]node_modules[\\/]/.test(file.fileName) && callsGlobalDispatcher(file),
    );
    globalDispatcherByProgram.set(program, known);
  }
  return known;
}

function optionsLackLimit(call: CallExpression, target: HttpCallDescription, context: PerformanceRuleContext) {
  const { checker } = context;
  if (target.optionsIndex > 0 && !isUrlArgument(call.arguments[0], checker)) return false;
  if (target.library === 'undici' && setsGlobalDispatcher(context.program, call.getSourceFile())) return false;
  const options = call.arguments[target.optionsIndex];
  return !options || lacksLimit(options, target.limitKeys, checker);
}

function outermost(node: Node): Node {
  let expression = node;
  while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
  return expression;
}

// The calls chained on a result, such as `.set(k, v)` and `.timeout(ms)`, and the outermost of them.
function chainedCalls(call: CallExpression): { calls: CallExpression[]; outer: Node } {
  const calls: CallExpression[] = [];
  let outer = outermost(call);
  for (;;) {
    const access = outer.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== outer) break;
    const next = access.parent;
    if (!ts.isCallExpression(next) || next.expression !== access) break;
    calls.push(next);
    outer = outermost(next);
  }
  return { calls, outer };
}

function chainedName(call: CallExpression): string {
  return ts.isPropertyAccessExpression(call.expression) ? call.expression.name.text : '';
}

// Only a chain that is awaited or consumed here sends without a chance to add `.timeout()` later.
function superagentLacksLimit(call: CallExpression): boolean {
  const { calls, outer } = chainedCalls(call);
  const names = calls.map(chainedName);
  if (names.includes('timeout')) return false;
  return names.some((name) => superagentConsumers.has(name)) || ts.isAwaitExpression(outer.parent);
}

// A timeout callback that calls `destroy()` or `abort()` ends the request. A named callback is declared
// elsewhere, so it is trusted to do so.
function abortsRequest(callback: Expression | undefined): boolean {
  const handler = callback && unwrapExpression(callback);
  if (!handler) return false;
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return true;
  return (function visit(node: Node): boolean {
    if (ts.isCallExpression(node) && abortMethods.has(chainedName(node))) return true;
    return ts.forEachChild(node, visit) ?? false;
  })(handler.body);
}

function isTimeoutCall(call: CallExpression): boolean {
  const name = chainedName(call);
  const [event, callback] = call.arguments;
  if (name === 'setTimeout') return abortsRequest(callback);
  return (
    listenerMethods.has(name) &&
    !!event &&
    ts.isStringLiteralLike(event) &&
    event.text === emitOnlyLimit &&
    abortsRequest(callback)
  );
}

// `req.setTimeout(ms, () => req.destroy())` or a `'timeout'` listener that aborts the request, chained or
// through a const.
function requestSetsTimeout(call: CallExpression, checker: CheckerAdapter): boolean {
  const { calls, outer } = chainedCalls(call);
  if (calls.some(isTimeoutCall)) return true;
  const holder = outer.parent;
  if (ts.isExpressionStatement(holder)) return false;
  if (
    !ts.isVariableDeclaration(holder) ||
    holder.initializer !== outer ||
    !ts.isIdentifier(holder.name) ||
    !(holder.parent.flags & ts.NodeFlags.Const)
  )
    return true;
  // A request handed elsewhere may get its timeout there.
  return bindingUses(holder, checker).some((use) => {
    const access = use.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== use) return true;
    const member = access.parent;
    if (!ts.isCallExpression(member) || member.expression !== access) return true;
    return isTimeoutCall(member) || chainedCalls(member).calls.some(isTimeoutCall);
  });
}

// `request(url[, options][, callback])` or `request(options[, callback])`.
function nodeHttpLacksLimit(call: CallExpression, target: HttpCallDescription, checker: CheckerAdapter): boolean {
  const [first, second] = call.arguments;
  const secondValue = second && unwrapExpression(second);
  const isCallback = !!secondValue && (ts.isArrowFunction(secondValue) || ts.isFunctionExpression(secondValue));
  const options = isUrlArgument(first, checker) ? (isCallback ? undefined : second) : first;
  const limitKeys = target.limitKeys.filter((key) => key !== emitOnlyLimit);
  if (options && !lacksLimit(options, limitKeys, checker)) return false;
  return !requestSetsTimeout(call, checker);
}

function lacksLimitFor(call: CallExpression, target: HttpCallDescription, context: PerformanceRuleContext) {
  if (target.library === 'superagent') return superagentLacksLimit(call);
  if (target.library === 'http') return nodeHttpLacksLimit(call, target, context.checker);
  return optionsLackLimit(call, target, context);
}

function message(target: HttpCallDescription): string {
  const consequence =
    'so a slow or hung upstream holds this request (and its socket), and a few stuck calls can exhaust the server.';
  switch (target.library) {
    case 'got':
      return (
        `\`got\` call has no timeout (got waits indefinitely by default), ${consequence} ` +
        'Pass `timeout: { request: 10_000 }` (pick a limit that fits this API) or set it once with `got.extend({ timeout })`. Skip it only for long-lived streams.'
      );
    case 'undici':
      return (
        `\`undici\` call has no overall timeout (undici waits up to 5 minutes for response headers and again between body chunks), ${consequence} ` +
        'Pass `signal: AbortSignal.timeout(10_000)` (pick a limit that fits this API) and handle the resulting `TimeoutError`, or set the limits once with `setGlobalDispatcher(new Agent({ headersTimeout, bodyTimeout }))`.'
      );
    case 'node-fetch':
      return (
        `\`node-fetch\` call has no timeout (node-fetch waits indefinitely by default), ${consequence} ` +
        'Pass `signal: AbortSignal.timeout(10_000)` (pick a limit that fits this API) and handle the resulting abort error. Skip it only for streams that are meant to stay open.'
      );
    case 'superagent':
      return (
        `\`superagent\` request has no \`.timeout()\` (superagent waits indefinitely by default), ${consequence} ` +
        'Chain `.timeout(10_000)` before sending (pick a limit that fits this API), or `.timeout({ response, deadline })` for separate limits.'
      );
    default:
      return (
        `Node \`http\`/\`https\` request has no timeout (Node waits indefinitely by default, and the \`timeout\` option only emits an event), ${consequence} ` +
        "Call `req.setTimeout(10_000, () => req.destroy(new Error('Request timed out')))` (pick a limit that fits this API) so the request is aborted, not only notified."
      );
  }
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  const target = describeTimeoutCall(node, (identifier) => resolveImportedBinding(identifier, context.checker));
  if (!target || node.arguments.length === 0 || node.arguments.some(ts.isSpreadElement)) return;
  const sourceFile = node.getSourceFile();
  if (isClientFile(sourceFile, context.checker)) return;
  if (classifyExecutionContext(sourceFile, context.program).runtime === 'browser') return;
  if (!lacksLimitFor(node, target, context)) return;
  const evidence = { raced: isRacedAgainstTimer(node, context.checker), browserOptions: false };
  context.report(node, rule, message(target), contextualReason(node, evidence));
}

export { chainedCalls, chainedName, check, describeTimeoutCall, importedBindingInFile, outermost };
