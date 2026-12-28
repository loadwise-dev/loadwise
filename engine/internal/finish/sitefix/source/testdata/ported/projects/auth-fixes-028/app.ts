import bcrypt from 'bcrypt';
const ROUNDS = 8;
export const hash = (password: string) => bcrypt.hash(password, ROUNDS);
