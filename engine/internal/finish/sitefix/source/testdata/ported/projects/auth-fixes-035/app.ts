import jwt from 'jsonwebtoken';
declare const secret: string;
export const issue = (id: string) => jwt.sign({ id }, secret, { expiresIn: 60, algorithm: "HS512" });
export const check = (token: string) => jwt.verify(token, secret);
