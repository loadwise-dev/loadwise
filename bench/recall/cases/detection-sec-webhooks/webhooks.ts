// Provider webhooks on Prisma. Positives write the body before any verifier; negatives verify first.
import express from 'express';
import Stripe from 'stripe';
import { PrismaClient } from '@prisma/client';
import { Webhook } from 'svix';
import { Webhooks } from '@octokit/webhooks';
import twilio from 'twilio';

const app = express();
const prisma = new PrismaClient();
const stripe = new Stripe(process.env.STRIPE_KEY ?? '');
const github = new Webhooks({ secret: process.env.GITHUB_WEBHOOK_SECRET ?? '' });

app.post('/hooks/stripe', express.raw({ type: 'application/json' }), async (req, res) => {
  const signature = req.get('stripe-signature');
  await prisma.payment.update({ where: { id: req.body.data.object.id }, data: { status: 'paid' } }); // expect: webhook-body-without-verification
  res.send(signature ? 'ok' : 'unsigned');
});

app.post('/hooks/stripe-verified', express.raw({ type: 'application/json' }), async (req, res) => {
  const signature = req.get('stripe-signature');
  const event = stripe.webhooks.constructEvent(req.body, signature, process.env.STRIPE_WEBHOOK_SECRET ?? '');
  await prisma.payment.update({ where: { id: event.id }, data: { status: 'paid' } }); // clean: webhook-body-without-verification
  res.send('ok');
});

app.post('/hooks/paypal', express.json(), async (req, res) => {
  const transmissionSig = req.get('paypal-transmission-sig');
  await prisma.payment.update({ where: { id: req.body.resource.id }, data: { status: 'paid' } }); // expect: webhook-body-without-verification
  res.send(transmissionSig ? 'ok' : 'unsigned');
});

app.post('/hooks/paypal-verified', express.json(), async (req, res) => {
  const transmissionSig = req.get('paypal-transmission-sig');
  const verification = await fetch('https://api-m.paypal.com/v1/notifications/verify-webhook-signature', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ transmission_sig: transmissionSig, webhook_id: process.env.PAYPAL_WEBHOOK_ID }),
  });
  if (!verification.ok) return res.status(400).send('rejected');
  await prisma.payment.update({ where: { id: req.body.resource.id }, data: { status: 'paid' } }); // clean: webhook-body-without-verification
  res.send('ok');
});

app.post('/hooks/clerk', express.json(), async (req, res) => {
  const signature = req.headers['svix-signature'];
  await prisma.member.create({ data: { email: req.body.data.email } }); // expect: webhook-body-without-verification
  res.send(signature ? 'ok' : 'unsigned');
});

app.post('/hooks/clerk-verified', express.raw({ type: 'application/json' }), async (req, res) => {
  const signature = req.headers['svix-signature'];
  const event = new Webhook(process.env.CLERK_WEBHOOK_SECRET ?? '').verify(String(req.body), req.headers) as any;
  await prisma.member.create({ data: { email: event.data.email } }); // clean: webhook-body-without-verification
  res.send(signature ? 'ok' : 'unsigned');
});

app.post('/hooks/github', express.json(), async (req, res) => {
  const signature = req.get('x-hub-signature-256');
  await prisma.push.create({ data: { ref: req.body.ref } }); // expect: webhook-body-without-verification
  res.send(signature ? 'ok' : 'unsigned');
});

app.post('/hooks/github-verified', express.json(), async (req, res) => {
  const signature = req.get('x-hub-signature-256');
  if (!(await github.verify(JSON.stringify(req.body), signature ?? ''))) return res.status(401).send('rejected');
  await prisma.push.create({ data: { ref: req.body.ref } }); // clean: webhook-body-without-verification
  res.send('ok');
});

app.post('/hooks/sms', express.urlencoded({ extended: false }), async (req, res) => {
  const signature = req.get('x-twilio-signature');
  await prisma.message.create({ data: { from: req.body.From, text: req.body.Body } }); // expect: webhook-body-without-verification
  res.send(signature ? 'ok' : 'unsigned');
});

app.post('/hooks/sms-verified', express.urlencoded({ extended: false }), async (req, res) => {
  const signature = req.get('x-twilio-signature') ?? '';
  const url = 'https://example.com/hooks/sms-verified';
  if (!twilio.validateRequest(process.env.TWILIO_AUTH_TOKEN ?? '', signature, url, req.body))
    return res.status(403).send('rejected');
  await prisma.message.create({ data: { from: req.body.From, text: req.body.Body } }); // clean: webhook-body-without-verification
  res.send('ok');
});

app.listen(3000);
