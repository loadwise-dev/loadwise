import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const ruleId = 'payment-missing-idempotency-key';

function paymentLines(source: string, files: FileMap) {
  return lint(source, files)
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map(({ line }) => line);
}

const stripeFiles = {
  'node_modules/stripe/index.d.ts': `
    declare class Stripe {
      paymentIntents: { create(params: object, options?: { idempotencyKey?: string }): Promise<unknown> };
      transfers: {
        createReversal(id: string, params?: object, options?: { idempotencyKey?: string }): Promise<unknown>;
      };
    }
    export default Stripe;`,
};

test('Stripe spreads that cannot reach the options slot and undefined options are reported', () => {
  const source = [
    "import Stripe from 'stripe'; const stripe = new Stripe();",
    'declare const requestOnly: [object]; declare const withOptions: [object, { idempotencyKey: string }];',
    'declare const open: object[]; declare const params: object;',
    'stripe.paymentIntents.create(...requestOnly);',
    'stripe.paymentIntents.create(...[params]);',
    'stripe.paymentIntents.create(params, undefined);',
    'stripe.paymentIntents.create(params, void 0);',
    'stripe.paymentIntents.create(...withOptions);',
    'stripe.paymentIntents.create(...open);',
    'stripe.paymentIntents.create(params, ...open);',
  ].join('\n');
  assert.deepEqual(paymentLines(source, stripeFiles), [4, 5, 6, 7]);
});

test('Stripe transfer reversals read options from the third argument once one is passed', () => {
  const source = [
    "import Stripe from 'stripe'; const stripe = new Stripe();",
    'declare const params: object; declare const options: object;',
    'stripe.transfers.createReversal("tr_1", params, { metadata: {} });',
    'stripe.transfers.createReversal("tr_1", params, undefined);',
    'stripe.transfers.createReversal("tr_1", params, options);',
    'stripe.transfers.createReversal("tr_1", params, { idempotencyKey: "k" });',
    'stripe.transfers.createReversal("tr_1", options);',
  ].join('\n');
  assert.deepEqual(paymentLines(source, stripeFiles), [3, 4]);
});

const adyenFiles = {
  'node_modules/@adyen/api-library/index.d.ts': `
    interface RequestOptions { idempotencyKey?: string }
    declare class PaymentsApi { payments(request: object, options?: RequestOptions): Promise<unknown> }
    export declare class CheckoutAPI { PaymentsApi: PaymentsApi }`,
};

test('Adyen payments with undefined options or a request-only spread are reported', () => {
  const source = [
    "import { CheckoutAPI } from '@adyen/api-library'; declare const checkout: CheckoutAPI;",
    'declare const request: object; declare const requestOnly: [object];',
    'checkout.PaymentsApi.payments(request, undefined);',
    'checkout.PaymentsApi.payments(...requestOnly);',
    'checkout.PaymentsApi.payments(request, { idempotencyKey: "k" });',
  ].join('\n');
  assert.deepEqual(paymentLines(source, adyenFiles), [3, 4]);
});

const payPalLegacyFiles = {
  'node_modules/@paypal/checkout-server-sdk/index.d.ts': `
    declare class Request { requestBody(body: object): void; payPalRequestId(id: string): void; headers: Record<string, string> }
    declare const sdk: {
      core: { PayPalHttpClient: new (environment: object) => { execute(request: Request): Promise<unknown> } };
      payments: { CapturesRefundRequest: new (id: string) => Request };
    };
    export default sdk;`,
};

const legacyRefund = (body: string) => `import paypal from '@paypal/checkout-server-sdk';
const client = new paypal.core.PayPalHttpClient({});
export async function refund(captureId: string, key: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  ${body}
}`;

test('a legacy PayPal request given its PayPal-Request-Id only after execute is reported', () => {
  assert.deepEqual(
    paymentLines(legacyRefund('await client.execute(request);\n  request.payPalRequestId(key);'), payPalLegacyFiles),
    [5],
  );
  assert.deepEqual(
    paymentLines(legacyRefund('request.payPalRequestId(key);\n  await client.execute(request);'), payPalLegacyFiles),
    [],
  );
  const retried = `import paypal from '@paypal/checkout-server-sdk';
const client = new paypal.core.PayPalHttpClient({});
export async function refund(captureId: string, keys: string[]) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  for (const key of keys) {
    await client.execute(request);
    request.payPalRequestId(key);
  }
}`;
  assert.deepEqual(paymentLines(retried, payPalLegacyFiles), [], 'a loop sends the header on the next attempt');
});

test('legacy PayPal unrelated header writes, wrapped arguments and bound execute are checked', () => {
  assert.deepEqual(
    paymentLines(
      legacyRefund("request.headers['Content-Type'] = 'application/json';\n  await client.execute(request);"),
      payPalLegacyFiles,
    ),
    [6],
  );
  assert.deepEqual(
    paymentLines(
      legacyRefund("request.headers['PayPal-Request-Id'] = key;\n  await client.execute(request);"),
      payPalLegacyFiles,
    ),
    [],
  );
  assert.deepEqual(paymentLines(legacyRefund('await client.execute((request));'), payPalLegacyFiles), [5]);
  assert.deepEqual(paymentLines(legacyRefund('await client.execute(request as any);'), payPalLegacyFiles), [5]);
  assert.deepEqual(
    paymentLines(
      legacyRefund('const execute = client.execute.bind(client);\n  await execute(request);'),
      payPalLegacyFiles,
    ),
    [6],
  );
  assert.deepEqual(
    paymentLines(
      legacyRefund(
        'const execute = client.execute.bind(client);\n  request.payPalRequestId(key);\n  await execute(request);',
      ),
      payPalLegacyFiles,
    ),
    [],
  );
});

test('legacy PayPal bound execute recognizes formatting and requires a request supplied at the call', () => {
  const binding = 'const execute = client.execute\n    .bind (client);';
  assert.deepEqual(paymentLines(legacyRefund(binding + '\n  await execute(request);'), payPalLegacyFiles), [7]);
  assert.deepEqual(
    paymentLines(
      legacyRefund(binding + '\n  request.payPalRequestId(key);\n  await execute(request);'),
      payPalLegacyFiles,
    ),
    [],
  );
  assert.deepEqual(
    paymentLines(
      legacyRefund('const execute = client.execute.bind(client, {} as any);\n  await execute(request);'),
      payPalLegacyFiles,
    ),
    [],
  );
});

test('legacy PayPal bound execute accepts only provably empty additional spreads', () => {
  for (const emptySpread of ['...[]', '...([] as const)']) {
    const body = 'const execute = client.execute.bind(client, ' + emptySpread + ');\n  await execute(request);';
    assert.deepEqual(paymentLines(legacyRefund(body), payPalLegacyFiles), [6], emptySpread);
  }
  const boundRequest =
    'const execute = client.execute.bind(client, ...([{} as any] as const));\n  await execute(request);';
  assert.deepEqual(paymentLines(legacyRefund(boundRequest), payPalLegacyFiles), []);
});

test('legacy PayPal bound execute uses the parsed name of an escaped bind member', () => {
  const body = String.raw`const execute = client.execute.\u0062ind(client);` + '\n  await execute(request);';
  assert.deepEqual(paymentLines(legacyRefund(body), payPalLegacyFiles), [6]);
});
