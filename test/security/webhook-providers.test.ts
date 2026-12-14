import assert from 'node:assert/strict';
import test from 'node:test';
import { lintBothWays, stubs } from './helpers.js';

const rule = 'webhook-body-without-verification';
const marker = '// reported';

function reportedLines(source: string[]) {
  const { typed, untyped } = lintBothWays(source.join('\n'), stubs.express);
  const findings = typed.filter((finding) => finding.ruleId === rule);
  assert.ok(findings.every((finding) => finding.contextualReason && !finding.fix));
  assert.deepEqual(
    findings.map(({ line }) => line),
    untyped.filter((finding) => finding.ruleId === rule).map(({ line }) => line),
  );
  return { findings, expected: source.flatMap((line, index) => (line.includes(marker) ? [index + 1] : [])) };
}

const header = [
  "import express from 'express';",
  "import { PrismaClient } from '@prisma/client';",
  "import { Webhook } from 'svix';",
  "import { Webhooks } from '@octokit/webhooks';",
  "import twilio from 'twilio';",
  'const app = express();',
  'const store = new PrismaClient();',
  'declare const secret: string;',
  'declare const authToken: string;',
  'declare function audit(value: unknown): void;',
  'const webhooks = new Webhooks({ secret });',
];

test('webhook review sees assigned and nested Prisma writes in execution order', () => {
  const write = 'await store.push.create({ data: { ref: req.body.ref } });';
  const source = [
    ...header,
    ...[
      `const result = ${write} ${marker}`,
      `if (signature) { ${write} } ${marker}`,
      `try { ${write} } catch {} ${marker}`,
      `const later = async () => { ${write} };`,
      `if (signature) { await webhooks.verify(req.body, signature); ${write} }`,
    ].flatMap((body, index) => [
      `app.post('/event-${index}', async (req, res) => {`,
      "  const signature = req.get('X-Hub-Signature-256');",
      body,
      '});',
    ]),
  ];
  const { findings, expected } = reportedLines(source);
  assert.deepEqual(
    findings.map(({ line }) => line),
    expected,
  );
});

test('webhook review names PayPal, Svix, Standard Webhooks, GitHub and Twilio handlers that write unverified bodies', () => {
  const source = [
    ...header,
    "app.post('/paypal', async (req, res) => {",
    "  const signature = req.get('PAYPAL-TRANSMISSION-SIG');",
    `  await store.payment.update({ where: { id: req.body.resource.id }, data: { status: 'paid' } }); ${marker}`,
    '});',
    "app.post('/svix', async (req, res) => {",
    "  if (!req.headers['svix-signature']) return res.send(400);",
    `  await store.member.create({ data: req.body.data }); ${marker}`,
    '});',
    "app.post('/standard', async (req, res) => {",
    "  const signature = req.headers['webhook-signature'];",
    `  await store.member.create({ data: req.body.data }); ${marker}`,
    '});',
    "app.post('/github', async (req, res) => {",
    "  const signature = req.get('X-Hub-Signature-256');",
    `  await store.push.create({ data: { ref: req.body.ref } }); ${marker}`,
    '});',
    "app.post('/twilio', express.urlencoded({ extended: false }), async (req, res) => {",
    "  const signature = req.header('X-Twilio-Signature');",
    `  await store.message.create({ data: { text: req.body.Body } }); ${marker}`,
    '});',
    "app.post('/github/options', async (req, res) => {",
    "  const signature = req.get('x-hub-signature-256');",
    "  const options = { attempt: 1, source: 'github' };",
    '  audit(options);',
    `  await store.push.create({ data: { ref: req.body.ref } }); ${marker}`,
    '});',
  ];
  const { findings, expected } = reportedLines(source);
  assert.deepEqual(
    findings.map(({ line }) => line),
    expected,
  );
  assert.deepEqual(
    findings.map(({ message }) => message.split(' webhook')[0]),
    ['This PayPal', 'This Svix', 'This Standard Webhooks', 'This GitHub', 'This Twilio', 'This GitHub'],
  );
});

test('webhook review stays quiet once a provider verifier receives the signature, headers or body', () => {
  const source = [
    ...header,
    "app.post('/paypal', async (req, res) => {",
    "  const signature = req.get('paypal-transmission-sig');",
    "  await fetch('https://api-m.paypal.com/v1/notifications/verify-webhook-signature', {",
    "    method: 'POST',",
    '    body: JSON.stringify({ transmission_sig: signature, webhook_event: event() }),',
    '  });',
    "  await store.payment.update({ where: { id: req.body.resource.id }, data: { status: 'paid' } });",
    '});',
    "app.post('/svix', async (req, res) => {",
    "  const signature = req.headers['svix-signature'];",
    '  new Webhook(secret).verify(rawPayload(), req.headers);',
    '  await store.member.create({ data: req.body.data });',
    '});',
    "app.post('/github', async (req, res) => {",
    "  const signature = req.get('x-hub-signature-256');",
    '  if (!(await webhooks.verify(JSON.stringify(req.body), signature))) return res.send(401);',
    '  await store.push.create({ data: { ref: req.body.ref } });',
    '});',
    "app.post('/twilio', express.urlencoded({ extended: false }), async (req, res) => {",
    "  const signature = req.header('x-twilio-signature');",
    "  if (!twilio.validateRequest(authToken, signature, 'https://example.com/twilio', req.body)) return;",
    '  await store.message.create({ data: { text: req.body.Body } });',
    '});',
    "app.post('/logged', async (req, res) => {",
    "  const signature = req.get('x-hub-signature-256');",
    '  audit({ headers: req.headers });',
    '  await store.push.create({ data: { ref: req.body.ref } });',
    '});',
    "app.post('/forwarded-object', async (req, res) => {",
    "  const signature = req.get('x-hub-signature-256');",
    '  const verification = { signature: signature };',
    '  audit(verification);',
    '  await store.push.create({ data: { ref: req.body.ref } });',
    '});',
    "app.post('/headers-alias', async (req, res) => {",
    "  const signature = req.headers['svix-signature'];",
    '  const headers = req.headers;',
    '  new Webhook(secret).verify(rawPayload(), headers);',
    '  await store.member.create({ data: req.body.data });',
    '});',
    "app.post('/destructured-headers', async (req, res) => {",
    "  const signature = req.get('svix-signature');",
    '  const { headers } = req;',
    '  new Webhook(secret).verify(rawPayload(), headers);',
    '  await store.member.create({ data: req.body.data });',
    '});',
    "app.post('/unknown-provider', async (req, res) => {",
    "  const signature = req.get('x-signature');",
    '  await store.push.create({ data: { ref: req.body.ref } });',
    '});',
    'declare function event(): unknown;',
    'declare function rawPayload(): string;',
  ];
  assert.deepEqual(reportedLines(source).findings, []);
});

test('webhook review follows request-header aliases and constant header names', () => {
  const source = [
    ...header,
    "const SVIX_HEADER = 'svix-signature';",
    "const GITHUB_HEADER = 'x-hub-signature-256' as const;",
    "app.post('/alias', async (req, res) => {",
    '  const headers = req.headers;',
    "  const signature = headers['svix-signature'];",
    `  await store.member.create({ data: req.body.data }); ${marker}`,
    '});',
    "app.post('/destructured', async (req, res) => {",
    '  const { headers } = req;',
    '  const signature = headers[SVIX_HEADER];',
    `  await store.member.create({ data: req.body.data }); ${marker}`,
    '});',
    "app.post('/constant-get', async (req, res) => {",
    '  const signature = req.get(GITHUB_HEADER);',
    `  await store.push.create({ data: { ref: req.body.ref } }); ${marker}`,
    '});',
    "app.post('/verified-alias', async (req, res) => {",
    '  const headers = req.headers;',
    '  const signature = headers[SVIX_HEADER];',
    '  new Webhook(secret).verify(rawPayload(), headers);',
    '  await store.member.create({ data: req.body.data });',
    '});',
    "app.post('/other-object', async (req, res) => {",
    "  const headers = { 'svix-signature': 'fixed' };",
    "  const signature = headers['svix-signature'];",
    '  await store.member.create({ data: req.body.data });',
    '});',
    "app.post('/mutable-name', async (req, res) => {",
    "  let name = 'svix-signature';",
    '  const signature = req.headers[name];',
    '  await store.member.create({ data: req.body.data });',
    '});',
    'declare function rawPayload(): string;',
  ];
  const { findings, expected } = reportedLines(source);
  assert.deepEqual(
    findings.map(({ line }) => line),
    expected,
  );
});
