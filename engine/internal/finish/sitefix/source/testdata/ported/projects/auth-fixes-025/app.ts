import jwt from 'jsonwebtoken';
export const check = (token: string, secret: string) => jwt.verify(token, secret);
