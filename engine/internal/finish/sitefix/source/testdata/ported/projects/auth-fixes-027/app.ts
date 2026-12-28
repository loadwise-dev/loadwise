import jwt from 'jsonwebtoken';
declare const secret: string;
export const a = () => jwt.sign({}, secret, { algorithm: "HS256", expiresIn: 1 });
export const b = () => jwt.sign({}, secret, { algorithm: "HS512", expiresIn: 1 });
export const check = (token: string) => jwt.verify(token, secret);
