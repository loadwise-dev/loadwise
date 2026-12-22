import jwt from 'jsonwebtoken';
declare const key: string;
jwt.sign({}, key, { algorithm: "HS256" });
jwt.verify(token, key);