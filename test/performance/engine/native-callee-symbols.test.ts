// Rules look up the symbol of nearly every call target, so the native adapter resolves a file's
// callees and method receivers in one batched request instead of one round trip each.
import assert from 'node:assert/strict';
import test from 'node:test';
import * as compiler from '../../../lib/shared/analysis/compiler.js';
import { requireNative } from '../../../lib/performance/engine/native-runtime.js';
import type { Identifier, Node } from 'typescript';

const onNativeEngine = process.env.PERF_CHECK_TEST_NATIVE === '1';
const skip = !onNativeEngine && 'runs with PERF_CHECK_TEST_NATIVE=1';
const nativeFixture = onNativeEngine ? await import('../native-fixture.js') : undefined;

// The vendored sync client sends every request to the native process through this method.
interface SyncClient {
  prototype: { apiRequest(method: string, params: unknown): unknown };
}

const mainSource = [
  "import { helper } from './helper.js';",
  'const client = { get: () => 1 };',
  'helper();',
  'client.get();',
  "client['get']();",
  'new Map();',
  'export const local = 1;',
].join('\n');

function identifiersOf(root: Node): Identifier[] {
  const ts = compiler.loadSyntax();
  const found: Identifier[] = [];
  const visit = (node: Node): void => {
    if (ts.isIdentifier(node)) found.push(node);
    ts.forEachChild(node, visit);
  };
  visit(root);
  return found;
}

test('native symbol lookups resolve the call targets of a file in one request', { skip }, () => {
  assert.ok(nativeFixture);
  const { Client } = requireNative<{ Client: SyncClient }>('./dist/api/sync/client.js');
  const sendRequest = Client.prototype.apiRequest;
  const requests: string[] = [];
  Client.prototype.apiRequest = function countedRequest(method: string, params: unknown) {
    requests.push(method);
    return Reflect.apply(sendRequest, this, [method, params]);
  };
  const symbolRequests = () => requests.filter((method) => /^getSymbols?AtLocations?$/.test(method));
  try {
    const files = { 'main.ts': mainSource, 'helper.ts': 'export function helper() {}\n' };
    nativeFixture.withNativeFixture('main.ts', files, (program, source) => {
      const checker = program.getTypeChecker();
      const identifiers = identifiersOf(source);
      const named = (text: string) => identifiers.filter((identifier) => identifier.text === text);
      const [, helperCallee] = named('helper');
      const [, clientReceiver, elementReceiver] = named('client');
      const [mapCallee] = named('Map');

      assert.equal(checker.getSymbolAtLocation(helperCallee)?.name, 'helper');
      assert.equal(checker.getSymbolAtLocation(clientReceiver)?.name, 'client');
      assert.equal(checker.getSymbolAtLocation(elementReceiver), checker.getSymbolAtLocation(clientReceiver));
      assert.equal(checker.getSymbolAtLocation(mapCallee)?.name, 'Map');
      assert.deepEqual(symbolRequests(), ['getSymbolsAtLocations']);

      const [local] = named('local');
      assert.equal(checker.getSymbolAtLocation(local)?.name, 'local');
      assert.deepEqual(symbolRequests(), ['getSymbolsAtLocations', 'getSymbolsAtLocations']);
    });
  } finally {
    Client.prototype.apiRequest = sendRequest;
  }
});

test('native symbol lookups resolve every use of one name in one request', { skip }, () => {
  assert.ok(nativeFixture);
  const { Client } = requireNative<{ Client: SyncClient }>('./dist/api/sync/client.js');
  const sendRequest = Client.prototype.apiRequest;
  const requests: string[] = [];
  Client.prototype.apiRequest = function countedRequest(method: string, params: unknown) {
    requests.push(method);
    return Reflect.apply(sendRequest, this, [method, params]);
  };
  const symbolRequests = () => requests.filter((method) => /^getSymbols?AtLocations?$/.test(method));
  const source = [
    'export function total(items: number[]) {',
    '  let sum = 0;',
    ...Array.from({ length: 10 }, () => '  sum += items.length;'),
    '  return sum;',
    '}',
  ].join('\n');
  try {
    nativeFixture.withNativeFixture('main.ts', { 'main.ts': source }, (program, sourceFile) => {
      const checker = program.getTypeChecker();
      const uses = identifiersOf(sourceFile).filter((identifier) => identifier.text === 'sum');
      assert.equal(uses.length, 12);
      const [declared] = uses.map((use) => checker.getSymbolAtLocation(use));
      assert.equal(declared?.name, 'sum');
      for (const use of uses) assert.equal(checker.getSymbolAtLocation(use), declared);
      assert.deepEqual(
        checker.getSymbolsAtLocations?.(uses),
        uses.map(() => declared),
      );
      assert.deepEqual(symbolRequests(), ['getSymbolsAtLocations']);
    });
  } finally {
    Client.prototype.apiRequest = sendRequest;
  }
});
