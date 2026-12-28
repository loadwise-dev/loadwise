import jwt from 'jsonwebtoken';
declare const key: string;
const other = { sign: (...args: unknown[]) => args };
export const issue = (key: string) => jwt.sign({}, key, {algorithm: "HS512"});
other.sign({}, key, {algorithm: "ES256"});
export const check = (token: string) => jwt.verify(token, key);