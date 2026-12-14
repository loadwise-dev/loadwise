import { ts } from '../../shared/analysis/compiler.js';
import { isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';
import { importedFrom } from '../bindings.js';
import { strip } from './shared.js';
import type { CallExpression, Expression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

/** How a client's calls take a URL: see `clients`. */
type ClientStyle = 'url' | 'method-url' | 'options';

/** A call to a known HTTP client; `method` is undefined when the client itself is called. */
interface ClientCall {
  module: string;
  method: string | undefined;
  defaults?: Expression;
}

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

// `const api = axios.create(...)`, so `api.get(url)` is recognised without installed types.
function createdClient(
  receiver: Expression,
  method: string | undefined,
  context: SecurityRuleContext,
): ClientCall | undefined {
  const node = strip(receiver);
  const declaration = ts.isIdentifier(node) && context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  const initializer = declaration && ts.isVariableDeclaration(declaration) ? strip(declaration.initializer) : node;
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const callee = strip(initializer.expression);
  if (!ts.isPropertyAccessExpression(callee) || !['create', 'extend'].includes(callee.name.text)) return;
  const root = strip(callee.expression);
  const binding = ts.isIdentifier(root) ? importedFrom(root, context.checker) : undefined;
  if (binding && clients[binding.module] === 'url')
    return { module: binding.module, method, defaults: initializer.arguments[0] };
}

// { module, method } for a call to a known HTTP client, or undefined.
function clientCall(call: CallExpression, context: SecurityRuleContext): ClientCall | undefined {
  if (!call.arguments.length) return;
  const callee = strip(call.expression);
  if (ts.isIdentifier(callee) && callee.text === 'fetch' && isGlobalIdentifier(callee, context.checker))
    return { module: 'fetch', method: undefined };
  if (ts.isPropertyAccessExpression(callee)) {
    if (!clientPropertyMethods.has(callee.name.text)) return;
    const created = createdClient(callee.expression, callee.name.text, context);
    if (created) return created;
  } else if (ts.isIdentifier(callee) || ts.isCallExpression(callee)) {
    const created = createdClient(callee, undefined, context);
    if (created) return created;
  }
  const library = context.libraryCall(call);
  if (!library || library.module === undefined || !Object.hasOwn(clients, library.module)) return;
  // A namespace call (`https.get`) names the export; a default or instance call names the method. A
  // whole required module (`const got = require('got'); got(url)`) is the client itself.
  const calledItself = library.exported === 'default' || library.exported === '*';
  const method = library.method ?? (calledItself ? undefined : library.exported);
  return { module: library.module, method };
}

export { clientCall, clients, verbMethods };
export type { ClientCall };
