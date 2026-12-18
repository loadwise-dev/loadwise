import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

const parse = (source: string) =>
  lint(`declare const crypto: any;\ndeclare const stripe: any;\n${source}`).filter(
    (finding) => finding.ruleId === 'json-parse-unguarded',
  );

const handler = (check: string, parseStatement = 'return JSON.parse(text);') =>
  `declare function verifySignature(text: string, sig: string): boolean; declare function verifyWebhook(text: string, sig: string): void;
declare function logSignature(text: string): void; declare function verifyCaptcha(input: { text: string }): Promise<void>;
export async function post(req: any) { const text = await req.text(); ${check} ${parseStatement} }`;

test('a verifier that gates the parse makes it contextual', () => {
  for (const check of [
    'verifyWebhook(text, req.headers.sig);',
    'if (!verifySignature(text, req.headers.sig)) return null;',
    'if (!req.headers.sig || !verifySignature(text, req.headers.sig)) { throw new Error("bad signature"); }',
    "if (!crypto.timingSafeEqual(Buffer.from(req.headers.sig), crypto.createHmac('sha256', 'k').update(text).digest())) return null;",
    "const event = stripe.webhooks.constructEvent(text, req.headers.sig, 'k');",
  ])
    assert.match(parse(handler(check))[0]?.contextualReason ?? '', /signature/, check);
  const inPassingBranch = handler(
    'if (verifySignature(text, req.headers.sig)) {',
    'return JSON.parse(text); } return null;',
  );
  assert.match(parse(inPassingBranch)[0]?.contextualReason ?? '', /signature/);
});

test('computing, logging, ignoring or skipping a signature check does not', () => {
  for (const check of [
    "const digest = crypto.createHmac('sha256', 'k').update(text).digest('hex');",
    'logSignature(text);',
    'const ok = verifySignature(text, req.headers.sig);',
    // A boolean verdict dropped on the floor stops nothing.
    'verifySignature(text, req.headers.sig);',
    // Only some paths verify: an unauthenticated caller skips the check.
    'if (req.user) verifyWebhook(text, req.headers.sig);',
    'if (req.user) { verifyWebhook(text, req.headers.sig); }',
    // A passing verifier leads into the `if`, not to the parse after it.
    'if (verifySignature(text, req.headers.sig)) console.log("signed");',
    // Not a signature check, and `text` here is only a property name.
    'await verifyCaptcha({ text: req.query.captcha });',
  ])
    assert.doesNotMatch(parse(handler(check))[0]?.contextualReason ?? '', /signature/, check);
});
