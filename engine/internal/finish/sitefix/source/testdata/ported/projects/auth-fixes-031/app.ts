import bcrypt from 'bcrypt';
export const hash = (password: string) => bcrypt.hash(password, 8);
