import * as bcrypt from 'bcrypt';
export function handler(req: { body: string }) {
  return bcrypt.hashSync(req.body, 10);
}