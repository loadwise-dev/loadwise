// Weekly digest mailer that sends through Resend, Postmark and Mailgun. Positives send one email per
// subscriber; negatives use the batch calls, other resources with the same method names, or one send.
import { Resend } from 'resend';
import { ServerClient } from 'postmark';
import type { MailgunClient } from 'mailgun.js';

const resend = new Resend(process.env.RESEND_API_KEY);
const postmark = new ServerClient(process.env.POSTMARK_TOKEN ?? '');
const from = 'digest@example.test';

export async function sendDigestWithResend(subscribers: string[], html: string) {
  for (const to of subscribers) {
    await resend.emails.send({ from, to, subject: 'Your weekly digest', html }); // expect: notification-send-in-loop
  }
}

export async function sendDigestBatchWithResend(chunks: string[][], html: string) {
  for (const chunk of chunks) {
    await resend.batch.send(chunk.map((to) => ({ from, to, subject: 'Your weekly digest', html }))); // clean: notification-send-in-loop
  }
}

export async function sendBroadcasts(broadcastIds: string[]) {
  for (const id of broadcastIds) await resend.broadcasts.send(id); // clean: notification-send-in-loop
}

export async function sendDigestWithPostmark(subscribers: string[], HtmlBody: string) {
  await Promise.all(subscribers.map((To) => postmark.sendEmail({ From: from, To, Subject: 'Digest', HtmlBody }))); // expect: notification-send-in-loop
}

export async function sendDigestBatchWithPostmark(subscribers: string[], HtmlBody: string) {
  await postmark.sendEmailBatch(subscribers.map((To) => ({ From: from, To, Subject: 'Digest', HtmlBody }))); // clean: notification-send-in-loop
}

export async function sendDigestWithMailgun(mg: MailgunClient, subscribers: string[], html: string) {
  for (const to of subscribers) {
    await mg.messages.create('mg.example.test', { from, to, subject: 'Your weekly digest', html }); // expect: notification-send-in-loop
  }
}

export async function addSmtpLogins(mg: MailgunClient, domains: string[]) {
  for (const domain of domains) {
    await mg.domains.domainCredentials.create(domain, { login: 'digest', password: process.env.SMTP_PASSWORD }); // clean: notification-send-in-loop
  }
}

export async function sendWelcome(to: string) {
  await resend.emails.send({ from, to, subject: 'Welcome', html: '<p>Hi</p>' }); // clean: notification-send-in-loop
}
