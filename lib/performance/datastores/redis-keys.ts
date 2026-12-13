// KEYS walks the whole keyspace in one command.
import { IOREDIS_PACKAGES, NODE_REDIS_PACKAGES, candidateSymbols, receiverLabel } from './redis-client.js';
import { ts } from '../../shared/analysis/compiler.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, RuleContext, SymbolAdapter } from '../../shared/types.js';
import { declaringPackageFolder } from './package-declarations.js';
import { parseJsonFile } from '../../shared/system/read-json.js';

// Raw-command entry points that take the command name as an argument.
const RAW_COMMAND_METHODS = new Set(['call', 'send_command', 'sendcommand']);
const NODE_REDIS_ARRAY_ITERATOR_MAJOR = 5;

// The package folder (`.../node_modules/ioredis`) a symbol is declared in, when it is one of
// `packages`.
function symbolPackageFolder(symbol: SymbolAdapter | undefined, packages: readonly string[]): string | undefined {
  for (const declaration of symbol?.declarations ?? []) {
    const folder = declaringPackageFolder(declaration, packages);
    if (folder) return folder;
  }
}

function majorVersion(packageFolder: string): number | undefined {
  try {
    const { version }: { version: string } = parseJsonFile(packageFolder + '/package.json');
    return Number.parseInt(version, 10);
  } catch {
    return undefined;
  }
}

// { flavour: 'ioredis' | 'node-redis', major } for a client receiver, undefined for pipelines and
// other types.
interface RedisClient {
  flavour: 'ioredis' | 'node-redis';
  major?: number;
}

function redisClient(receiver: Expression, checker: CheckerAdapter): RedisClient | undefined {
  const symbols = candidateSymbols(checker.getTypeAtLocation(receiver));
  for (const symbol of symbols) {
    if (symbolPackageFolder(symbol, IOREDIS_PACKAGES)) return { flavour: 'ioredis' };
    const folder = symbolPackageFolder(symbol, NODE_REDIS_PACKAGES);
    if (folder) return { flavour: 'node-redis', major: majorVersion(folder) };
  }
}

function isKeysCommandName(node: Node | undefined) {
  return !!node && ts.isStringLiteralLike(node) && node.text.toLowerCase() === 'keys';
}

// `redis.keys(p)`, `redis.call('KEYS', p)`, `client.sendCommand(['KEYS', p])`.
function isKeysCall(call: CallExpression, callee: PropertyAccessExpression) {
  const method = callee.name.text.toLowerCase();
  if (method === 'keys') return true;
  if (!RAW_COMMAND_METHODS.has(method)) return false;
  const [first] = call.arguments;
  if (isKeysCommandName(first)) return true;
  return !!first && ts.isArrayLiteralExpression(first) && isKeysCommandName(first.elements[0]);
}

const COMMON_ADVICE =
  'it walks the whole keyspace in one command and Redis is single-threaded, so every client waits while it runs and the stall grows with the total key count.';
const NAMESPACE_ADVICE = 'For pattern deletes prefer a version/namespace key so no scan is needed.';
const SCAN_CAVEAT = 'SCAN can return a key twice and may miss keys written while it runs.';

function message(label: string, client: RedisClient) {
  const iteration =
    client.flavour === 'ioredis'
      ? `Iterate with \`for await (const batch of ${label}.scanStream({ match, count: 100 }))\``
      : client.major !== undefined && client.major < NODE_REDIS_ARRAY_ITERATOR_MAJOR
        ? `Iterate with \`for await (const key of ${label}.scanIterator({ MATCH, COUNT: 100 }))\` (yields one key per step)`
        : `Iterate with \`${label}.scanIterator({ MATCH, COUNT: 100 })\` (yields keys one by one in v4, arrays in v5)`;
  return `\`${label}.keys()\` blocks Redis: ${COMMON_ADVICE} ${iteration}. ${NAMESPACE_ADVICE} Caveat: ${SCAN_CAVEAT}`;
}

function check(node: Node, context: RuleContext) {
  if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return;
  if (!isKeysCall(node, node.expression)) return;
  const client = redisClient(node.expression.expression, context.checker);
  if (!client) return;
  context.report(
    node.expression.name,
    'redis-keys-command',
    message(receiverLabel(node.expression.expression), client),
  );
}

export { check };
