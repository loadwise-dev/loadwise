import jwt from 'jsonwebtoken';
declare const secret: string;
export const issue = () => jwt.sign({}, secret, { expiresIn: 60 });
export const check = (value: string) => jwt.verify(value, secret, { ["algorithms"]: undefined });
