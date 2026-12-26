import jwt from 'jsonwebtoken';
declare const settings: any, alternate: any, other: any, algorithm: any, options: any;
export const issue = () => other.sign({}, settings.secret, {});
export const check = (token: string) => jwt.verify(token, settings.secret);