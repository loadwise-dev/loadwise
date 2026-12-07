// Check-then-insert pairs. Positives look up a key and insert it when missing with nothing to stop a concurrent duplicate; negatives rely on a unique index or write the key in one atomic step.
import { Schema, model } from 'mongoose';
import { Redis } from 'ioredis';

const inviteSchema = new Schema({ code: { type: String, unique: true }, teamId: String, email: String });
const Invite = model('Invite', inviteSchema);
const redis = new Redis(process.env.REDIS_URL);

export async function inviteMember(teamId: string, email: string) {
  const existing = await Invite.findOne({ teamId, email }).lean();
  if (existing) return existing;
  return Invite.create({ teamId, email, code: crypto.randomUUID() }); // expect: find-then-create-race
}

export async function redeemCode(code: string, teamId: string) {
  if (await Invite.exists({ code })) throw new Error('code already used');
  return Invite.create({ code, teamId }); // clean: find-then-create-race
}

export async function startExport(accountId: string): Promise<boolean> {
  const running = await redis.get(`export-lock:${accountId}`);
  if (running) return false;
  await redis.set(`export-lock:${accountId}`, '1', 'EX', 600); // expect: find-then-create-race
  return true;
}

export async function startImport(accountId: string): Promise<boolean> {
  const running = await redis.get(`import-lock:${accountId}`);
  if (running) return false;
  const claimed = await redis.set(`import-lock:${accountId}`, '1', 'EX', 600, 'NX'); // clean: find-then-create-race
  return claimed === 'OK';
}
