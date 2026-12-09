import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { withProgram } from '../helpers.js';
import { check } from '../../../lib/performance/request/backend-mastery.js';
import { typeFromPackage } from '../../../lib/performance/analysis/package-types.js';
import fixes from '../../../lib/performance/site-fixes/backend-mastery-fixes.js';
import type { Node, SourceFile } from 'typescript';
import type { Finding, PerformanceRuleContext, ProgramAdapter, SiteFixInput } from '../../../lib/shared/types.js';
import { reasonOf } from '../../types/finding-reason.js';
import type { FileMap } from '../../types/project-files.js';
import { typeScriptProgramOf } from '../../types/program-files.js';

interface NodeFinding extends Finding {
  node: Node;
}

// The rules are not registered in analyze.cjs yet, so the check is driven directly with the context
// analyze builds.
function scan(sourceFile: SourceFile, program: ProgramAdapter) {
  const checker = program.getTypeChecker();
  const found: NodeFinding[] = [];
  const context: PerformanceRuleContext = {
    checker,
    program,
    strictNullChecks: true,
    verbatimModuleSyntax: false,
    fireAndForgetNames: new Set(),
    isRepeated: () => false,
    isPackageType: (node: Node, packages: readonly string[], typeNames?: readonly string[]) =>
      typeFromPackage(checker.getTypeAtLocation(node), packages, typeNames),
    report(node: Node, ruleId: string, message: string, contextualReason?: string) {
      const { line } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      found.push({ ruleId, line: line + 1, message, contextualReason, node });
    },
  };
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) check(node, context);
    ts.forEachChild(node, visit);
  })(sourceFile);
  return found;
}

function findings(source: string, files: FileMap, ruleId: string) {
  return withProgram(source, files, (program: ProgramAdapter, sourceFile: SourceFile) =>
    scan(sourceFile, program).filter((finding) => finding.ruleId === ruleId),
  );
}

const pgFiles = {
  'node_modules/pg/index.d.ts': `
    export interface QueryResult { rows: unknown[] }
    export class Pool { query(text: string, values?: unknown[]): Promise<QueryResult> }
  `,
};
const selectStarRule = 'sql-select-star-in-query';

test('SELECT * through a typed pg pool is reported', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function list() { return pool.query('SELECT * FROM orders WHERE status = $1', ['open']); }`;
  const found = findings(source, pgFiles, selectStarRule);
  assert.equal(found.length, 1);
  assert.equal(found[0].contextualReason, undefined);
});

test('SELECT * of one row by id is contextual', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function one(id: string) { return pool.query('SELECT * FROM orders WHERE id = $1', [id]); }`;
  const found = findings(source, pgFiles, selectStarRule);
  assert.equal(found.length, 1);
  assert.match(reasonOf(found[0]), /single-row/);
});

test('SELECT * stays quiet for a column list, an EXISTS subquery, COUNT(*) and a catalog read', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function run() {
  await pool.query('SELECT id, total FROM orders');
  await pool.query('SELECT EXISTS (SELECT * FROM orders)');
  await pool.query('SELECT COUNT(*) FROM orders');
  await pool.query('SELECT * FROM information_schema.tables');
  await pool.query('/* outer /* inner */ SELECT * FROM ignored */ SELECT id FROM orders');
  await pool.query('SELECT (price) * (quantity) FROM orders');
  await pool.query('SELECT $$a,*,b$$ FROM orders');
  await pool.query('SELECT "a,*,b" FROM orders');
  await pool.query("SELECT E'foo\\\\', * FROM orders --' AS label FROM orders");
  await pool.query("SELECT text$e'foo\\\\', 'x, * FROM orders --' AS label FROM orders");
}`;
  assert.deepEqual(findings(source, pgFiles, selectStarRule), []);
});

test('SELECT * on a project-defined query method is quiet', () => {
  const source = `const db = { query(text: string) { return text; } };
db.query('SELECT * FROM orders');`;
  assert.deepEqual(findings(source, {}, selectStarRule), []);
});

test('SELECT * detects CTE projections, mixed projections, comments, and template LIMIT 1', () => {
  const source = `import { Pool } from 'pg';
const pool = new Pool();
export async function run(id: string, cols: string) {
  await pool.query('WITH active AS (SELECT id FROM orders) SELECT * FROM active');
  await pool.query('SELECT u.*, 1 AS flag FROM users u');
  await pool.query('/* SELECT * FROM ignored */ SELECT COUNT(*), \\'SELECT *\\' FROM orders');
  await pool.query(\`SELECT * FROM orders WHERE account_id = \${id} LIMIT 1\`);
  await pool.query(\`SELECT \${cols} FROM orders\`);
}`;
  const found = findings(source, pgFiles, selectStarRule);
  assert.deepEqual(
    found.map((f: Finding) => f.line),
    [4, 5, 7],
  );
  assert.match(reasonOf(found[2]), /single-row/);
});

const axiosFiles = {
  'node_modules/axios/index.d.ts': `
    export interface AxiosInstance { get(url: string): Promise<{ data: unknown }>; post(url: string, body?: unknown): Promise<unknown> }
    export interface AxiosStatic extends AxiosInstance { create(): AxiosInstance }
    declare const axios: AxiosStatic;
    export default axios;`,
};
const httpRule = 'sequential-http-in-loop';

test('awaited fetch and axios calls in a loop are reported', () => {
  const source = `import axios from 'axios';
export async function run(urls: string[]) {
  for (const url of urls) { await fetch(url); }
  for (const url of urls) { await axios.get(url); }
  const client = axios.create();
  for (const url of urls) { const res = await client.get(url); console.log(res.data); }
  let index = 0;
  while (index < urls.length) { await axios.post(urls[index]); index++; }
}`;
  const found = findings(source, axiosFiles, httpRule);
  assert.deepEqual(
    found.map((finding: Finding) => finding.line),
    [3, 4, 6, 8],
  );
});

test('a request in a loop stays quiet when iterations depend on each other', () => {
  const source = `export async function run(urls: string[], first: string) {
  for (const url of urls) { const res = await fetch(url); if (res.ok) return res; }
  let next: string | undefined = first;
  for (const url of urls) { const res = await fetch(next ?? url); next = res.headers.get('x') ?? undefined; }
  let page = 0;
  while (page < 5) { const res = await fetch('/p?n=' + page); if (!res.ok) break; page++; }
  for await (const url of urls) { await fetch(url); }
}`;
  assert.deepEqual(findings(source, {}, httpRule), []);
});

test('requests already started together, outside a loop, or by a project function are quiet', () => {
  const source = `function get(url: string) { return url; }
export async function run(urls: string[]) {
  await Promise.all(urls.map(async (url) => { await fetch(url); }));
  await fetch('/one');
  for (const url of urls) { await get(url); }
  for (const url of ['a', 'b']) { await fetch(url); }
}`;
  assert.deepEqual(findings(source, {}, httpRule), []);
});

test('a shadowed fetch is quiet', () => {
  const source = `export async function run(urls: string[], fetch: (url: string) => Promise<void>) {
  for (const url of urls) { await fetch(url); }
}`;
  assert.deepEqual(findings(source, {}, httpRule), []);
});

test('cursor writes through destructured members and invoked closures keep a loop quiet', () => {
  // `({ next: state.next } = ...)` writes the member the request reads, and an invoked closure that
  // reassigns the cursor also carries the previous response into the next iteration.
  const source = `export async function run(state: { next?: string }, urls: string[]) {
  while (state.next) {
    const response = await fetch(state.next);
    ({ next: state.next } = { next: response.headers.get('x-next') ?? undefined });
  }
  let next: string | undefined = urls[0];
  while (next) {
    const response = await fetch(next);
    (() => { next = response.headers.get('x-next') ?? undefined; })();
  }
  for (const url of urls) { await fetch(url); }
}`;
  assert.deepEqual(
    findings(source, {}, httpRule).map(({ line }) => line),
    [11],
  );
});

test('a per-item try/catch makes the report contextual', () => {
  const source = `export async function run(urls: string[]) {
  for (const url of urls) { try { await fetch(url); } catch (error) { console.log(error); } }
}`;
  const found = findings(source, {}, httpRule);
  assert.equal(found.length, 1);
  assert.match(reasonOf(found[0]), /try\/catch/);
});

function applyHttpFix(source: string) {
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const [finding] = scan(sourceFile, program).filter((candidate) => candidate.ruleId === httpRule);
    const input: SiteFixInput = { node: finding.node, sourceFile, text: sourceFile.text, finding, load: () => null };
    const fix = fixes[httpRule](input);
    if (!fix) return undefined;
    assert.ok(fix.edits);
    const [edit] = fix.edits;
    return { fix, output: sourceFile.text.slice(0, edit.start) + edit.text + sourceFile.text.slice(edit.end) };
  });
}

test('the fix wraps a plain loop in Promise.all, asks for review and compiles', () => {
  const result = applyHttpFix(
    'export async function run(urls: string[]) {\n  for (const url of urls) {\n    await fetch(url);\n  }\n}\n',
  );
  assert.ok(result);
  assert.equal(result.fix.requiresReview, true);
  assert.match(
    result.output,
    /await Promise\.all\(Array\.from\(urls\)\.map\(async \(url\) => \{\n {4}await fetch\(url\);\n {2}\}\)\);/,
  );
  const errors = withProgram(
    `declare function fetch(url: string): Promise<unknown>;
${result.output}`,
    {},
    (program: ProgramAdapter, sourceFile: SourceFile) =>
      ts
        .getPreEmitDiagnostics(typeScriptProgramOf(program), sourceFile)
        .filter((diagnostic) => diagnostic.category === ts.DiagnosticCategory.Error)
        .map((diagnostic) => ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ')),
  );
  assert.deepEqual(errors, []);
});

test('the fix declines a loop with a comment inside', () => {
  const commented = applyHttpFix(
    'export async function run(urls: string[]) {\n  for (const url of urls) {\n    // keep order\n    await fetch(url);\n  }\n}\n',
  );
  assert.equal(commented, undefined);
});

const mongooseFiles = {
  'node_modules/mongoose/index.d.ts': `
    export interface Query<T> extends PromiseLike<T> { session(value: unknown): Query<T>; lean(): Query<T> }
    export class Model<T> {
      static findById(id: string): Query<{ balance: number; name: string; save(options?: object): Promise<unknown> }>;
      static updateOne(filter: object, update: object, options?: object): Promise<unknown>;
      save(options?: object): Promise<this>;
    }`,
  'models.ts': `
    import { Model } from 'mongoose';
    export class Account extends Model<unknown> { balance!: number; name!: string; }`,
};
const raceRule = 'check-then-update-race';

test('a numeric field changed on a read document and saved is reported', () => {
  const source = `import { Account } from './models';
export async function withdraw(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save();
}
export async function deposit(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance = account.balance + amount;
  await account.save();
}`;
  const found = findings(source, mongooseFiles, raceRule);
  assert.deepEqual(
    found.map((finding: Finding) => finding.line),
    [5, 10],
  );
  assert.match(reasonOf(found[0]), /request handler/);
});

test('an update computed from the read value is reported', () => {
  const source = `import { Account } from './models';
export async function withdraw(id: string, amount: number) {
  const account = await Account.findById(id);
  await Account.updateOne({ _id: id }, { balance: account.balance - amount });
}`;
  assert.equal(findings(source, mongooseFiles, raceRule).length, 1);
});

test('a bare session reports while a transaction callback or a non-numeric edit is quiet', () => {
  const source = `import { Account } from './models';
declare const session: object;
declare const connection: { transaction(run: () => Promise<void>): Promise<void> };
export async function a(id: string, amount: number) {
  const account = await Account.findById(id).session(session);
  account.balance -= amount;
  await account.save({ session });
}
export async function aQuoted(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save({ 'session': session });
}
export async function aQuotedTransaction(id: string, amount: number) {
  const account = await Account.findById(id);
  account.balance -= amount;
  await account.save({ 'transaction': session });
}
export async function b(id: string, amount: number) {
  await connection.transaction(async () => {
    const account = await Account.findById(id);
    account.balance -= amount;
    await account.save();
  });
}
export async function c(id: string) {
  const account = await Account.findById(id);
  account.name = 'x';
  await account.save();
}
export async function d(id: string, amount: number) {
  const account = await Account.findById(id);
  await Account.updateOne({ _id: id }, { balance: amount });
}`;
  assert.deepEqual(
    findings(source, mongooseFiles, raceRule).map(({ line }) => line),
    [7, 12, 17],
  );
});

test('the transaction callback needs to include the original read', () => {
  const source = `import { Account } from './models';
declare const connection: { transaction(run: (session: object) => Promise<void>): Promise<void> };
export async function outside(id: string, amount: number) {
  const account = await Account.findById(id);
  await connection.transaction(async (session) => {
    await Account.updateOne({ _id: id }, { balance: account.balance - amount }, { session });
  });
}
export async function inside(id: string, amount: number) {
  await connection.transaction(async (session) => {
    const account = await Account.findById(id).session(session);
    await Account.updateOne({ _id: id }, { balance: account.balance - amount }, { session });
  });
}`;
  assert.deepEqual(
    findings(source, mongooseFiles, raceRule).map(({ line }) => line),
    [6],
  );
});

test('a write-only transaction option cannot protect the earlier read', () => {
  const source = [
    "import {Account} from './models';",
    'declare const tx:object; declare const unknown:object;',
    'export async function update(id:string) {',
    '  const account = await Account.findById(id);',
    "  account.balance -= 1; await account.save({...{'transaction': tx}});",
    "  account.balance -= 1; await account.save({transaction: tx, ...{'transaction': undefined}});",
    '  account.balance -= 1; await account.save({...{other: 1}});',
    '}',
  ].join('\n');
  assert.deepEqual(
    findings(source, mongooseFiles, raceRule).map(({ line }) => line),
    [5, 6, 7],
  );
});

const stripeFiles = {
  'node_modules/stripe/index.d.ts': `
    declare class Stripe {
      paymentIntents: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      customers: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      subscriptions: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      transfers: {
        createReversal(id: string, params?: object, options?: { idempotencyKey?: string }): Promise<unknown>;
      };
    }
    export default Stripe;`,
};
const paymentRule = 'payment-missing-idempotency-key';

test('a Stripe money call without an idempotency key is reported', () => {
  const source = `import Stripe from 'stripe';
const stripe = new Stripe();
export async function charge(amount: number) { return stripe.paymentIntents.create({ amount }); }`;
  assert.equal(findings(source, stripeFiles, paymentRule).length, 1);
});

test('a Stripe call with a key, a non-money resource, or a non-Stripe client is quiet', () => {
  const source = `import Stripe from 'stripe';
const stripe = new Stripe();
const other = { paymentIntents: { create(params: object) { return params; } } };
export async function run(amount: number, options: { idempotencyKey: string }, key: string) {
  await stripe.paymentIntents.create({ amount }, { idempotencyKey: key });
  await stripe.paymentIntents.create({ amount }, { 'idempotencyKey': key });
  await stripe.paymentIntents.create({ amount }, { ['idempotencyKey']: key });
  await stripe.paymentIntents.create({ amount }, { other: 1, 'idempotencyKey': key });
  await stripe.paymentIntents.create({ amount }, { ...options });
  await stripe.paymentIntents.create({ amount }, options);
  await stripe.customers.create({ name: 'x' });
  other.paymentIntents.create({ amount });
}`;
  assert.deepEqual(findings(source, stripeFiles, paymentRule), []);
});

test('Stripe idempotency evidence follows the last effective option', () => {
  const source = [
    "import Stripe from 'stripe'; const stripe = new Stripe();",
    'declare const unknown: object;',
    "stripe.paymentIntents.create({}, {'idempotencyKey':'event'});",
    "stripe.paymentIntents.create({}, {...unknown, ['idempotencyKey']: undefined});",
    'stripe.paymentIntents.create({}, {idempotencyKey:undefined, ...unknown});',
    "stripe.paymentIntents.create({}, {idempotencyKey:'event', ...{'idempotencyKey':''}});",
    'stripe.paymentIntents.create({}, {...{other: 1}});',
  ].join('\n');
  assert.deepEqual(
    findings(source, stripeFiles, paymentRule).map(({ line }) => line),
    [4, 6, 7],
  );
});

test('Stripe subscriptions and transfer reversals without a key are reported, a key in any options slot is quiet', () => {
  const source = [
    "import Stripe from 'stripe'; const stripe = new Stripe();",
    'declare const options: object;',
    'stripe.subscriptions.create({ customer: "c" });',
    'stripe.transfers.createReversal("tr_1", { amount: 5 });',
    'stripe.subscriptions.create({ customer: "c" }, { idempotencyKey: "k" });',
    'stripe.transfers.createReversal("tr_1", { amount: 5 }, { idempotencyKey: "k" });',
    'stripe.transfers.createReversal("tr_1", options);',
    'declare const args: [object, { idempotencyKey: string }];',
    'stripe.subscriptions.create(...args);',
  ].join('\n');
  assert.deepEqual(
    findings(source, stripeFiles, paymentRule).map(({ line }) => line),
    [3, 4],
  );
});

const adyenFiles = {
  'node_modules/@adyen/api-library/index.d.ts': `
    interface RequestOptions { idempotencyKey?: string }
    declare class PaymentsApi { payments(request: object, options?: RequestOptions): Promise<unknown> }
    declare class ModificationsApi {
      captureAuthorisedPayment(psp: string, request: object, options?: RequestOptions): Promise<unknown>;
      refundCapturedPayment(psp: string, request: object, options?: RequestOptions): Promise<unknown>;
      cancelAuthorisedPaymentByPspReference(psp: string, request: object, options?: RequestOptions): Promise<unknown>;
    }
    export declare class CheckoutAPI { PaymentsApi: PaymentsApi; ModificationsApi: ModificationsApi }`,
};

test('Adyen payments, captures and refunds without an idempotencyKey are reported', () => {
  const source = [
    "import { CheckoutAPI } from '@adyen/api-library'; declare const checkout: CheckoutAPI;",
    'checkout.PaymentsApi.payments({ amount: 5 });',
    'checkout.ModificationsApi.captureAuthorisedPayment("psp", { amount: 5 });',
    'checkout.ModificationsApi.refundCapturedPayment("psp", { amount: 5 }, { other: 1 });',
  ].join('\n');
  assert.deepEqual(
    findings(source, adyenFiles, paymentRule).map(({ line }) => line),
    [2, 3, 4],
  );
});

test('Adyen calls with a key, reused options, a cancel or a look-alike client are quiet', () => {
  const source = [
    "import { CheckoutAPI } from '@adyen/api-library'; declare const checkout: CheckoutAPI;",
    'declare const requestOptions: { idempotencyKey: string };',
    'const local = { PaymentsApi: { payments(request: object) { return request; } } };',
    'checkout.PaymentsApi.payments({ amount: 5 }, { idempotencyKey: "k" });',
    'checkout.ModificationsApi.refundCapturedPayment("psp", { amount: 5 }, requestOptions);',
    'checkout.ModificationsApi.cancelAuthorisedPaymentByPspReference("psp", {});',
    'local.PaymentsApi.payments({ amount: 5 });',
    'declare const args: [object, { idempotencyKey: string }];',
    'checkout.PaymentsApi.payments(...args);',
  ].join('\n');
  assert.deepEqual(findings(source, adyenFiles, paymentRule), []);
});

const payPalFiles = {
  'node_modules/@paypal/paypal-server-sdk/index.d.ts': `
    interface Request { paypalRequestId?: string; [key: string]: unknown }
    export declare class PaymentsController {
      captureAuthorizedPayment(request: Request): Promise<unknown>;
      refundCapturedPayment(request: Request): Promise<unknown>;
    }
    export declare class OrdersController { captureOrder(request: Request): Promise<unknown> }`,
};

test('PayPal captures and refunds without a paypalRequestId are reported; with one, or an order capture, are quiet', () => {
  const source = [
    "import { OrdersController, PaymentsController } from '@paypal/paypal-server-sdk';",
    'declare const payments: PaymentsController; declare const orders: OrdersController; declare const request: object;',
    'payments.refundCapturedPayment({ captureId: "c", body: {} });',
    'payments.captureAuthorizedPayment({ authorizationId: "a" });',
    'payments.refundCapturedPayment({ captureId: "c", paypalRequestId: "k" });',
    'payments.refundCapturedPayment(request);',
    'orders.captureOrder({ id: "o" });',
  ].join('\n');
  assert.deepEqual(
    findings(source, payPalFiles, paymentRule).map(({ line }) => line),
    [3, 4],
  );
});

const payPalLegacyFiles = {
  'node_modules/@paypal/checkout-server-sdk/index.d.ts': `
    declare class Request { requestBody(body: object): void; payPalRequestId(id: string): void; headers: Record<string, string> }
    declare const sdk: {
      core: { PayPalHttpClient: new (environment: object) => { execute(request: Request): Promise<unknown> } };
      payments: { CapturesRefundRequest: new (id: string) => Request; CapturesGetRequest: new (id: string) => Request };
    };
    export default sdk;`,
};

test('a legacy PayPal refund request executed without PayPal-Request-Id is reported', () => {
  const source = `import paypal from '@paypal/checkout-server-sdk';
const client = new paypal.core.PayPalHttpClient({});
export async function refund(captureId: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  request.requestBody({ amount: { value: '5', currency_code: 'USD' } });
  return client.execute(request);
}`;
  assert.deepEqual(
    findings(source, payPalLegacyFiles, paymentRule).map(({ line }) => line),
    [6],
  );
});

test('a legacy PayPal request sent through a project client interface is quiet', () => {
  const source = `import paypal from '@paypal/checkout-server-sdk';
interface KeyedClient { execute(request: object): Promise<unknown> }
declare const keyedClient: KeyedClient;
export async function refund(captureId: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  return keyedClient.execute(request);
}`;
  assert.deepEqual(findings(source, payPalLegacyFiles, paymentRule), []);
});

test('a legacy PayPal request with the header set, passed to a helper, or a read request is quiet', () => {
  const source = `import paypal from '@paypal/checkout-server-sdk';
const client = new paypal.core.PayPalHttpClient({});
declare function withRequestId(request: object): void;
declare function configure(options: { viaShorthand: object }): void;
const keyedClient = {
  async execute(request: { payPalRequestId(id: string): void }) {
    request.payPalRequestId('stable-id');
    return client.execute(request);
  },
};
export async function run(captureId: string, key: string) {
  const viaMethod = new paypal.payments.CapturesRefundRequest(captureId);
  viaMethod.payPalRequestId(key);
  await client.execute(viaMethod);
  const viaHeader = new paypal.payments.CapturesRefundRequest(captureId);
  viaHeader.headers['PayPal-Request-Id'] = key;
  await client.execute(viaHeader);
  const viaHelper = new paypal.payments.CapturesRefundRequest(captureId);
  withRequestId(viaHelper);
  await client.execute(viaHelper);
  const read = new paypal.payments.CapturesGetRequest(captureId);
  await client.execute(read);
  const viaShorthand = new paypal.payments.CapturesRefundRequest(captureId);
  configure({ viaShorthand });
  await client.execute(viaShorthand);
  const viaWrapper = new paypal.payments.CapturesRefundRequest(captureId);
  await keyedClient.execute(viaWrapper);
}`;
  assert.deepEqual(findings(source, payPalLegacyFiles, paymentRule), []);
});

const expressFiles = {
  'node_modules/express/index.d.ts': `
    export interface Request {
      body: { id: string; eventId: string; accountId: string };
      headers: Record<string, string>;
      get(name: string): string;
      header(name: string): string;
    }
    export interface Response { sendStatus(code: number): void }
    export interface Application {
      post(
        path: string,
        handler: (req: Request, res: Response, next: (err?: unknown) => void) => unknown,
      ): void;
      get(path: string, handler: (req: Request, res: Response) => unknown): void;
    }
    declare function express(): Application;
    export default express;`,
  'node_modules/mongoose/index.d.ts': `
    export class Model<T> {
      static create(doc: object): Promise<unknown>;
      static findOne(filter: object): Promise<unknown>;
      static updateOne(filter: object, update: object): Promise<unknown>;
    }`,
  'models.ts': "import { Model } from 'mongoose';\nexport class Payment extends Model<unknown> {}",
};
const webhookRule = 'webhook-missing-idempotency-check';

test('a webhook route that inserts without a prior lookup is reported as contextual', () => {
  const source = `import express from 'express';
import { Payment } from './models';
const app = express();
app.post('/webhooks/stripe', async (req, res) => {
  await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});`;
  const found = findings(source, expressFiles, webhookRule);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('a lookup before insertion is not atomic; updates, unrelated routes and reads stay quiet', () => {
  const source = `import express from 'express';
import { Payment } from './models';
const app = express();
app.post('/webhooks/stripe', async (req, res) => {
  const seen = await Payment.findOne({ eventId: req.body.id });
  if (!seen) await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});
app.post('/webhooks/paddle', async (req, res) => {
  await Payment.updateOne({ eventId: req.body.id }, { status: 'paid' });
  res.sendStatus(200);
});
app.post('/orders', async (req, res) => {
  await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});
app.get('/webhooks/ping', async (req, res) => {
  await Payment.create({ eventId: req.body.id });
  res.sendStatus(200);
});`;
  assert.deepEqual(
    findings(source, expressFiles, webhookRule).map(({ line }) => line),
    [6],
  );
});

test('webhook inserts require conflict handling on the same event identity', () => {
  const source = [
    "import express from 'express'; import {db, events, other} from 'drizzle-orm';",
    'const app = express();',
    "app.post('/webhook', async (req,res) => {",
    '  if(req.body.flag) { await db.query("SELECT 1"); } else { await db.insert(events).values({eventId:req.body.id}); }',
    '});',
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values([{eventId:req.body.id}]).onConflictDoNothing({target:events.eventId}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:[events.eventId]}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values([{eventId:req.body.id}]); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:other.eventId}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.name}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:[other.eventId]}); });",
    "app.post('/webhook', async (req,res) => { await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:[events.name]}); });",
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string;name:string}; export declare const other: typeof events;',
      'export declare const db: {query(s:string):unknown;insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):unknown}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [4, 9, 10, 11, 12, 13],
  );
});

test('an atomic event claim with an empty-result early return guards later inserts', () => {
  const claim =
    'const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId});';
  const source = [
    "import express from 'express'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    `app.post('/webhook', async (req,res) => { ${claim} if (!claimed.length) return; await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res) => { ${claim} if (claimed.length === 0) { res.sendStatus(200); return; } await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res) => { ${claim} await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res) => { ${claim} if (claimed.length) return; await Payment.create({eventId:req.body.id}); });`,
    "app.post('/webhook', async (req,res) => { const seen = await db.query('SELECT 1'); if (!seen) return; await Payment.create({eventId:req.body.id}); });",
    `app.post('/webhook', async (req,res) => { ${claim} if (!claimed.length) { await Payment.create({eventId:req.body.id}); return; } });`,
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string}; export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [5, 6, 7, 8],
  );
});

test('a post() on an untyped object is quiet for webhook paths', () => {
  const source = `const app = { post(path: string, handler: () => void) { handler(); } };
const db = { create(doc: object) { return doc; } };
app.post('/webhooks/stripe', () => { db.create({}); });`;
  assert.deepEqual(findings(source, {}, webhookRule), []);
});

test('non-stable claim keys and aliased next() calls do not guard later webhook inserts', () => {
  const source = [
    "import express from 'express'; import crypto from 'node:crypto'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    "app.post('/webhook', async (req,res) => { const claimed = await db.insert(events).values({eventId:req.body.accountId}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return; await Payment.create({eventId:req.body.id}); });",
    "app.post('/webhook', async (req,res) => { const claimed = await db.insert(events).values({eventId:req.body.id ?? crypto.randomUUID()}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return; await Payment.create({eventId:req.body.id}); });",
    "app.post('/webhook', async (req,res,next) => { const advance = next; const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return advance(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });",
    "app.post('/webhook', async (req,res,next) => { const callNext = () => next(); const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return callNext(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });",
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string}; export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [3, 4, 5, 6],
  );
});

test('claim keys read through fallbacks and request header getters stay stable', () => {
  const claim = (value: string): string =>
    `const claimed = await db.insert(events).values({eventId:${value}}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId}); if (!claimed.length) return res.sendStatus(200); await Payment.create({eventId:req.body.id});`;
  const source = [
    "import express from 'express'; import crypto from 'node:crypto'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    `app.post('/webhook', async (req,res) => { const body = req.body; ${claim('body.eventId ?? body.id')} });`,
    `app.post('/webhook', async (req,res) => { ${claim("req.get('X-GitHub-Delivery')")} });`,
    `app.post('/webhook', async (req,res) => { ${claim("req.get('X-Request-Id')")} });`,
    `app.post('/webhook', async (req,res) => { const body = req.body; ${claim('body.eventId ?? crypto.randomUUID()')} });`,
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string};',
      'export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [5, 6],
  );
});

test('a declared next() wrapper is not treated as advancing the chain before the claim', () => {
  const claim =
    'const claimed = await db.insert(events).values({eventId:req.body.id}).onConflictDoNothing({target:events.eventId}).returning({eventId:events.eventId});';
  const source = [
    "import express from 'express'; import {db, events} from 'drizzle-orm'; import { Payment } from './models';",
    'const app = express();',
    `app.post('/webhook', async (req,res,next) => { const advance = () => next(); ${claim} if (!claimed.length) return res.sendStatus(200); advance(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });`,
    `app.post('/webhook', async (req,res,next) => { const advance = next; ${claim} if (!claimed.length) return advance(); }, async (req,res) => { await Payment.create({eventId:req.body.id}); });`,
  ].join('\n');
  const packages = {
    ...expressFiles,
    'node_modules/drizzle-orm/index.d.ts': [
      'export declare const events: {eventId:string};',
      'export declare const db: {query(s:string):unknown;',
      'insert(table: typeof events): {values(row:unknown): {onConflictDoNothing(options:unknown):{returning(fields:unknown):Promise<unknown[]>}}}};',
    ].join('\n'),
  };
  assert.deepEqual(
    findings(source, packages, webhookRule).map(({ line }) => line),
    [4],
  );
});
