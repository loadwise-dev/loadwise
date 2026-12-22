import jwt from 'jsonwebtoken';
declare const key: string;
jwt.sign({}, key, { algorithm: "HS512" });
jwt.verify(token, key);