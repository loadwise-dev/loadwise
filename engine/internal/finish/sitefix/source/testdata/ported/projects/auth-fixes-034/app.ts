import jwt from 'jsonwebtoken';
declare const settings: any, alternate: any, other: any, algorithm: any, options: any;
export const issue = () => jwt.sign({}, alternate.secret, {});
export const check = (token: string) => jwt.verify(token, settings.secret);