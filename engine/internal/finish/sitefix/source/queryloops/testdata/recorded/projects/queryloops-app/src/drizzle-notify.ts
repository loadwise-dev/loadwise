import { eq } from 'drizzle-orm';

declare const db: any;
declare const users: any;
declare const messaging: any;
declare const sgMail: any;

export async function drizzleLoop(ids: string[]) {
  const out = [];
  for (const id of ids) {
    const rows = await db.select().from(users).where(eq(users.id, id));
    out.push(...rows);
  }
  return out;
}

export async function sendFirebase(tokens: string[]) {
  for (const token of tokens) {
    await messaging.send({ token, notification: { title: 'Hi' } });
  }
}

export async function sendEmails(emails: string[]) {
  for (const to of emails) {
    await sgMail.send({ to, from: 'a@b.com', subject: 'Hi' });
  }
}
