// Compact before/after snippets, one per ruleId. Each side stays within 2-6 lines so the CLI can
// print it inline.
interface RuleExample {
  before: string[];
  after: string[];
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const examples: Record<string, RuleExample> = {
  'arguments-object': {
    before: ['function sum() {', '  return Array.from(arguments).reduce((a, b) => a + b, 0);', '}'],
    after: ['function sum(...values: number[]) {', '  return values.reduce((a, b) => a + b, 0);', '}'],
  },
  'data-access-boundary': {
    before: ['// src/http/handler.ts', 'import { Pool } from "pg";', 'const rows = await new Pool().query(sql);'],
    after: ['// src/http/handler.ts', 'import { loadUsers } from "../data/users";', 'const rows = await loadUsers();'],
  },
  'deep-control-flow': {
    before: ['for (const item of items) {', '  if (item.ready) {', '    if (item.valid) save(item);', '  }', '}'],
    after: ['for (const item of items) {', '  if (!item.ready || !item.valid) continue;', '  save(item);', '}'],
  },
  'dependency-cycle': {
    before: ['// a.ts: import { total } from "./b";', '// b.ts: import { total } from "./a";'],
    after: [
      '// shared.ts: export const total = (xs) => xs.length;',
      '// a.ts and b.ts: import { total } from "./shared";',
    ],
  },
  'deprecated-node-api': {
    before: ['const zeroed = new Buffer(16);', "const copy = new Buffer('hi', 'utf8');"],
    after: ['const zeroed = Buffer.alloc(16);', "const copy = Buffer.from('hi', 'utf8');"],
  },
  'double-type-assertion': {
    before: ['const response = await fetchUser();', 'const user = response as unknown as User;'],
    after: ['const response = await fetchUser();', 'const user = parseUser(response);'],
  },
  'duplicate-implementation': {
    before: ['const okA = (n) => n >= 1 && n <= 9;', 'const okB = (n) => n >= 1 && n <= 9;'],
    after: ['export const inRange = (n) => n >= 1 && n <= 9;', '// call inRange(n) from both sites'],
  },
  'explicit-any': {
    before: ['export function total(order: any): number {', '  return order.items.length;', '}'],
    after: ['export function total(order: Order): number {', '  return order.items.length;', '}'],
  },
  'file-placement': {
    before: ['// outside the declared folder', 'src/user.controller.ts'],
    after: ['// moved, imports updated', 'src/http/user.controller.ts'],
  },
  'focused-test-committed': {
    before: ["describe.only('checkout', () => {", "  it('adds an item', () => {});", '});'],
    after: ["describe('checkout', () => {", "  it('adds an item', () => {});", '});'],
  },
  'folder-boundary': {
    before: [
      '// inner/service.ts',
      'import { loadCount } from "../outer/db";',
      'export const run = () => loadCount();',
    ],
    after: [
      '// inner/service.ts',
      'export const run = (count: number) => ({ count });',
      '// outer/handler.ts (allowed to use both)',
      'run(await loadCount());',
    ],
  },
  'high-branch-complexity': {
    before: [
      'if (kind === "a") return doA(x);',
      'if (kind === "b") return doB(x);',
      'if (kind === "c") return doC(x);',
      'return reject(x);',
    ],
    after: [
      'const handlers = { a: doA, b: doB, c: doC };',
      'const handle = handlers[kind] ?? reject;',
      'return handle(x);',
    ],
  },
  'large-class': {
    before: [
      'class OrderService {',
      '  create() {}  cancel() {}  refund() {}  invoice() {}',
      '  // 30+ more methods',
      '}',
    ],
    after: [
      'class OrderService { create() {}  cancel() {} }',
      'class RefundService { refund() {} }',
      'class InvoiceService { invoice() {} }',
    ],
  },
  'large-module': {
    before: ['// orders.ts: 600+ lines', 'export function createOrder() {}', 'export function sendInvoice() {}'],
    after: [
      '// orders/create.ts: createOrder',
      '// orders/invoice.ts: sendInvoice',
      '// orders/index.ts: re-exports both',
    ],
  },
  'long-parameter-list': {
    before: ['function send(to, from, subject, body, cc, bcc) {', '  // ...', '}', 'send(a, b, c, d, e, f);'],
    after: [
      'function send({ to, from, subject, body, cc, bcc }) {',
      '  // ...',
      '}',
      'send({ to: a, from: b, subject: c, body: d });',
    ],
  },
  'node-callback-api': {
    before: [
      "import fs from 'node:fs';",
      'fs.readFile(path, "utf8", (err, text) => {',
      '  if (err) return done(err);',
      '  done(null, text);',
      '});',
    ],
    after: ["import { readFile } from 'node:fs/promises';", 'const text = await readFile(path, "utf8");'],
  },
  'python-interactive-debugger': {
    before: ['def run():', '    breakpoint()', '    return load()'],
    after: ['def run():', '    return load()'],
  },
  'query-mutates-state': {
    before: ['/** @maintainabilityQuery */', 'current() { this.count += 1; return this.count; }'],
    after: ['/** @maintainabilityQuery */', 'current() { return this.count; }', 'increment() { this.count += 1; }'],
  },
  'redundant-promise-wrapper': {
    before: [
      'function load(id) {',
      '  return new Promise((resolve, reject) => {',
      '    fetchUser(id).then(resolve, reject);',
      '  });',
      '}',
    ],
    after: ['function load(id) {', '  return fetchUser(id);', '}'],
  },
  'stray-console': {
    before: ['export function placeOrder(order: Order) {', "  console.log('placing', order.id);", '}'],
    after: [
      'export function placeOrder(order: Order) {',
      "  logger.info({ orderId: order.id }, 'placing order');",
      '}',
    ],
  },
  'then-chain-in-async': {
    before: [
      'async function loadProfile(id) {',
      '  return fetch(`/users/${id}`)',
      '    .then((res) => res.json())',
      '    .then((user) => user.profile);',
      '}',
    ],
    after: [
      'async function loadProfile(id) {',
      '  const res = await fetch(`/users/${id}`);',
      '  const user = await res.json();',
      '  return user.profile;',
      '}',
    ],
  },
  'ts-suppression-without-reason': {
    before: ['// @ts-ignore', 'legacyClient.connect(options);'],
    after: ['// @ts-expect-error legacyClient types omit the options argument', 'legacyClient.connect(options);'],
  },
  'tsconfig-strict-disabled': {
    before: ['// tsconfig.json', '{ "compilerOptions": { "strict": false } }'],
    after: ['// tsconfig.json', '{ "compilerOptions": { "strict": true } }'],
  },
  'unreferenced-file': {
    before: ['// src/legacy-export.ts', '// imported by nothing, not an entry point', 'export const run = () => {};'],
    after: ['// delete src/legacy-export.ts, or import it', '// from the file that really uses it'],
  },
  'unsafe-wide-type': {
    before: ['export function on(name: string, handler: Function) {', '  handlers.set(name, handler);', '}'],
    after: [
      'export function on(name: string, handler: (event: AppEvent) => void) {',
      '  handlers.set(name, handler);',
      '}',
    ],
  },
  'unused-dependency': {
    before: ['// package.json declares "legacy-formatter"', '// No source or configuration references it.'],
    after: ['// Verify deployment and plug-in usage.', '// If unused, remove it with your package manager.'],
  },
  'unused-export': {
    before: ['// helpers.ts', 'export const used = () => 1;', 'export const neverImported = () => 2;'],
    after: ['// helpers.ts', 'export const used = () => 1;', 'const neverImported = () => 2; // or delete it'],
  },
  'unused-import': {
    before: ["import { readFile, writeFile } from 'node:fs/promises';", 'await writeFile(path, text);'],
    after: ["import { writeFile } from 'node:fs/promises';", 'await writeFile(path, text);'],
  },
  'unused-local-function': {
    before: ['function obsolete() { return 0; }', 'export function total() {', '  return 1;', '}'],
    after: ['export function total() {', '  return 1;', '}'],
  },
  'unused-local-variable': {
    before: [
      'function total(items) {',
      "  const label = 'sum';",
      '  return items.reduce((sum, item) => sum + item, 0);',
      '}',
    ],
    after: ['function total(items) {', '  return items.reduce((sum, item) => sum + item, 0);', '}'],
  },
  'var-declaration': {
    before: ['for (var i = 0; i < items.length; i++) {', '  var item = items[i];', '}'],
    after: ['for (let i = 0; i < items.length; i++) {', '  const item = items[i];', '}'],
  },
};

function exampleFor(ruleId: string): RuleExample | undefined {
  return examples[ruleId];
}

export { examples, exampleFor };
